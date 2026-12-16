package main

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"

	_ "modernc.org/sqlite"
)

// client dipakai global agar handler bisa membalas pesan.
var client *whatsmeow.Client

// owners menyimpan daftar nomor owner yang boleh menjalankan perintah admin.
var owners *OwnerManager

// botCfg menyimpan pengaturan private mode, group access, autoupdate, dan jadwal FF.
var botCfg *ConfigManager

// startTime mencatat kapan bot mulai jalan, untuk perhitungan uptime.
var startTime = time.Now()

var (
	voMu          sync.Mutex
	viewOnceCache = map[string]*waE2E.Message{}

	pairDone      atomic.Bool
	pairReadyOnce sync.Once
	pairReadyCh   = make(chan struct{})
)

func main() {
	opts := parseCLIArgs(os.Args[1:])
	dataDir, err := resolveDataDir(opts.DataDir)
	if err != nil {
		log.Fatalf("gagal menyiapkan folder data (%s): %v", opts.DataDir, err)
	}
	paths := resolveBotPaths(dataDir)
	migrateLegacyDataFiles(paths)

	owners = NewOwnerManager(paths.OwnersPath)
	botCfg = NewConfigManager(paths.ConfigPath)
	gameScores = NewScoreManager(paths.ScoresPath)

	if opts.Help || opts.Version || (opts.Command != "run" && opts.Command != "start" && opts.Command != "pair" && opts.Command != "login") {
		os.Exit(runCLICommand(opts, paths))
	}

	if opts.Command == "run" || opts.Command == "start" {
		if pid := readAlivePID(paths.PIDPath); pid > 0 && pid != os.Getpid() {
			fmt.Printf("Bot sudah berjalan di background (PID %d).\nPantau log: go-wabot log\nHentikan  : go-wabot stop\n", pid)
			return
		}
		if !opts.Foreground {
			if readPairedJID(paths.DBPath) == "" {
				fmt.Fprintln(os.Stderr, "Belum ada sesi pairing. Jalankan 'go-wabot pair -bg' terlebih dahulu.")
				os.Exit(1)
			}
			pid, err := startDaemon(paths)
			if err != nil {
				fmt.Fprintln(os.Stderr, "Gagal menjalankan bot di background:", err)
				os.Exit(1)
			}
			fmt.Printf("✅ Bot berjalan di background (PID %d).\nPantau log : go-wabot log\nHentikan   : go-wabot stop\n", pid)
			return
		}
	}

	isPairCmd := opts.Command == "pair" || opts.Command == "login"
	if isPairCmd {
		if pid := readAlivePID(paths.PIDPath); pid > 0 {
			fmt.Fprintf(os.Stderr, "Bot masih berjalan di background (PID %d). Jalankan 'go-wabot stop' terlebih dahulu.\n", pid)
			os.Exit(1)
		}
		if opts.Phone == "" && len(opts.Args) > 0 {
			opts.Phone = opts.Args[0]
		}
		if opts.Reset {
			removeSessionDB(paths.DBPath)
		} else if jid := readPairedJID(paths.DBPath); jid != "" {
			if opts.Background {
				pid, err := startDaemon(paths)
				if err != nil {
					fmt.Fprintln(os.Stderr, "Gagal menjalankan bot di background:", err)
					os.Exit(1)
				}
				fmt.Printf("Sudah pairing sebagai %s.\n✅ Bot berjalan di background (PID %d).\nPantau log : go-wabot log\nHentikan   : go-wabot stop\n", jid, pid)
				return
			}
			fmt.Printf("Sudah pairing sebagai %s.\nJalankan 'go-wabot run' untuk memulai di background, atau 'go-wabot pair --reset' untuk ganti nomor.\n", jid)
			return
		}
	}

	ctx := context.Background()
	logger := waLog.Stdout("WA", "INFO", true)

	dsn := "file:" + paths.DBPath + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(15000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	rawDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		log.Fatalf("gagal membuka database: %v", err)
	}
	rawDB.SetMaxOpenConns(1)
	rawDB.SetMaxIdleConns(1)

	container := sqlstore.NewWithDB(rawDB, "sqlite", logger.Sub("DB"))
	if err := container.Upgrade(ctx); err != nil {
		log.Fatalf("gagal upgrade database: %v", err)
	}

	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		log.Fatalf("gagal mengambil device: %v", err)
	}

	client = whatsmeow.NewClient(deviceStore, logger)
	client.AddEventHandler(handleEvent)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	if client.Store.ID == nil {
		// Belum pair: minta nomor HP lalu buat pairing code.
		phone := readPhoneNumber(opts.Phone)
		owners.Add(phone)
		if err := client.Connect(); err != nil {
			log.Fatalf("gagal koneksi: %v", err)
		}

		// Tunggu sebentar agar koneksi websocket & handshake siap sebelum request pairing code.
		time.Sleep(1 * time.Second)

		code, err := client.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
		if err != nil {
			log.Fatalf("gagal membuat pairing code: %v", err)
		}
		fmt.Println("Masukkan pairing code berikut di WhatsApp (Linked Devices > Link with phone number):")
		fmt.Println(code)
	} else {
		// Sudah pernah pair: pastikan nomor bot tercatat sebagai owner lalu connect (retry jika jaringan baru naik saat boot).
		ensureBotOwner()
		for {
			if err := client.Connect(); err == nil {
				break
			} else {
				log.Printf("gagal koneksi (%v), mencoba ulang dalam 5 detik...", err)
			}
			select {
			case <-sigCh:
				_ = rawDB.Close()
				removeOwnPIDFile(paths.PIDPath)
				return
			case <-time.After(5 * time.Second):
			}
		}
	}

	if isPairCmd && opts.Background {
		log.Println("menunggu proses pairing & sinkronisasi sesi...")
		select {
		case <-pairReadyCh:
			log.Println("sesi tersinkronisasi, memindahkan bot ke background...")
			time.Sleep(4 * time.Second)
			client.Disconnect()
			_ = rawDB.Close()

			pid, err := startDaemon(paths)
			if err != nil {
				fmt.Fprintln(os.Stderr, "Pairing berhasil, tetapi gagal pindah ke background:", err)
				os.Exit(1)
			}
			fmt.Printf("✅ Pairing selesai! Bot berjalan di background (PID %d).\nPantau log : go-wabot log\nHentikan   : go-wabot stop\n", pid)
			return
		case <-sigCh:
			client.Disconnect()
			_ = rawDB.Close()
			return
		}
	}

	if !isPairCmd {
		_ = writePIDFile(paths.PIDPath, os.Getpid())
	}

	startOnlineScheduler()
	startAutoUpdateScheduler()
	log.Printf("data bot disimpan di: %s", paths.DataDir)
	log.Println("bot berjalan, tunggu pesan masuk...")

	<-sigCh
	log.Println("menghentikan bot...")
	client.Disconnect()
	_ = rawDB.Close()
	removeOwnPIDFile(paths.PIDPath)
}

