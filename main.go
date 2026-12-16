package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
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

// startTime mencatat kapan bot mulai jalan, untuk perhitungan uptime.
var startTime = time.Now()

func main() {
	phoneFlag := flag.String("phone", "", "nomor WhatsApp untuk pairing code (contoh: 6281234567890)")
	flag.Parse()

	ctx := context.Background()
	logger := waLog.Stdout("WA", "INFO", true)
	owners = NewOwnerManager("owners.json")

	container, err := sqlstore.New(ctx, "sqlite", "file:whatsmeow.db?_pragma=foreign_keys(1)", logger.Sub("DB"))
	if err != nil {
		log.Fatalf("gagal membuka database: %v", err)
	}

	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		log.Fatalf("gagal mengambil device: %v", err)
	}

	client = whatsmeow.NewClient(deviceStore, logger)
	client.AddEventHandler(handleEvent)

	if client.Store.ID == nil {
		// Belum pair: minta nomor HP lalu buat pairing code.
		phone := readPhoneNumber(*phoneFlag)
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
		// Sudah pernah pair: langsung connect.
		if err := client.Connect(); err != nil {
			log.Fatalf("gagal koneksi: %v", err)
		}
	}

	log.Println("bot berjalan, tunggu pesan masuk...")
	select {}
}

func handleEvent(evt interface{}) {
	switch v := evt.(type) {
	case *events.PairSuccess:
		log.Printf("pairing berhasil sebagai %s", v.ID.String())
	case *events.Message:
		from := v.Info.Sender.String()
		text := extractText(v.Message)
		log.Printf("pesan dari %s: %s", from, text)

		if text == "ping" {
			reply(v.Info.Chat, "pong")
			return
		}
		if strings.HasPrefix(text, "/") {
			dispatch(v, text)
		}
	}
}

// dispatch mengurai perintah "/cmd arg1 arg2" dan menjalankannya.
func dispatch(evt *events.Message, text string) {
	ctx := context.Background()
	cmdStart := time.Now()
	parts := strings.Fields(text)
	cmd := strings.ToLower(strings.TrimPrefix(parts[0], "/"))
	args := parts[1:]
	chat := evt.Info.Chat
	isOwner := owners.IsOwner(evt.Info.Sender)

	switch cmd {
	case "ping":
		reply(chat, pingDetail(ctx, cmdStart))
	// --- manajemen owner ---
	case "owner":
		if len(args) == 0 {
			reply(chat, "gunakan: /owner add|del|list [nomor]")
			return
		}
		switch strings.ToLower(args[0]) {
		case "add":
			if len(args) < 2 {
				reply(chat, "nomor diperlukan")
				return
			}
			owners.Add(strings.TrimPrefix(args[1], "+"))
			reply(chat, "owner ditambahkan")
		case "del":
			if len(args) < 2 {
				reply(chat, "nomor diperlukan")
				return
			}
			owners.Del(strings.TrimPrefix(args[1], "+"))
			reply(chat, "owner dihapus")
		case "list":
			if len(owners.List()) == 0 {
				reply(chat, "belum ada owner")
				return
			}
			reply(chat, "owner: "+strings.Join(owners.List(), ", "))
		}
	// --- manajemen grup (hanya owner) ---
	case "gi":
		if !isOwner {
			reply(chat, "khusus owner")
			return
		}
		reply(chat, groupInfo(ctx, client, chat))
	case "invite":
		if !isOwner {
			reply(chat, "khusus owner")
			return
		}
		reply(chat, groupInvite(ctx, client, chat))
	case "add":
		if !isOwner {
			reply(chat, "khusus owner")
			return
		}
		reply(chat, groupAdd(ctx, client, chat, args))
	case "remove":
		if !isOwner {
			reply(chat, "khusus owner")
			return
		}
		reply(chat, groupRemove(ctx, client, chat, args))
	case "promote":
		if !isOwner {
			reply(chat, "khusus owner")
			return
		}
		reply(chat, groupPromote(ctx, client, chat, args))
	case "demote":
		if !isOwner {
			reply(chat, "khusus owner")
			return
		}
		reply(chat, groupDemote(ctx, client, chat, args))
	case "leave":
		if !isOwner {
			reply(chat, "khusus owner")
			return
		}
		reply(chat, groupLeave(ctx, client, chat))
	}
}

func extractText(msg *waE2E.Message) string {
	if msg.GetConversation() != "" {
		return msg.GetConversation()
	}
	if ext := msg.GetExtendedTextMessage(); ext != nil {
		return ext.GetText()
	}
	return ""
}

// pingDetail menyusun laporan status bot yang lebih rinci.
func pingDetail(ctx context.Context, start time.Time) string {
	groups, _ := client.GetJoinedGroups(ctx)
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	return fmt.Sprintf(
		"pong!\nlatensi: %s\nuptime: %s\ngrup: %d\nowner: %d\ngoroutine: %d\nmem.heap: %s\ngo: %s",
		time.Since(start).Round(time.Millisecond),
		time.Since(startTime).Round(time.Second),
		len(groups), len(owners.List()), runtime.NumGoroutine(),
		humanBytes(mem.HeapAlloc), runtime.Version(),
	)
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

	var b strings.Builder
	for _, r := range raw {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	phone := b.String()
	if phone == "" {
		log.Fatal("nomor WhatsApp tidak valid")
	}
	return phone
}

func reply(to types.JID, text string) {
	_, err := client.SendMessage(context.Background(), to, &waE2E.Message{
		Conversation: &text,
	})
	if err != nil {
		log.Printf("gagal membalas: %v", err)
	}
}
