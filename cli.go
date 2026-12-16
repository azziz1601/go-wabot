package main

import (
	"bufio"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type botPaths struct {
	DataDir    string
	DBPath     string
	OwnersPath string
	ConfigPath string
	ScoresPath string
	PIDPath    string
	LogPath    string
}

type cliOptions struct {
	DataDir    string
	Phone      string
	Help       bool
	Version    bool
	Reset      bool
	Check      bool
	Yes        bool
	Background bool
	Foreground bool
	Command    string
	Args       []string
}

func parseCLIArgs(rawArgs []string) cliOptions {
	var opts cliOptions
	var pos []string

	for i := 0; i < len(rawArgs); i++ {
		a := rawArgs[i]
		switch {
		case a == "-h" || a == "--help" || a == "-help":
			opts.Help = true
		case a == "-v" || a == "--version" || a == "-version":
			opts.Version = true
		case a == "--reset" || a == "-reset":
			opts.Reset = true
		case a == "--check" || a == "-check":
			opts.Check = true
		case a == "-y" || a == "--yes":
			opts.Yes = true
		case a == "-bg" || a == "--bg" || a == "-background" || a == "--background":
			opts.Background = true
		case a == "-fg" || a == "--fg" || a == "-foreground" || a == "--foreground":
			opts.Foreground = true
		case a == "-d" || a == "--data-dir" || a == "-data-dir":
			if i+1 < len(rawArgs) {
				i++
				opts.DataDir = rawArgs[i]
			}
		case strings.HasPrefix(a, "--data-dir="):
			opts.DataDir = strings.TrimPrefix(a, "--data-dir=")
		case strings.HasPrefix(a, "-data-dir="):
			opts.DataDir = strings.TrimPrefix(a, "-data-dir=")
		case a == "-p" || a == "--phone" || a == "-phone":
			if i+1 < len(rawArgs) {
				i++
				opts.Phone = rawArgs[i]
			}
		case strings.HasPrefix(a, "--phone="):
			opts.Phone = strings.TrimPrefix(a, "--phone=")
		case strings.HasPrefix(a, "-phone="):
			opts.Phone = strings.TrimPrefix(a, "-phone=")
		default:
			pos = append(pos, a)
		}
	}

	if len(pos) > 0 {
		opts.Command = strings.ToLower(pos[0])
		opts.Args = pos[1:]
	} else if opts.Phone != "" {
		opts.Command = "pair"
	} else if opts.Foreground {
		opts.Command = "run"
	} else {
		opts.Command = "tui"
	}
	return opts
}

func resolveDataDir(flagDir string) (string, error) {
	dir := strings.TrimSpace(flagDir)
	if dir == "" {
		dir = strings.TrimSpace(os.Getenv("WA_DATA_DIR"))
	}
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			dir = filepath.Join(home, ".go-wabot")
		} else {
			dir = ".go-wabot"
		}
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

func resolveBotPaths(dataDir string) botPaths {
	dbPath := strings.TrimSpace(os.Getenv("WA_DB"))
	if dbPath == "" {
		dbPath = filepath.Join(dataDir, "whatsmeow.db")
	}
	return botPaths{
		DataDir:    dataDir,
		DBPath:     dbPath,
		OwnersPath: filepath.Join(dataDir, "owners.json"),
		ConfigPath: filepath.Join(dataDir, "bot_config.json"),
		ScoresPath: filepath.Join(dataDir, "game_scores.json"),
		PIDPath:    filepath.Join(dataDir, "go-wabot.pid"),
		LogPath:    filepath.Join(dataDir, "go-wabot.log"),
	}
}

func migrateLegacyDataFiles(p botPaths) {
	moveIfNeeded := func(oldName, newPath string) bool {
		oldAbs, err1 := filepath.Abs(oldName)
		newAbs, err2 := filepath.Abs(newPath)
		if err1 != nil || err2 != nil || oldAbs == newAbs {
			return false
		}
		if _, err := os.Stat(newAbs); err == nil {
			return false
		}
		info, err := os.Stat(oldAbs)
		if err != nil || info.IsDir() {
			return false
		}
		if err := os.Rename(oldAbs, newAbs); err == nil {
			return true
		}
		src, err := os.Open(oldAbs)
		if err != nil {
			return false
		}
		dst, err := os.OpenFile(newAbs, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			src.Close()
			return false
		}
		_, copyErr := io.Copy(dst, src)
		src.Close()
		dst.Close()
		if copyErr != nil {
			_ = os.Remove(newAbs)
			return false
		}
		_ = os.Remove(oldAbs)
		return true
	}

	if moveIfNeeded("whatsmeow.db", p.DBPath) {
		moveIfNeeded("whatsmeow.db-wal", p.DBPath+"-wal")
		moveIfNeeded("whatsmeow.db-shm", p.DBPath+"-shm")
	}
	moveIfNeeded("owners.json", p.OwnersPath)
	moveIfNeeded("bot_config.json", p.ConfigPath)
	moveIfNeeded("game_scores.json", p.ScoresPath)
}

func readPairedJID(dbPath string) string {
	if _, err := os.Stat(dbPath); err != nil {
		return ""
	}
	dsn := "file:" + dbPath + "?mode=ro&_pragma=busy_timeout(2000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return ""
	}
	defer db.Close()
	var jid string
	if err := db.QueryRow("SELECT jid FROM whatsmeow_device LIMIT 1").Scan(&jid); err != nil {
		return ""
	}
	return jid
}