func handleEvent(evt interface{}) {
	switch v := evt.(type) {
	case *events.PairSuccess:
		owners.Add(v.ID.User)
		ensureBotOwner()
		pairDone.Store(true)
		log.Printf("pairing berhasil sebagai %s", v.ID.String())
	case *events.Connected:
		ensureBotOwner()
		if pairDone.Load() {
			pairReadyOnce.Do(func() { close(pairReadyCh) })
		}
	case *events.Message:
		if hasViewOnceMedia(v.Message) {
			cacheLastViewOnce(v.Info.Chat.String(), v.Message)
		}

		text := strings.TrimSpace(extractText(v.Message))
		if text == "" {
			return
		}
		if !botCfg.IsAllowed(v) {
			return
		}

		senderPhone := resolveSenderPhone(v.Info.Sender).User
		log.Printf("pesan dari %s (%s): %s", v.Info.PushName, senderPhone, text)

		if strings.EqualFold(text, "ping") {
			replyQuote(v, "pong")
			return
		}
		if strings.HasPrefix(text, "/") {
			go dispatch(v, text)
			return
		}
		go handleGameChatAnswer(v, text)
	}
}

// dispatch mengurai perintah "/cmd arg1 arg2" dan menjalankannya.
func dispatch(evt *events.Message, text string) {
	ctx := context.Background()
	cmdStart := time.Now()
	parts := strings.Fields(text)
	if len(parts) == 0 {
		return
	}
	cmd := strings.ToLower(strings.TrimPrefix(parts[0], "/"))
	args := parts[1:]
	chat := evt.Info.Chat
	isOwner := isSenderOwner(evt)

	switch cmd {
	// --- system ---
	case "ping":
		replyQuote(evt, pingDetail(ctx, cmdStart))
	case "uptime":
		replyQuote(evt, "⏱️ Uptime bot: *"+formatUptime(time.Since(startTime))+"*")
	case "help", "menu", "bantuan":
		replyQuote(evt, handleHelpCommand(evt))

	// --- owner & akses ---
	case "owner", "owners", "manageowner":
		if !isOwner {
			replyQuote(evt, "Perintah ini khusus untuk *Owner* bot.")
			return
		}
		replyQuote(evt, handleOwnerCommand(evt, args))
	case "private", "privatemode":
		if !isOwner {
			replyQuote(evt, "Perintah ini khusus untuk *Owner* bot.")
			return
		}
		replyQuote(evt, handlePrivateCommand(evt, args))
	case "gc", "group", "aksesgc":
		if !isOwner {
			replyQuote(evt, "Perintah ini khusus untuk *Owner* bot.")
			return
		}
		replyQuote(evt, handleGroupAccessCommand(evt, args))
	case "online":
		if !isOwner {
			replyQuote(evt, "Perintah ini khusus untuk *Owner* bot.")
			return
		}
		handleOnlineCommand(evt, args)
	case "autoupdate":
		if !isOwner {
			replyQuote(evt, "Perintah ini khusus untuk *Owner* bot.")
			return
		}
		replyQuote(evt, handleAutoUpdateCommand(evt, args))
	case "update":
		if !isOwner {
			replyQuote(evt, "Perintah ini khusus untuk *Owner* bot.")
			return
		}
		if msg := handleUpdateCommand(evt, args); msg != "" {
			replyQuote(evt, msg)
		}

	// --- downloader ---
	case "yt", "ytmp4", "youtube":
		handleYouTubeCommand(ctx, evt, args)
	case "ytmp3", "yta":
		handleYtMp3Command(ctx, evt, args)
	case "tt", "tiktok":
		handleTikTokCommand(ctx, evt, args)
	case "ig", "instagram":
		handleInstagramCommand(ctx, evt, args)
	case "fb", "facebook":
		handleFacebookCommand(ctx, evt, args)

	// --- creative ---
	case "s", "stiker", "sticker":
		handleStickerCommand(ctx, evt, args)
	case "brat", "bratsticker", "bratstiker":
		handleBratCommand(ctx, evt, args)
	case "hd", "remini", "upscale":
		handleHDCommand(ctx, evt, args)
	case "rvo", "viewonce", "vo", "readviewonce", "antiviewonce":
		handleRVOCommand(ctx, evt)
	case "swgc":
		if !isOwner {
			replyQuote(evt, "Perintah ini khusus untuk *Owner* bot.")
			return
		}
		handleSWGCCommand(ctx, evt, args)

	// --- manajemen grup (hanya owner) ---
	case "gi":
		if !isOwner {
			replyQuote(evt, "khusus owner")
			return
		}
		replyQuote(evt, groupInfo(ctx, client, chat))
	case "invite":
		if !isOwner {
			replyQuote(evt, "khusus owner")
			return
		}
		replyQuote(evt, groupInvite(ctx, client, chat))
	case "add":
		if !isOwner {
			replyQuote(evt, "khusus owner")
			return
		}
		replyQuote(evt, groupAdd(ctx, client, chat, args))
	case "remove":
		if !isOwner {
			replyQuote(evt, "khusus owner")
			return
		}
		replyQuote(evt, groupRemove(ctx, client, chat, args))
	case "promote":
		if !isOwner {
			replyQuote(evt, "khusus owner")
			return
		}
		replyQuote(evt, groupPromote(ctx, client, chat, args))
	case "demote":
		if !isOwner {
			replyQuote(evt, "khusus owner")
			return
		}
		replyQuote(evt, groupDemote(ctx, client, chat, args))
	case "leave":
		if !isOwner {
			replyQuote(evt, "khusus owner")
			return
		}
		replyQuote(evt, groupLeave(ctx, client, chat))

	// --- games ---
	default:
		_ = handleGameCommand(ctx, evt, cmd, args)
	}
}

