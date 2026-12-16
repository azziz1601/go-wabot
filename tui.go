package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

type tuiState struct {
	paths botPaths
	tab   int // 0: Dashboard, 1: Log, 2: Owner & Akses, 3: Free Fire, 4: Leaderboard

	dashIdx   int
	accessIdx int
	ffIdx     int

	logLines   []string
	logScroll  int  // 0 = bottom (follow)
	logFollow  bool // auto-follow tail

	notice    string
	noticeErr bool
	noticeAt  time.Time

	savedTTY string
}

func isStdinTTY() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

func sttyCmd(args ...string) (string, error) {
	cmd := exec.Command("stty", args...)
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func enterRawTTY() (string, error) {
	saved, err := sttyCmd("-g")
	if err != nil {
		return "", err
	}
	if _, err := sttyCmd("-icanon", "-echo", "min", "0", "time", "1"); err != nil {
		return "", err
	}
	return saved, nil
}

func restoreTTY(saved string) {
	if saved != "" {
		_, _ = sttyCmd(saved)
	} else {
		_, _ = sttyCmd("sane")
	}
}

func getTermSize() (int, int) {
	out, err := sttyCmd("size")
	if err == nil {
		parts := strings.Fields(out)
		if len(parts) == 2 {
			rows, e1 := strconv.Atoi(parts[0])
			cols, e2 := strconv.Atoi(parts[1])
			if e1 == nil && e2 == nil && rows >= 12 && cols >= 40 {
				return rows, cols
			}
		}
	}
	return 24, 80
}

func runTUI(paths botPaths) int {
	if !isStdinTTY() {
		printCLIHelp(paths.DataDir)
		return 0
	}

	saved, err := enterRawTTY()
	if err != nil {
		printCLIHelp(paths.DataDir)
		return 0
	}

	st := &tuiState{
		paths:     paths,
		logFollow: true,
		savedTTY:  saved,
	}

	cleanup := func() {
		fmt.Print("\x1b[?25h\x1b[?1049l")
		restoreTTY(saved)
	}
	defer cleanup()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	fmt.Print("\x1b[?1049h\x1b[?25l\x1b[2J")

	buf := make([]byte, 32)
	lastRefresh := time.Time{}

	for {
		select {
		case <-sigCh:
			return 0
		default:
		}

		if time.Since(lastRefresh) >= 350*time.Millisecond {
			st.reloadLogs()
			st.render()
			lastRefresh = time.Now()
		}

		n, rErr := os.Stdin.Read(buf)
		if n > 0 {
			key := decodeKey(buf[:n])
			if key == "quit" {
				return 0
			}
			if st.handleKey(key) {
				st.reloadLogs()
				st.render()
				lastRefresh = time.Now()
			}
		} else if rErr != nil && rErr != io.EOF {
			time.Sleep(50 * time.Millisecond)
		}
	}
}

func decodeKey(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	s := string(b)
	switch {
	case b[0] == 3: // Ctrl+C
		return "quit"
	case s == "\x1b[A" || s == "\x1bOA":
		return "up"
	case s == "\x1b[B" || s == "\x1bOB":
		return "down"
	case s == "\x1b[C" || s == "\x1bOC":
		return "right"
	case s == "\x1b[D" || s == "\x1bOD":
		return "left"
	case s == "\x1b[5~":
		return "pgup"
	case s == "\x1b[6~":
		return "pgdn"
	case s == "\x1b[H" || s == "\x1b[1~" || s == "\x1bOH":
		return "home"
	case s == "\x1b[F" || s == "\x1b[4~" || s == "\x1bOF":
		return "end"
	case b[0] == 27 && len(b) == 1:
		return "esc"
	case b[0] == '\t':
		return "tab"
	case b[0] == '\r' || b[0] == '\n':
		return "enter"
	case b[0] == 127 || b[0] == 8:
		return "backspace"
	default:
		r, _ := utf8.DecodeRune(b)
		if r == 'q' || r == 'Q' {
			return "quit"
		}
		return string(r)
	}
}

func (st *tuiState) setNotice(msg string, isErr bool) {
	st.notice = msg
	st.noticeErr = isErr
	st.noticeAt = time.Now()
}

func (st *tuiState) reloadLogs() {
	raw, err := readLogTailBytes(st.paths.LogPath, 96*1024)
	if err != nil || len(raw) == 0 {
		st.logLines = nil
		return
	}
	text := strings.ReplaceAll(string(raw), "\r", "")
	text = strings.TrimRight(text, "\n")
	if text == "" {
		st.logLines = nil
		return
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 400 {
		lines = lines[len(lines)-400:]
	}
	st.logLines = lines
	if st.logFollow {
		st.logScroll = 0
	}
}

func readLogTailBytes(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	start := info.Size() - maxBytes
	if start < 0 {
		start = 0
	}
	_, _ = f.Seek(start, io.SeekStart)
	return io.ReadAll(f)
}

func (st *tuiState) handleKey(key string) bool {
	switch key {
	case "tab", "right":
		st.tab = (st.tab + 1) % 5
		return true
	case "left":
		st.tab = (st.tab + 4) % 5
		return true
	case "1", "2", "3", "4", "5":
		st.tab = int(key[0] - '1')
		return true
	}

	switch st.tab {
	case 0:
		return st.handleDashboardKey(key)
	case 1:
		return st.handleLogKey(key)
	case 2:
		return st.handleAccessKey(key)
	case 3:
		return st.handleFFKey(key)
	case 4:
		return st.handleScoreKey(key)
	}
	return false
}

func (st *tuiState) handleDashboardKey(key string) bool {
	const itemCount = 6
	switch key {
	case "up", "k":
		st.dashIdx = (st.dashIdx + itemCount - 1) % itemCount
		return true
	case "down", "j":
		st.dashIdx = (st.dashIdx + 1) % itemCount
		return true
	case "enter", " ":
		st.execDashboardAction(st.dashIdx)
		return true
	}
	return false
}

func (st *tuiState) execDashboardAction(idx int) {
	switch idx {
	case 0: // Start / Stop Bot (Background)
		if pid := readAlivePID(st.paths.PIDPath); pid > 0 {
			removeAutoStart(st.paths)
			if stoppedPID, ok, err := stopDaemon(st.paths); err != nil {
				st.setNotice("Gagal stop bot: "+err.Error(), true)
			} else if ok {
				st.setNotice(fmt.Sprintf("Bot dihentikan (PID %d), auto-start nonaktif.", stoppedPID), false)
			}
			return
		}
		if readPairedJID(st.paths.DBPath) == "" {
			st.setNotice("Belum pairing! Pilih menu Pairing WhatsApp terlebih dahulu.", true)
			return
		}
		pid, err := startDaemon(st.paths)
		if err != nil {
			st.setNotice("Gagal start bot: "+err.Error(), true)
			return
		}
		st.setNotice(fmt.Sprintf("Bot aktif di background (PID %d) + auto-start aktif.", pid), false)

	case 1: // Restart Bot
		if readPairedJID(st.paths.DBPath) == "" {
			st.setNotice("Belum ada sesi pairing.", true)
			return
		}
		_, _, _ = stopDaemon(st.paths)
		pid, err := startDaemon(st.paths)
		if err != nil {
			st.setNotice("Gagal restart: "+err.Error(), true)
			return
		}
		st.setNotice(fmt.Sprintf("Bot di-restart (PID %d).", pid), false)

	case 2: // Pairing WhatsApp
		st.runInteractivePairing()

	case 3: // Cek & Terapkan Update
		st.setNotice("Mengecek versi terbaru di GitHub Release...", false)
		st.render()
		rel, err := fetchReleaseMeta()
		if err != nil {
			st.setNotice("Gagal cek update: "+err.Error(), true)
			return
		}
		if buildSHA != "dev" && strings.EqualFold(rel.SHA, buildSHA) {
			st.setNotice(fmt.Sprintf("Sudah versi terbaru (%s).", shortSHA(buildSHA)), false)
			return
		}
		if !st.promptConfirm(fmt.Sprintf("Versi baru %s tersedia (saat ini %s). Update sekarang?", shortSHA(rel.SHA), shortSHA(buildSHA))) {
			st.setNotice("Update dibatalkan.", false)
			return
		}
		st.setNotice("Mengunduh & memverifikasi binary baru...", false)
		st.render()
		msg, updated, err := checkAndApplyUpdate(true)
		if err != nil {
			st.setNotice("Update gagal: "+err.Error(), true)
			return
		}
		if updated && readAlivePID(st.paths.PIDPath) > 0 {
			_, _, _ = stopDaemon(st.paths)
			pid, err := startDaemon(st.paths)
			if err != nil {
				st.setNotice("Binary terupdate, gagal restart: "+err.Error(), true)
				return
			}
			st.setNotice(fmt.Sprintf("Terupdate ke %s & berjalan ulang (PID %d).", shortSHA(rel.SHA), pid), false)
			return
		}
		st.setNotice(msg, false)

	case 4: // Buka Live Log
		st.tab = 1
		st.logFollow = true
		st.logScroll = 0

	case 5: // Logout / Hapus Sesi
		if readPairedJID(st.paths.DBPath) == "" {
			st.setNotice("Tidak ada sesi WhatsApp yang tersimpan.", true)
			return
		}
		if !st.promptConfirm("Hapus sesi WhatsApp & hentikan bot?") {
			st.setNotice("Logout dibatalkan.", false)
			return
		}
		removeAutoStart(st.paths)
		_, _, _ = stopDaemon(st.paths)
		removeSessionDB(st.paths.DBPath)
		st.setNotice("Sesi WhatsApp dihapus.", false)
	}
}

func (st *tuiState) runInteractivePairing() {
	if pid := readAlivePID(st.paths.PIDPath); pid > 0 {
		if !st.promptConfirm(fmt.Sprintf("Bot sedang berjalan (PID %d). Hentikan untuk pairing?", pid)) {
			return
		}
		_, _, _ = stopDaemon(st.paths)
	}

	resetSession := false
	if jid := readPairedJID(st.paths.DBPath); jid != "" {
		if !st.promptConfirm(fmt.Sprintf("Sudah terhubung ke %s. Hapus & pairing nomor baru?", jid)) {
			return
		}
		resetSession = true
	}

	phoneRaw, ok := st.promptInput("Pairing WhatsApp", "Masukkan nomor WA (contoh 6281234567890):", "")
	if !ok {
		st.setNotice("Pairing dibatalkan.", false)
		return
	}
	phone := normalizePhoneNumber(phoneRaw)
	if phone == "" {
		phone = normalizeDigits(phoneRaw)
	}
	if phone == "" {
		st.setNotice("Nomor WhatsApp tidak valid.", true)
		return
	}

	// Keluar sementara ke terminal normal agar log pairing + pairing code tampil jelas.
	fmt.Print("\x1b[?25h\x1b[?1049l")
	restoreTTY(st.savedTTY)

	exe, err := resolveExecutablePath()
	if err == nil {
		args := []string{"pair", "--data-dir", st.paths.DataDir, "--phone", phone, "-bg"}
		if resetSession {
			args = append(args, "--reset")
		}
		cmd := exec.Command(exe, args...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		err = cmd.Run()
	}

	fmt.Print("\nTekan Enter untuk kembali ke TUI...")
	var dummy [1]byte
	_, _ = os.Stdin.Read(dummy[:])

	if s, ttyErr := enterRawTTY(); ttyErr == nil {
		st.savedTTY = s
	}
	fmt.Print("\x1b[?1049h\x1b[?25l\x1b[2J")

	if err != nil {
		st.setNotice("Pairing gagal: "+err.Error(), true)
	} else {
		st.setNotice("Pairing selesai & bot aktif di background!", false)
	}
}

func (st *tuiState) handleLogKey(key string) bool {
	switch key {
	case "up", "k":
		st.logFollow = false
		st.logScroll += 3
		return true
	case "down", "j":
		if st.logScroll > 3 {
			st.logScroll -= 3
		} else {
			st.logScroll = 0
			st.logFollow = true
		}
		return true
	case "pgup":
		st.logFollow = false
		st.logScroll += 15
		return true
	case "pgdn":
		if st.logScroll > 15 {
			st.logScroll -= 15
		} else {
			st.logScroll = 0
			st.logFollow = true
		}
		return true
	case "home":
		st.logFollow = false
		st.logScroll = len(st.logLines)
		return true
	case "end", "f", "F":
		st.logFollow = true
		st.logScroll = 0
		return true
	case "c", "C":
		if st.promptConfirm("Kosongkan isi file log?") {
			_ = os.Truncate(st.paths.LogPath, 0)
			st.logLines = nil
			st.logScroll = 0
			st.logFollow = true
			st.setNotice("File log dibersihkan.", false)
		}
		return true
	}
	return false
}

func (st *tuiState) accessRows() []string {
	rows := []string{"private", "gc_mode", "autoupdate"}
	for _, o := range owners.List() {
		rows = append(rows, "owner:"+o)
	}
	snap := botCfg.Snapshot()
	for _, g := range snap.AllowGroups {
		rows = append(rows, "allow:"+g)
	}
	for _, g := range snap.BlockGroups {
		rows = append(rows, "block:"+g)
	}
	return rows
}

func (st *tuiState) handleAccessKey(key string) bool {
	rows := st.accessRows()
	if len(rows) == 0 {
		return false
	}
	if st.accessIdx >= len(rows) {
		st.accessIdx = len(rows) - 1
	}

	switch key {
	case "up", "k":
		st.accessIdx = (st.accessIdx + len(rows) - 1) % len(rows)
		return true
	case "down", "j":
		st.accessIdx = (st.accessIdx + 1) % len(rows)
		return true
	case "enter", " ":
		sel := rows[st.accessIdx]
		switch sel {
		case "private":
			next := !botCfg.PrivateMode()
			botCfg.SetPrivateMode(next)
			st.setNotice(fmt.Sprintf("Private mode diubah ke %v.", next), false)
		case "gc_mode":
			modes := []string{"all", "whitelist", "blacklist"}
			cur := botCfg.Snapshot().GroupMode
			next := "all"
			for i, m := range modes {
				if m == cur {
					next = modes[(i+1)%len(modes)]
					break
				}
			}
			botCfg.SetGroupMode(next)
			st.setNotice("Group mode diubah ke "+next+".", false)
		case "autoupdate":
			next := !botCfg.Snapshot().AutoUpdate
			botCfg.SetAutoUpdate(next)
			st.setNotice(fmt.Sprintf("Auto-update diubah ke %v.", next), false)
		}
		return true
	case "a", "A":
		raw, ok := st.promptInput("Tambah Owner", "Masukkan nomor WhatsApp owner baru:", "")
		if !ok {
			return true
		}
		p := normalizePhoneNumber(raw)
		if p == "" {
			st.setNotice("Nomor tidak valid.", true)
			return true
		}
		if owners.Add(p) {
			st.setNotice("Owner ditambahkan: "+p, false)
		} else {
			st.setNotice("Nomor sudah terdaftar sebagai owner.", true)
		}
		return true
	case "g", "G":
		raw, ok := st.promptInput("Tambah Grup", "Masukkan ID grup (contoh 120363...@g.us):", "")
		if !ok {
			return true
		}
		g := normalizeGroupID(raw)
		if g == "" {
			st.setNotice("ID grup tidak valid.", true)
			return true
		}
		if botCfg.Snapshot().GroupMode == "blacklist" {
			botCfg.BlockGroup(g)
			st.setNotice("Grup ditambahkan ke blacklist: "+g, false)
		} else {
			botCfg.AllowGroup(g)
			st.setNotice("Grup ditambahkan ke whitelist: "+g, false)
		}
		return true
	case "d", "D", "backspace":
		sel := rows[st.accessIdx]
		switch {
		case strings.HasPrefix(sel, "owner:"):
			target := strings.TrimPrefix(sel, "owner:")
			botNum := strings.Split(readPairedJID(st.paths.DBPath), ":")[0]
			if botNum != "" && normalizePhoneNumber(botNum) == target {
				st.setNotice("Nomor bot otomatis jadi owner & tidak bisa dihapus.", true)
				return true
			}
			if owners.Del(target) {
				st.setNotice("Owner dihapus: "+target, false)
			}
		case strings.HasPrefix(sel, "allow:"):
			g := strings.TrimPrefix(sel, "allow:")
			botCfg.UnallowGroup(g)
			st.setNotice("Dihapus dari allow: "+g, false)
		case strings.HasPrefix(sel, "block:"):
			g := strings.TrimPrefix(sel, "block:")
			botCfg.UnblockGroup(g)
			st.setNotice("Dihapus dari block: "+g, false)
		}
		return true
	}
	return false
}

func (st *tuiState) handleFFKey(key string) bool {
	sched := botCfg.Snapshot().OnlineSchedules
	switch key {
	case "up", "k":
		if len(sched) > 0 {
			st.ffIdx = (st.ffIdx + len(sched) - 1) % len(sched)
		}
		return true
	case "down", "j":
		if len(sched) > 0 {
			st.ffIdx = (st.ffIdx + 1) % len(sched)
		}
		return true
	case "c", "C", "enter":
		defID := ""
		if len(sched) > 0 && st.ffIdx < len(sched) {
			defID = sched[st.ffIdx].ID
		}
		id, ok := st.promptInput("Cek Online Free Fire", "Masukkan ID Player Free Fire:", defID)
		if !ok || strings.TrimSpace(id) == "" {
			return true
		}
		st.setNotice("Mengecek status FF ID "+id+"...", false)
		st.render()
		res, err := checkFFOnline(strings.TrimSpace(id))
		if err != nil {
			st.setNotice("Gagal cek FF: "+err.Error(), true)
			return true
		}
		nick, _ := res.Profile["nickname"].(string)
		online, _ := res.Online["online"].(bool)
		status := "OFFLINE"
		if online {
			status = "ONLINE"
		}
		st.setNotice(fmt.Sprintf("FF %s (%s): %s", res.PlayerID, nick, status), false)
		return true
	case "a", "A":
		id, ok := st.promptInput("Tambah Jadwal FF Watch", "Masukkan ID Player Free Fire:", "")
		if !ok || strings.TrimSpace(id) == "" {
			return true
		}
		intv, ok := st.promptInput("Interval Cek", "Masukkan interval (contoh 5m, 1h):", "5m")
		if !ok {
			return true
		}
		secs, valid := parseIntervalSecs(intv)
		if !valid || secs < 30 {
			st.setNotice("Interval tidak valid (minimal 30s).", true)
			return true
		}
		id = strings.TrimSpace(id)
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
		st.setNotice(fmt.Sprintf("Jadwal FF %s setiap %s ditambahkan.", id, fmtInterval(secs)), false)
		return true
	case "d", "D", "backspace":
		if len(sched) == 0 || st.ffIdx >= len(sched) {
			return true
		}
		target := sched[st.ffIdx].ID
		botCfg.UpdateSchedules(func(cur []OnlineSchedule) []OnlineSchedule {
			var out []OnlineSchedule
			for _, sc := range cur {
				if sc.ID != target {
					out = append(out, sc)
				}
			}
			return out
		})
		if st.ffIdx > 0 && st.ffIdx >= len(sched)-1 {
			st.ffIdx--
		}
		st.setNotice("Jadwal FF dihapus: "+target, false)
		return true
	}
	return false
}

func (st *tuiState) handleScoreKey(key string) bool {
	if key == "r" || key == "R" {
		if st.promptConfirm("Reset seluruh poin leaderboard game?") {
			gameScores.Reset()
			st.setNotice("Seluruh poin game direset.", false)
		}
		return true
	}
	return false
}

func (st *tuiState) promptConfirm(msg string) bool {
	rows, cols := getTermSize()
	var sb strings.Builder
	sb.WriteString("\x1b[H")
	for i := 0; i < rows-3; i++ {
		sb.WriteString("\x1b[B")
	}
	line := truncateRunes(" [KONFIRMASI] "+msg+" [y/N] ", cols)
	sb.WriteString("\x1b[1;43;30m" + padRightRunes(line, cols) + "\x1b[0m\x1b[K")
	fmt.Print(sb.String())

	buf := make([]byte, 8)
	for {
		n, _ := os.Stdin.Read(buf)
		if n > 0 {
			switch buf[0] {
			case 'y', 'Y':
				return true
			case 'n', 'N', 27, 3, '\r', '\n':
				return false
			}
		}
	}
}

func (st *tuiState) promptInput(title, label, initial string) (string, bool) {
	val := initial
	fmt.Print("\x1b[?25h")
	defer fmt.Print("\x1b[?25l")

	buf := make([]byte, 32)
	for {
		rows, cols := getTermSize()
		var sb strings.Builder
		sb.WriteString("\x1b[H")
		for i := 0; i < rows-3; i++ {
			sb.WriteString("\x1b[B")
		}
		prompt := fmt.Sprintf(" [%s] %s %s", title, label, val)
		sb.WriteString("\x1b[1;44;97m" + padRightRunes(truncateRunes(prompt, cols), cols) + "\x1b[0m\x1b[K\n")
		sb.WriteString("\x1b[2m" + padRightRunes(" Enter: Simpan  •  Esc: Batal", cols) + "\x1b[0m\x1b[K")
		fmt.Print(sb.String())

		n, _ := os.Stdin.Read(buf)
		if n == 0 {
			continue
		}
		if buf[0] == 27 && n == 1 || buf[0] == 3 {
			return "", false
		}
		if buf[0] == '\r' || buf[0] == '\n' {
			return strings.TrimSpace(val), true
		}
		if buf[0] == 127 || buf[0] == 8 {
			if len(val) > 0 {
				_, size := utf8.DecodeLastRuneInString(val)
				val = val[:len(val)-size]
			}
			continue
		}
		for _, r := range string(buf[:n]) {
			if r >= 32 && r != 127 {
				val += string(r)
			}
		}
	}
}

func (st *tuiState) render() {
	rows, cols := getTermSize()
	pid := readAlivePID(st.paths.PIDPath)
	jid := readPairedJID(st.paths.DBPath)
	snap := botCfg.Snapshot()

	var sb strings.Builder
	sb.WriteString("\x1b[H")

	// Header Bar
	statusBadge := "\x1b[31m● MATI\x1b[0m"
	if pid > 0 {
		statusBadge = fmt.Sprintf("\x1b[32m● AKTIF (PID %d)\x1b[0m", pid)
	}
	waBadge := "\x1b[33mBelum Pairing\x1b[0m"
	if jid != "" {
		waBadge = "\x1b[36m" + strings.Split(jid, "@")[0] + "\x1b[0m"
	}
	header := fmt.Sprintf("\x1b[1;44;97m GO-WABOT TUI \x1b[0m \x1b[1m%s\x1b[0m  │  Bot: %s  │  WA: %s  │  Data: %s",
		shortSHA(buildSHA), statusBadge, waBadge, filepath.Base(st.paths.DataDir))
	sb.WriteString(header + "\x1b[K\n")

	// Tabs Bar
	tabs := []string{"1:Dashboard", "2:Live Log", "3:Owner & Akses", "4:Free Fire", "5:Leaderboard"}
	var tabLine strings.Builder
	for i, name := range tabs {
		if i == st.tab {
			tabLine.WriteString("\x1b[1;46;30m " + name + " \x1b[0m ")
		} else {
			tabLine.WriteString("\x1b[2m " + name + " \x1b[0m ")
		}
	}
	sb.WriteString(tabLine.String() + "\x1b[K\n")
	sb.WriteString("\x1b[2m" + strings.Repeat("─", cols) + "\x1b[0m\x1b[K\n")

	// Body height: rows - 3 (header) - 2 (notice + footer)
	bodyHeight := rows - 5
	if bodyHeight < 6 {
		bodyHeight = 6
	}

	var bodyLines []string
	switch st.tab {
	case 0:
		bodyLines = st.renderDashboard(cols, bodyHeight, pid, jid, snap)
	case 1:
		bodyLines = st.renderLogTab(cols, bodyHeight)
	case 2:
		bodyLines = st.renderAccessTab(cols, snap)
	case 3:
		bodyLines = st.renderFFTab(cols, snap)
	case 4:
		bodyLines = st.renderScoresTab(cols)
	}

	for i := 0; i < bodyHeight; i++ {
		if i < len(bodyLines) {
			sb.WriteString(bodyLines[i])
		}
		sb.WriteString("\x1b[K\n")
	}

	// Notice Bar
	if st.notice != "" && time.Since(st.noticeAt) < 12*time.Second {
		color := "\x1b[32m"
		if st.noticeErr {
			color = "\x1b[31m"
		}
		sb.WriteString(color + " ℹ " + truncateRunes(st.notice, cols-4) + "\x1b[0m\x1b[K\n")
	} else {
		sb.WriteString("\x1b[K\n")
	}

	// Footer Bar
	footer := st.footerText()
	sb.WriteString("\x1b[7m" + padRightRunes(truncateRunes(" "+footer, cols), cols) + "\x1b[0m\x1b[K\x1b[J")
	fmt.Print(sb.String())
}

func (st *tuiState) footerText() string {
	switch st.tab {
	case 1:
		mode := "FOLLOW"
		if !st.logFollow {
			mode = fmt.Sprintf("SCROLL -%d", st.logScroll)
		}
		return fmt.Sprintf("↑/↓/PgUp/PgDn Scroll • End/f Follow (%s) • c Clear Log • Tab/1-5 Tab • q Keluar", mode)
	case 2:
		return "↑/↓ Pilih • Enter Toggle • a Tambah Owner • g Tambah Grup • d Hapus • Tab/1-5 Tab • q Keluar"
	case 3:
		return "↑/↓ Pilih • c/Enter Cek FF • a Tambah Watch • d Hapus • Tab/1-5 Tab • q Keluar"
	case 4:
		return "r Reset Skor • Tab/1-5 Ganti Tab • q Keluar"
	default:
		return "↑/↓ Pilih Aksi • Enter Eksekusi • Tab/1-5 Ganti Tab • q Keluar"
	}
}

func (st *tuiState) renderDashboard(cols, bodyHeight, pid int, jid string, snap BotConfig) []string {
	toggleLabel := "▶ Jalankan Bot (Background)"
	if pid > 0 {
		toggleLabel = fmt.Sprintf("■ Hentikan Bot (PID %d)", pid)
	}
	actions := []string{
		toggleLabel,
		"↻ Restart Bot (Background)",
		"🔗 Pairing WhatsApp / Ganti Nomor",
		"⬇ Cek & Terapkan Update (GitHub)",
		"📜 Buka Live Log Fullscreen",
		"⏻ Logout & Hapus Sesi WhatsApp",
	}

	var lines []string
	lines = append(lines, "\x1b[1m AKSI CEPAT\x1b[0m")
	for i, act := range actions {
		prefix := "   "
		if i == st.dashIdx {
			prefix = " \x1b[1;36m❯\x1b[0m "
			act = "\x1b[1;97m" + act + "\x1b[0m"
		}
		lines = append(lines, prefix+act)
	}

	lines = append(lines, "")
	lines = append(lines, fmt.Sprintf(" \x1b[1mRINGKASAN SISTEM\x1b[0m  (Folder: %s)", st.paths.DataDir))
	lines = append(lines, fmt.Sprintf(" • Auto-Start : %s   • Auto-Update : %v", autoStartStatus(), snap.AutoUpdate))
	lines = append(lines, fmt.Sprintf(" • Owner      : %d nomor   • Private Mode : %v   • Grup Mode : %s", len(owners.List()), snap.PrivateMode, snap.GroupMode))
	lines = append(lines, fmt.Sprintf(" • Jadwal FF  : %d aktif   • Skor Tercatat: %d user", len(snap.OnlineSchedules), len(gameScores.Top(1000))))

	rem := bodyHeight - len(lines) - 2
	if rem >= 2 {
		lines = append(lines, "")
		lines = append(lines, "\x1b[1m LOG TERBARU\x1b[0m \x1b[2m(tekan 2 untuk fullscreen)\x1b[0m")
		start := len(st.logLines) - rem
		if start < 0 {
			start = 0
		}
		if len(st.logLines) == 0 {
			lines = append(lines, " \x1b[2m(belum ada log)\x1b[0m")
		} else {
			for _, l := range st.logLines[start:] {
				lines = append(lines, " \x1b[2m"+truncateRunes(l, cols-2)+"\x1b[0m")
			}
		}
	}
	return lines
}

func (st *tuiState) renderLogTab(cols, bodyHeight int) []string {
	if len(st.logLines) == 0 {
		return []string{" \x1b[2mMenunggu log di " + st.paths.LogPath + "...\x1b[0m"}
	}
	maxScroll := len(st.logLines) - bodyHeight
	if maxScroll < 0 {
		maxScroll = 0
	}
	if st.logScroll > maxScroll {
		st.logScroll = maxScroll
	}
	end := len(st.logLines) - st.logScroll
	start := end - bodyHeight
	if start < 0 {
		start = 0
	}
	var out []string
	for _, l := range st.logLines[start:end] {
		out = append(out, " "+truncateRunes(l, cols-2))
	}
	return out
}

func (st *tuiState) renderAccessTab(cols int, snap BotConfig) []string {
	rows := st.accessRows()
	var out []string
	out = append(out, "\x1b[1m PENGATURAN & AKSES\x1b[0m \x1b[2m(Enter toggle, a tambah owner, g tambah grup, d hapus)\x1b[0m")

	for i, r := range rows {
		cur := "   "
		if i == st.accessIdx {
			cur = " \x1b[1;36m❯\x1b[0m "
		}
		label := r
		switch {
		case r == "private":
			label = fmt.Sprintf("Private Mode : %v", snap.PrivateMode)
		case r == "gc_mode":
			label = fmt.Sprintf("Group Mode   : %s", snap.GroupMode)
		case r == "autoupdate":
			label = fmt.Sprintf("Auto-Update  : %v", snap.AutoUpdate)
		case strings.HasPrefix(r, "owner:"):
			label = "Owner        : " + strings.TrimPrefix(r, "owner:")
		case strings.HasPrefix(r, "allow:"):
			label = "Allow Grup   : " + strings.TrimPrefix(r, "allow:")
		case strings.HasPrefix(r, "block:"):
			label = "Block Grup   : " + strings.TrimPrefix(r, "block:")
		}
		out = append(out, cur+truncateRunes(label, cols-4))
	}
	return out
}

func (st *tuiState) renderFFTab(cols int, snap BotConfig) []string {
	var out []string
	out = append(out, "\x1b[1m FREE FIRE ONLINE CHECKER\x1b[0m \x1b[2m(c cek langsung, a tambah jadwal, d hapus)\x1b[0m")
	if len(snap.OnlineSchedules) == 0 {
		out = append(out, " \x1b[2mBelum ada jadwal cek rutin. Tekan 'c' untuk cek ID FF atau 'a' untuk tambah jadwal.\x1b[0m")
		return out
	}
	for i, sc := range snap.OnlineSchedules {
		cur := "   "
		if i == st.ffIdx {
			cur = " \x1b[1;36m❯\x1b[0m "
		}
		out = append(out, cur+truncateRunes(fmt.Sprintf("ID: %-16s  •  Interval: %s", sc.ID, fmtInterval(sc.IntervalSecs)), cols-4))
	}
	return out
}

func (st *tuiState) renderScoresTab(cols int) []string {
	var out []string
	out = append(out, "\x1b[1m LEADERBOARD POIN GAME\x1b[0m \x1b[2m(tekan r untuk reset semua skor)\x1b[0m")
	top := gameScores.Top(20)
	if len(top) == 0 {
		out = append(out, " \x1b[2mBelum ada skor game tercatat.\x1b[0m")
		return out
	}
	for i, item := range top {
		out = append(out, truncateRunes(fmt.Sprintf(" %2d. %-18s  %d poin", i+1, item.User, item.Score), cols-2))
	}
	return out
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return string(r[:1])
	}
	return string(r[:max-1]) + "…"
}

func padRightRunes(s string, width int) string {
	n := utf8.RuneCountInString(s)
	if n >= width {
		return s
	}
	return s + strings.Repeat(" ", width-n)
}