func removeSessionDB(dbPath string) {
	for _, s := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		_ = os.Remove(s)
	}
}

func readAlivePID(pidPath string) int {
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		_ = os.Remove(pidPath)
		return 0
	}
	if !isProcessAlive(pid) {
		_ = os.Remove(pidPath)
		return 0
	}
	return pid
}

func writePIDFile(pidPath string, pid int) error {
	return os.WriteFile(pidPath, []byte(strconv.Itoa(pid)+"\n"), 0o600)
}

func removeOwnPIDFile(pidPath string) {
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		return
	}
	if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid == os.Getpid() {
		_ = os.Remove(pidPath)
	}
}

func startDaemon(paths botPaths) (int, error) {
	if pid := readAlivePID(paths.PIDPath); pid > 0 {
		return pid, nil
	}
	if info, err := os.Stat(paths.LogPath); err == nil && info.Size() > 10*1024*1024 {
		_ = os.Rename(paths.LogPath, paths.LogPath+".1")
	}
	logFile, err := os.OpenFile(paths.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, fmt.Errorf("gagal membuka file log: %w", err)
	}
	exe, err := resolveExecutablePath()
	if err != nil {
		logFile.Close()
		return 0, err
	}

	cmd := exec.Command(exe, "run", "--foreground", "--data-dir", paths.DataDir)
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = daemonSysProcAttr()

	if err := cmd.Start(); err != nil {
		logFile.Close()
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = logFile.Close()
	_ = writePIDFile(paths.PIDPath, pid)
	_ = cmd.Process.Release()

	time.Sleep(400 * time.Millisecond)
	if !isProcessAlive(pid) {
		_ = os.Remove(paths.PIDPath)
		return 0, fmt.Errorf("bot langsung berhenti saat start; cek log dengan 'go-wabot log'")
	}
	_ = ensureAutoStart(paths)
	return pid, nil
}

func stopDaemon(paths botPaths) (int, bool, error) {
	pid := readAlivePID(paths.PIDPath)
	if pid == 0 {
		return 0, false, nil
	}
	if err := terminateProcess(pid); err != nil {
		_ = os.Remove(paths.PIDPath)
		return pid, false, err
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !isProcessAlive(pid) {
			_ = os.Remove(paths.PIDPath)
			return pid, true, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = forceKillProcess(pid)
	time.Sleep(200 * time.Millisecond)
	_ = os.Remove(paths.PIDPath)
	return pid, true, nil
}

func confirmCLI(prompt string, autoYes bool) bool {
	if autoYes {
		return true
	}
	fmt.Printf("%s [y/N]: ", prompt)
	r := bufio.NewReader(os.Stdin)
	ans, _ := r.ReadString('\n')
	ans = strings.ToLower(strings.TrimSpace(ans))
	return ans == "y" || ans == "yes"
}

func runCLICommand(opts cliOptions, paths botPaths) int {
	if opts.Version || opts.Command == "version" {
		exe, _ := resolveExecutablePath()
		fmt.Printf("go-wabot %s (%s %s/%s)\n", shortSHA(buildSHA), runtime.Version(), runtime.GOOS, runtime.GOARCH)
		fmt.Printf("Binary   : %s\n", exe)
		fmt.Printf("Data dir : %s\n", paths.DataDir)
		return 0
	}

	if opts.Help || opts.Command == "help" {
		printCLIHelp(paths.DataDir)
		return 0
	}

	switch opts.Command {
	case "tui", "ui":
		return runTUI(paths)
	case "stop":
		return cliStop(paths)
	case "restart":
		return cliRestart(paths)
	case "log", "logs":
		return cliLog(paths)
	case "status", "info":
		return cliStatus(paths)
	case "logout":
		return cliLogout(opts, paths)
	case "owner":
		return cliOwner(opts.Args)
	case "private":
		return cliPrivate(opts.Args)
	case "gc":
		return cliGroupAccess(opts.Args)
	case "autoupdate":
		return cliAutoUpdate(opts.Args)
	case "ff", "online":
		return cliFFOnline(opts.Args)
	case "update":
		return cliUpdate(opts, paths)
	case "top", "scores":
		return cliScores(opts)
	default:
		fmt.Fprintf(os.Stderr, "Perintah tidak dikenal: %q\nJalankan 'go-wabot help' untuk melihat daftar perintah.\n", opts.Command)
		return 1
	}
}

func printCLIHelp(dataDir string) {
	fmt.Printf(`go-wabot (%s) - Bot WhatsApp berbasis Go (whatsmeow)

PENGGUNAAN:
  go-wabot                 Buka dashboard TUI interaktif
  go-wabot <perintah>      Jalankan perintah CLI langsung

PERINTAH UTAMA:
  tui                      Buka dashboard TUI interaktif (default)
  pair [nomor] [-bg]       Pairing WhatsApp (-bg otomatis jalan di background)
  run [-fg]                Jalankan bot yang sudah pairing di background
  stop                     Hentikan bot yang berjalan di background
  restart                  Restart bot di background
  log                      Pantau output log bot secara realtime (Ctrl+C keluar)
  status                   Lihat status proses, sesi WA, owner, & pengaturan
  logout                   Hentikan bot & hapus sesi WhatsApp

KELOLA BOT & AKSES:
  owner list|add|del       Kelola nomor owner bot
  private [on|off]         Atur / lihat mode private
  gc mode|allow|block|list Atur akses grup
  autoupdate [on|off]      Atur / lihat auto-update
  ff check|watch|list|stop Cek & jadwal online Free Fire
  scores [reset]           Lihat / reset leaderboard poin game
  update [--check]         Cek atau update binary dari GitHub Release
  version                  Tampilkan versi build dan lokasi folder data

OPSI GLOBAL:
  -bg, --background        (khusus pair) Otomatis jalan di background setelah pairing
  -fg, --foreground        (khusus run) Jalankan langsung di terminal (foreground)
  --reset                  (khusus pair) Hapus sesi lama sebelum pairing ulang
  -p, --phone <nomor>      Nomor WhatsApp untuk pairing (env: WA_PHONE)
  -d, --data-dir <folder>  Folder penyimpanan bot (default: %s)
  -y, --yes                Lewati konfirmasi

CONTOH CEPAT:
  go-wabot pair 6281234567890 -bg
  go-wabot log
  go-wabot stop
  go-wabot run
`, shortSHA(buildSHA), dataDir)
}

func cliStop(paths botPaths) int {
	removeAutoStart(paths)
	pid, stopped, err := stopDaemon(paths)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Gagal menghentikan bot (PID %d): %v\n", pid, err)
		return 1
	}
	if !stopped {
		fmt.Println("Bot tidak sedang berjalan (auto-start dinonaktifkan).")
		return 0
	}
	fmt.Printf("Bot dihentikan (PID %d).\n", pid)
	return 0
}

func cliRestart(paths botPaths) int {
	if readPairedJID(paths.DBPath) == "" {
		fmt.Fprintln(os.Stderr, "Belum ada sesi pairing. Jalankan 'go-wabot pair -bg' terlebih dahulu.")
		return 1
	}
	if pid, stopped, _ := stopDaemon(paths); stopped {
		fmt.Printf("Bot lama dihentikan (PID %d).\n", pid)
	}
	pid, err := startDaemon(paths)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Gagal menjalankan bot:", err)
		return 1
	}
	fmt.Printf("✅ Bot berjalan kembali di background (PID %d).\nPantau log: go-wabot log\n", pid)
	return 0
}

func cliLog(paths botPaths) int {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	fmt.Printf("Memantau log: %s (tekan Ctrl+C untuk keluar)\n", paths.LogPath)
	fmt.Println("────────────────────────────────")

	for {
		if _, err := os.Stat(paths.LogPath); err == nil {
			break
		}
		select {
		case <-sigCh:
			fmt.Println()
			return 0
		case <-time.After(300 * time.Millisecond):
		}
	}

	var offset int64
	if info, err := os.Stat(paths.LogPath); err == nil {
		start := info.Size() - 32*1024
		if start < 0 {
			start = 0
		}
		if f, err := os.Open(paths.LogPath); err == nil {
			_, _ = f.Seek(start, io.SeekStart)
			tail, _ := io.ReadAll(f)
			_ = f.Close()
			lines := strings.Split(strings.TrimRight(string(tail), "\n"), "\n")
			if len(lines) > 40 {
				lines = lines[len(lines)-40:]
			}
			if len(lines) > 0 && !(len(lines) == 1 && lines[0] == "") {
				fmt.Println(strings.Join(lines, "\n"))
			}
			offset = info.Size()
		}
	}

	buf := make([]byte, 8192)
	for {
		select {
		case <-sigCh:
			fmt.Println()
			return 0
		case <-time.After(150 * time.Millisecond):
		}

		info, err := os.Stat(paths.LogPath)
		if err != nil {
			continue
		}
		if info.Size() < offset {
			offset = 0
		}
		if info.Size() == offset {
			continue
		}
		f, err := os.Open(paths.LogPath)
		if err != nil {
			continue
		}
		_, _ = f.Seek(offset, io.SeekStart)
		for {
			n, rErr := f.Read(buf)
			if n > 0 {
				_, _ = os.Stdout.Write(buf[:n])
				offset += int64(n)
			}
			if rErr != nil {
				break
			}
		}
		_ = f.Close()
	}
}

func cliStatus(paths botPaths) int {
	exe, _ := resolveExecutablePath()
	pid := readAlivePID(paths.PIDPath)
	procStatus := "Mati (tidak berjalan)"
	if pid > 0 {
		procStatus = fmt.Sprintf("Aktif di background (PID %d)", pid)
	}

	jid := readPairedJID(paths.DBPath)
	pairStatus := "Belum pairing"
	if jid != "" {
		pairStatus = "Terhubung (" + jid + ")"
	}

	dbSize := "-"
	if info, err := os.Stat(paths.DBPath); err == nil {
		dbSize = humanBytes(uint64(info.Size()))
	}
	logSize := "-"
	if info, err := os.Stat(paths.LogPath); err == nil {
		logSize = humanBytes(uint64(info.Size()))
	}

	snap := botCfg.Snapshot()
	ownerList := owners.List()
	if botNum := strings.Split(jid, ":")[0]; botNum != "" {
		if p := normalizePhoneNumber(botNum); p != "" && !containsStr(ownerList, p) {
			ownerList = append([]string{p + " (bot)"}, ownerList...)
		}
	}

	fmt.Println("STATUS GO-WABOT")
	fmt.Println("────────────────────────────────")
	fmt.Printf("Proses      : %s\n", procStatus)
	fmt.Printf("Auto-start  : %s\n", autoStartStatus())
	fmt.Printf("Binary      : %s\n", exe)
	fmt.Printf("Build       : %s (%s)\n", shortSHA(buildSHA), runtime.Version())
	fmt.Printf("Data dir    : %s\n", paths.DataDir)
	fmt.Printf("Database    : %s (%s)\n", paths.DBPath, dbSize)
	fmt.Printf("File log    : %s (%s)\n", paths.LogPath, logSize)
	fmt.Printf("Sesi WA     : %s\n", pairStatus)
	fmt.Printf("Owner       : %s\n", orDefault(strings.Join(ownerList, ", "), "(otomatis setelah pairing)"))
	fmt.Printf("Private     : %v\n", snap.PrivateMode)
	fmt.Printf("Group mode  : %s (allow: %d, block: %d)\n", snap.GroupMode, len(snap.AllowGroups), len(snap.BlockGroups))
	fmt.Printf("Auto-update : %v\n", snap.AutoUpdate)
	fmt.Printf("Jadwal FF   : %d aktif\n", len(snap.OnlineSchedules))
	for _, sc := range snap.OnlineSchedules {
		fmt.Printf("  - %s setiap %s\n", sc.ID, fmtInterval(sc.IntervalSecs))
	}
	return 0
}

func cliLogout(opts cliOptions, paths botPaths) int {
	if !confirmCLI("Hapus sesi WhatsApp di "+paths.DBPath+"?", opts.Yes) {
		fmt.Println("Dibatalkan.")
		return 0
	}
	removeAutoStart(paths)
	if pid, stopped, _ := stopDaemon(paths); stopped {
		fmt.Printf("Bot dihentikan (PID %d).\n", pid)
	}
	removeSessionDB(paths.DBPath)
	fmt.Println("Sesi WhatsApp dihapus. Jalankan 'go-wabot pair -bg' untuk pairing ulang.")
	return 0
}

func cliOwner(args []string) int {
	if len(args) == 0 || strings.EqualFold(args[0], "list") {
		list := owners.List()
		if len(list) == 0 {
			fmt.Println("Belum ada owner terdaftar.")
			return 0
		}
		fmt.Println("Daftar Owner:")
		for _, o := range list {
			fmt.Println(" -", o)
		}
		return 0
	}
	switch strings.ToLower(args[0]) {
	case "add", "tambah":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "Gunakan: go-wabot owner add <nomor>")
			return 1
		}
		p := normalizePhoneNumber(args[1])
		if p == "" {
			fmt.Fprintln(os.Stderr, "Nomor tidak valid:", args[1])
			return 1
		}
		if owners.Add(p) {
			fmt.Println("Owner ditambahkan:", p)
		} else {
			fmt.Println("Owner sudah terdaftar:", p)
		}
		return 0
	case "del", "delete", "rm", "hapus":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "Gunakan: go-wabot owner del <nomor>")
			return 1
		}
		p := normalizePhoneNumber(args[1])
		if p == "" {
			fmt.Fprintln(os.Stderr, "Nomor tidak valid:", args[1])
			return 1
		}
		if owners.Del(p) {
			fmt.Println("Owner dihapus:", p)
		} else {
			fmt.Println("Nomor tidak ditemukan di daftar owner:", p)
		}
		return 0
	default:
		fmt.Fprintln(os.Stderr, "Gunakan: go-wabot owner [list|add|del] <nomor>")
		return 1
	}
}