func unwrapMessage(msg *waE2E.Message) *waE2E.Message {
	for i := 0; i < 4 && msg != nil; i++ {
		switch {
		case msg.GetEphemeralMessage() != nil:
			msg = msg.GetEphemeralMessage().GetMessage()
		case msg.GetViewOnceMessage() != nil:
			msg = msg.GetViewOnceMessage().GetMessage()
		case msg.GetViewOnceMessageV2() != nil:
			msg = msg.GetViewOnceMessageV2().GetMessage()
		case msg.GetViewOnceMessageV2Extension() != nil:
			msg = msg.GetViewOnceMessageV2Extension().GetMessage()
		case msg.GetDocumentWithCaptionMessage() != nil:
			msg = msg.GetDocumentWithCaptionMessage().GetMessage()
		default:
			return msg
		}
	}
	return msg
}

func extractText(msg *waE2E.Message) string {
	msg = unwrapMessage(msg)
	if msg == nil {
		return ""
	}
	if msg.GetConversation() != "" {
		return msg.GetConversation()
	}
	if ext := msg.GetExtendedTextMessage(); ext != nil {
		return ext.GetText()
	}
	if img := msg.GetImageMessage(); img != nil {
		return img.GetCaption()
	}
	if vid := msg.GetVideoMessage(); vid != nil {
		return vid.GetCaption()
	}
	return ""
}

func getContextInfo(msg *waE2E.Message) *waE2E.ContextInfo {
	msg = unwrapMessage(msg)
	if msg == nil {
		return nil
	}
	if ext := msg.GetExtendedTextMessage(); ext != nil {
		return ext.GetContextInfo()
	}
	if img := msg.GetImageMessage(); img != nil {
		return img.GetContextInfo()
	}
	if vid := msg.GetVideoMessage(); vid != nil {
		return vid.GetContextInfo()
	}
	if aud := msg.GetAudioMessage(); aud != nil {
		return aud.GetContextInfo()
	}
	return nil
}

func hasViewOnceMedia(msg *waE2E.Message) bool {
	if msg == nil {
		return false
	}
	if msg.GetViewOnceMessage() != nil || msg.GetViewOnceMessageV2() != nil || msg.GetViewOnceMessageV2Extension() != nil {
		return true
	}
	u := unwrapMessage(msg)
	if u == nil {
		return false
	}
	if img := u.GetImageMessage(); img != nil && img.GetViewOnce() {
		return true
	}
	if vid := u.GetVideoMessage(); vid != nil && vid.GetViewOnce() {
		return true
	}
	if aud := u.GetAudioMessage(); aud != nil && aud.GetViewOnce() {
		return true
	}
	return false
}