func cliPrivate(args []string) int {
	if len(args) == 0 {
		fmt.Printf("Private mode: %v\n", botCfg.PrivateMode())
		return 0
	}
	switch strings.ToLower(args[0]) {
	case "on", "1", "true":
		botCfg.SetPrivateMode(true)
		fmt.Println("Private mode: ON")
		return 0
	case "off", "0", "false":
		botCfg.SetPrivateMode(false)
		fmt.Println("Private mode: OFF")
		return 0
	default:
		fmt.Fprintln(os.Stderr, "Gunakan: go-wabot private [on|off]")
		return 1
	}
}

func cliGroupAccess(args []string) int {
	snap := botCfg.Snapshot()
	if len(args) == 0 || strings.EqualFold(args[0], "list") {
		fmt.Printf("Mode: %s\n", snap.GroupMode)
		fmt.Printf("Allow (%d): %s\n", len(snap.AllowGroups), strings.Join(snap.AllowGroups, ", "))
		fmt.Printf("Block (%d): %s\n", len(snap.BlockGroups), strings.Join(snap.BlockGroups, ", "))
		return 0
	}
	sub := strings.ToLower(args[0])
	switch sub {
	case "mode":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "Gunakan: go-wabot gc mode <all|whitelist|blacklist>")
			return 1
		}
		m := strings.ToLower(args[1])
		if m != "all" && m != "whitelist" && m != "blacklist" {
			fmt.Fprintln(os.Stderr, "Mode harus all, whitelist, atau blacklist.")
			return 1
		}
		botCfg.SetGroupMode(m)
		fmt.Println("Group mode diubah ke:", m)
		return 0
	case "allow", "block", "unallow", "unblock":
		if len(args) < 2 {
			fmt.Fprintf(os.Stderr, "Gunakan: go-wabot gc %s <id_grup>\n", sub)
			return 1
		}
		g := normalizeGroupID(args[1])
		if g == "" {
			fmt.Fprintln(os.Stderr, "ID grup tidak valid.")
			return 1
		}
		switch sub {
		case "allow":
			botCfg.AllowGroup(g)
		case "block":
			botCfg.BlockGroup(g)
		case "unallow":
			botCfg.UnallowGroup(g)
		case "unblock":
			botCfg.UnblockGroup(g)
		}
		fmt.Printf("Berhasil %s grup: %s\n", sub, g)
		return 0
	default:
		fmt.Fprintln(os.Stderr, "Gunakan: go-wabot gc [mode|allow|block|unallow|unblock|list]")
		return 1
	}
}