func findTargetMedia(msg *waE2E.Message, allowAudio bool) (*waE2E.ImageMessage, *waE2E.VideoMessage, *waE2E.AudioMessage) {
	checkMsg := func(m *waE2E.Message) (*waE2E.ImageMessage, *waE2E.VideoMessage, *waE2E.AudioMessage) {
		m = unwrapMessage(m)
		if m == nil {
			return nil, nil, nil
		}
		if img := m.GetImageMessage(); img != nil {
			return img, nil, nil
		}
		if vid := m.GetVideoMessage(); vid != nil {
			return nil, vid, nil
		}
		if allowAudio {
			if aud := m.GetAudioMessage(); aud != nil {
				return nil, nil, aud
			}
		}
		return nil, nil, nil
	}

	if ci := getContextInfo(msg); ci != nil && ci.GetQuotedMessage() != nil {
		if img, vid, aud := checkMsg(ci.GetQuotedMessage()); img != nil || vid != nil || aud != nil {
			return img, vid, aud
		}
	}
	return checkMsg(msg)
}

func cacheLastViewOnce(chatKey string, msg *waE2E.Message) {
	voMu.Lock()
	defer voMu.Unlock()
	viewOnceCache[chatKey] = msg
}

func getLastViewOnce(chatKey string) *waE2E.Message {
	voMu.Lock()
	defer voMu.Unlock()
	return viewOnceCache[chatKey]
}

func resolveSenderPhone(jid types.JID) types.JID {
	if jid.Server == types.HiddenUserServer && client != nil && client.Store != nil && client.Store.LIDs != nil {
		if pn, err := client.Store.LIDs.GetPNForLID(context.Background(), jid); err == nil && pn.User != "" {
			return pn
		}
	}
	return jid
}

func normalizeDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func normalizePhoneNumber(raw string) string {
	d := normalizeDigits(raw)
	if d == "" {
		return ""
	}
	if strings.HasPrefix(d, "0") && len(d) >= 9 {
		return "62" + d[1:]
	}
	if len(d) < 8 || len(d) > 15 {
		return ""
	}
	return d
}

func humanBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

func readPhoneNumber(fromFlag string) string {
	raw := strings.TrimSpace(fromFlag)
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("WA_PHONE"))
	}
	if raw == "" {
		fmt.Print("Masukkan nomor WhatsApp (dengan kode negara, contoh 6281234567890): ")
		reader := bufio.NewReader(os.Stdin)
		line, err := reader.ReadString('\n')
		if err != nil && len(line) == 0 {
			log.Fatalf("gagal membaca nomor: %v", err)
		}
		raw = strings.TrimSpace(line)
	}

	phone := normalizeDigits(raw)
	if phone == "" {
		log.Fatal("nomor WhatsApp tidak valid")
	}
	return phone
}

func ptr[T any](v T) *T {
	return &v
}

func quoteContext(evt *events.Message) *waE2E.ContextInfo {
	if evt == nil {
		return nil
	}
	ci := &waE2E.ContextInfo{
		StanzaID:    ptr(evt.Info.ID),
		Participant: ptr(evt.Info.Sender.ToNonAD().String()),
	}
	if q := extractText(evt.Message); q != "" {
		ci.QuotedMessage = &waE2E.Message{Conversation: ptr(q)}
	}
	return ci
}

func reply(to types.JID, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := client.SendMessage(ctx, to, &waE2E.Message{
		Conversation: &text,
	}); err != nil {
		log.Printf("gagal membalas ke %s: %v", to, err)
	}
}

func replyQuote(evt *events.Message, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := client.SendMessage(ctx, evt.Info.Chat, &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:        &text,
			ContextInfo: quoteContext(evt),
		},
	}); err != nil {
		log.Printf("gagal membalas ke %s: %v", evt.Info.Chat, err)
	}
}

func reactMsg(evt *events.Message, emoji string) {
	if evt == nil || client == nil {
		return
	}
	msg := client.BuildReaction(evt.Info.Chat, evt.Info.Sender, evt.Info.ID, emoji)
	_, _ = client.SendMessage(context.Background(), evt.Info.Chat, msg)
}

func sendImageMessage(ctx context.Context, to types.JID, data []byte, mimeType, caption string, quoted *events.Message) error {
	up, err := client.Upload(ctx, data, whatsmeow.MediaImage)
	if err != nil {
		return err
	}
	_, err = client.SendMessage(ctx, to, &waE2E.Message{
		ImageMessage: &waE2E.ImageMessage{
			URL:           ptr(up.URL),
			DirectPath:    ptr(up.DirectPath),
			MediaKey:      up.MediaKey,
			FileEncSHA256: up.FileEncSHA256,
			FileSHA256:    up.FileSHA256,
			FileLength:    ptr(up.FileLength),
			Mimetype:      ptr(orDefault(mimeType, "image/jpeg")),
			Caption:       ptrIfNotEmpty(caption),
			ViewOnce:      ptr(false),
			ContextInfo:   quoteContext(quoted),
		},
	})
	return err
}

func sendVideoMessage(ctx context.Context, to types.JID, data []byte, mimeType, caption string, quoted *events.Message) error {
	up, err := client.Upload(ctx, data, whatsmeow.MediaVideo)
	if err != nil {
		return err
	}
	_, err = client.SendMessage(ctx, to, &waE2E.Message{
		VideoMessage: &waE2E.VideoMessage{
			URL:           ptr(up.URL),
			DirectPath:    ptr(up.DirectPath),
			MediaKey:      up.MediaKey,
			FileEncSHA256: up.FileEncSHA256,
			FileSHA256:    up.FileSHA256,
			FileLength:    ptr(up.FileLength),
			Mimetype:      ptr(orDefault(mimeType, "video/mp4")),
			Caption:       ptrIfNotEmpty(caption),
			ViewOnce:      ptr(false),
			ContextInfo:   quoteContext(quoted),
		},
	})
	return err
}

func sendAudioMessage(ctx context.Context, to types.JID, data []byte, mimeType string, ptt bool, quoted *events.Message) error {
	up, err := client.Upload(ctx, data, whatsmeow.MediaAudio)
	if err != nil {
		return err
	}
	_, err = client.SendMessage(ctx, to, &waE2E.Message{
		AudioMessage: &waE2E.AudioMessage{
			URL:           ptr(up.URL),
			DirectPath:    ptr(up.DirectPath),
			MediaKey:      up.MediaKey,
			FileEncSHA256: up.FileEncSHA256,
			FileSHA256:    up.FileSHA256,
			FileLength:    ptr(up.FileLength),
			Mimetype:      ptr(orDefault(mimeType, "audio/mp4")),
			PTT:           ptr(ptt),
			ViewOnce:      ptr(false),
			ContextInfo:   quoteContext(quoted),
		},
	})
	return err
}

func sendStickerMessage(ctx context.Context, to types.JID, webpBytes []byte, quoted *events.Message) error {
	return sendStickerWithAnim(ctx, to, webpBytes, false, quoted)
}

func sendAnimatedStickerMessage(ctx context.Context, to types.JID, webpBytes []byte, quoted *events.Message) error {
	return sendStickerWithAnim(ctx, to, webpBytes, true, quoted)
}

func sendStickerWithAnim(ctx context.Context, to types.JID, webpBytes []byte, animated bool, quoted *events.Message) error {
	up, err := client.Upload(ctx, webpBytes, whatsmeow.MediaImage)
	if err != nil {
		return err
	}
	_, err = client.SendMessage(ctx, to, &waE2E.Message{
		StickerMessage: &waE2E.StickerMessage{
			URL:           ptr(up.URL),
			DirectPath:    ptr(up.DirectPath),
			MediaKey:      up.MediaKey,
			FileEncSHA256: up.FileEncSHA256,
			FileSHA256:    up.FileSHA256,
			FileLength:    ptr(up.FileLength),
			Mimetype:      ptr("image/webp"),
			IsAnimated:    ptr(animated),
			ContextInfo:   quoteContext(quoted),
		},
	})
	return err
}