func cliAutoUpdate(args []string) int {
	if len(args) == 0 {
		fmt.Printf("Auto-update: %v (build: %s)\n", botCfg.Snapshot().AutoUpdate, shortSHA(buildSHA))
		return 0
	}
	switch strings.ToLower(args[0]) {
	case "on", "1", "true":
		botCfg.SetAutoUpdate(true)
		fmt.Printf("Auto-update: ON (cek tiap %d menit)\n", int(updateInterval.Minutes()))
		return 0
	case "off", "0", "false":
		botCfg.SetAutoUpdate(false)
		fmt.Println("Auto-update: OFF")
		return 0
	default:
		fmt.Fprintln(os.Stderr, "Gunakan: go-wabot autoupdate [on|off]")
		return 1
	}
}

func cliFFOnline(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Gunakan: go-wabot ff [check <id>|watch <id> <interval>|list|stop [id]]")
		return 1
	}
	sub := strings.ToLower(args[0])
	switch sub {
	case "list":
		snap := botCfg.Snapshot()
		if len(snap.OnlineSchedules) == 0 {
			fmt.Println("Tidak ada jadwal cek FF aktif.")
			return 0
		}
		for _, sc := range snap.OnlineSchedules {
			fmt.Printf(" - %s setiap %s\n", sc.ID, fmtInterval(sc.IntervalSecs))
		}
		return 0
	case "stop":
		target := ""
		if len(args) > 1 {
			target = strings.TrimSpace(args[1])
		}
		botCfg.UpdateSchedules(func(cur []OnlineSchedule) []OnlineSchedule {
			if target == "" {
				return nil
			}
			var out []OnlineSchedule
			for _, sc := range cur {
				if sc.ID != target {
					out = append(out, sc)
				}
			}
			return out
		})
		if target == "" {
			fmt.Println("Semua jadwal FF dihentikan.")
		} else {
			fmt.Println("Jadwal FF dihentikan untuk:", target)
		}
		return 0
	case "watch":
		if len(args) < 3 {
			fmt.Fprintln(os.Stderr, "Gunakan: go-wabot ff watch <id_ff> <interval>")
			return 1
		}
		id := strings.TrimSpace(args[1])
		secs, ok := parseIntervalSecs(args[2])
		if !ok || secs < 30 {
			fmt.Fprintln(os.Stderr, "Interval tidak valid (minimal 30s).")
			return 1
		}
		botCfg.UpdateSchedules(func(cur []OnlineSchedule) []OnlineSchedule {
			for i := range cur {
				if cur[i].ID == id {
					cur[i].IntervalSecs = secs
					cur[i].NextRun = 0
					return cur
				}
			}
			return append(cur, OnlineSchedule{ID: id, IntervalSecs: secs})
		})
		fmt.Printf("Jadwal FF aktif: %s setiap %s\n", id, fmtInterval(secs))
		return 0
	case "check":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "Gunakan: go-wabot ff check <id_ff>")
			return 1
		}
		args = args[1:]
		fallthrough
	default:
		res, err := checkFFOnline(strings.TrimSpace(args[0]))
		if err != nil {
			fmt.Fprintln(os.Stderr, "Gagal cek FF:", err)
			return 1
		}
		fmt.Println(strings.ReplaceAll(formatFFResult(res, false, ""), "*", ""))
		return 0
	}
}

func cliUpdate(opts cliOptions, paths botPaths) int {
	if opts.Check {
		rel, err := fetchReleaseMeta()
		if err != nil {
			fmt.Fprintln(os.Stderr, "Gagal cek rilis:", err)
			return 1
		}
		if buildSHA != "dev" && strings.EqualFold(rel.SHA, buildSHA) {
			fmt.Printf("Sudah versi terbaru (%s).\n", shortSHA(buildSHA))
		} else {
			fmt.Printf("Versi baru tersedia: %s (terpasang: %s)\n", shortSHA(rel.SHA), shortSHA(buildSHA))
			fmt.Println("Jalankan 'go-wabot update' untuk memperbarui.")
		}
		return 0
	}
	msg, updated, err := checkAndApplyUpdate(true)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Update gagal:", err)
		return 1
	}
	fmt.Println(msg)
	if updated && readAlivePID(paths.PIDPath) > 0 {
		fmt.Println("Memulai ulang bot background...")
		return cliRestart(paths)
	}
	return 0
}

func cliScores(opts cliOptions) int {
	if len(opts.Args) > 0 && strings.EqualFold(opts.Args[0], "reset") {
		if !confirmCLI("Reset semua poin game?", opts.Yes) {
			fmt.Println("Dibatalkan.")
			return 0
		}
		gameScores.Reset()
		fmt.Println("Semua poin game direset.")
		return 0
	}
	top := gameScores.Top(20)
	if len(top) == 0 {
		fmt.Println("Belum ada skor game tercatat.")
		return 0
	}
	fmt.Println("LEADERBOARD POIN")
	fmt.Println("────────────────────────────────")
	for i, item := range top {
		fmt.Printf("%2d. %-16s %d poin\n", i+1, item.User, item.Score)
	}
	return 0
}
