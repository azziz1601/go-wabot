package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

var buildSHA = "dev"

var updateMu sync.Mutex

const (
	ffBaseURL        = "https://freefirejornal.com"
	ffRefererURL     = "https://freefirejornal.com/descubra-quem-esta-online-no-free-fire-e-com-quem-esta-jogando-via-id/"
	ffUserAgent      = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/154.0.0.0 Mobile Safari/537.36"
	releaseJSON      = "https://github.com/azziz1601/go-wabot/releases/download/latest/release.json"
	releaseBinURL    = "https://github.com/azziz1601/go-wabot/releases/download/latest/go-wabot-linux-amd64"
	updateInterval   = 10 * time.Minute
)

// --- Free Fire Online Checker (/online) ---

type ffOnlineResult struct {
	PlayerID string
	Profile  map[string]any
	Online   map[string]any
}

func ffRequest(method, path string, body any) (int, map[string]any, error) {
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, ffBaseURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", ffUserAgent)
	req.Header.Set("Referer", ffRefererURL)
	req.Header.Set("X-FFJ-FF-Tool", "online")
	req.Header.Set("X-FFJ-Language", "pt-BR")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	return resp.StatusCode, parsed, nil
}

func checkFFOnline(playerID string) (*ffOnlineResult, error) {
	if !isAllDigits(playerID) || len(playerID) < 8 || len(playerID) > 20 {
		return nil, fmt.Errorf("ID tidak valid (8-20 digit)")
	}

	status, boot, err := ffRequest(http.MethodPost, "/api/freefire/online/bootstrap", map[string]string{"id": playerID})
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("bootstrap HTTP %d", status)
	}
	token, _ := boot["token"].(string)
	if token == "" {
		return nil, fmt.Errorf("token tidak ditemukan")
	}
	delay := int64(5)
	if d, ok := boot["delay"].(float64); ok && d >= 5 && d <= 15 {
		delay = int64(d)
	}
	time.Sleep(time.Duration(delay) * time.Second)

	var pollToken string
	var profile map[string]any
	for attempts := 0; attempts < 5; attempts++ {
		st, prep, err := ffRequest(http.MethodPost, "/api/freefire/online/prepare", map[string]string{"id": playerID, "token": token})
		if err != nil {
			return nil, err
		}
		if st == 425 {
			ra := 2
			if v, ok := prep["retryAfter"].(float64); ok && v >= 1 {
				ra = int(v)
			}
			time.Sleep(time.Duration(ra) * time.Second)
			continue
		}
		if st < 200 || st >= 300 {
			return nil, fmt.Errorf("prepare HTTP %d", st)
		}
		state, _ := prep["state"].(string)
		pollToken, _ = prep["pollToken"].(string)
		if p, ok := prep["profile"].(map[string]any); ok {
			profile = p
		}
		if state == "profile_ready" {
			break
		}
		if state == "searching_profile" && pollToken != "" {
			for i := 0; i < 60; i++ {
				time.Sleep(1250 * time.Millisecond)
				pst, poll, err := ffRequest(http.MethodGet, "/api/freefire/online/status/"+playerID+"?token="+pollToken, nil)
				if err != nil || pst < 200 || pst >= 300 {
					continue
				}
				if ps, _ := poll["state"].(string); ps == "profile_ready" {
					if p, ok := poll["profile"].(map[string]any); ok {
						profile = p
					}
					break
				}
			}
			break
		}
		return nil, fmt.Errorf("prepare gagal (%s)", state)
	}
	if pollToken == "" {
		return nil, fmt.Errorf("pollToken kosong")
	}

	time.Sleep(450 * time.Millisecond)
	cst, checked, err := ffRequest(http.MethodPost, "/api/freefire/online/check/"+playerID, map[string]string{"token": pollToken})
	if err != nil {
		return nil, err
	}
	if cst < 200 || cst >= 300 {
		return nil, fmt.Errorf("check HTTP %d", cst)
	}
	if p, ok := checked["profile"].(map[string]any); ok {
		profile = p
	}
	onlineMap, _ := checked["online"].(map[string]any)
	return &ffOnlineResult{
		PlayerID: playerID,
		Profile:  profile,
		Online:   onlineMap,
	}, nil
}

func formatFFResult(res *ffOnlineResult, routine bool, jadwal string) string {
	strVal := func(m map[string]any, k string) string {
		if m == nil {
			return "-"
		}
		if v, ok := m[k]; ok && v != nil {
			s := fmt.Sprintf("%v", v)
			if s != "" {
				return s
			}
		}
		return "-"
	}
	online, _ := res.Online["online"].(bool)
	timeout, _ := res.Online["timeout"].(bool)
	badge, status := "🔴", "OFFLINE"
	if timeout {
		badge, status = "❔", "UNKNOWN"
	} else if online {
		badge, status = "🟢", "ONLINE"
	}
	mode := strVal(res.Online, "modeName")
	mapName := strVal(res.Online, "mapName")
	activity := "-"
	if mode != "-" || mapName != "-" {
		activity = mode + " / " + mapName
	}
	header := "🔍 *FF ONLINE CHECK*"
	if routine {
		header = "🔔 *FF ONLINE CHECK (RUTIN)*"
	}
	out := fmt.Sprintf("%s\n• ID     : `%s`\n• Nick   : %s\n• Status : %s *%s*\n• Region : %s | Level: %s\n• Mode   : %s\n• Cek    : %s",
		header, res.PlayerID, strVal(res.Profile, "nickname"), badge, status,
		strVal(res.Profile, "region"), strVal(res.Profile, "level"), activity, strVal(res.Online, "checkedAt"))
	if jadwal != "" {
		out += "\n• Jadwal : " + jadwal
	}
	if sum := strVal(res.Online, "summary"); sum != "-" {
		out += "\n\n_" + sum + "_"
	}
	return out
}

func parseIntervalSecs(s string) (uint64, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 0, false
	}
	if isAllDigits(s) {
		n, err := strconv.ParseUint(s, 10, 64)
		return n * 60, err == nil && n > 0
	}
	var total uint64
	var num strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			num.WriteRune(r)
			continue
		}
		if num.Len() == 0 {
			return 0, false
		}
		n, _ := strconv.ParseUint(num.String(), 10, 64)
		num.Reset()
		switch r {
		case 's':
			total += n
		case 'm':
			total += n * 60
		case 'h':
			total += n * 3600
		case 'd':
			total += n * 86400
		default:
			return 0, false
		}
	}
	if num.Len() > 0 {
		n, _ := strconv.ParseUint(num.String(), 10, 64)
		total += n * 60
	}
	return total, total > 0
}

func fmtInterval(secs uint64) string {
	switch {
	case secs%86400 == 0:
		return fmt.Sprintf("%dd", secs/86400)
	case secs%3600 == 0:
		return fmt.Sprintf("%dh", secs/3600)
	case secs%60 == 0:
		return fmt.Sprintf("%dm", secs/60)
	default:
		return fmt.Sprintf("%ds", secs)
	}
}

func handleOnlineCommand(evt *events.Message, args []string) {
	if !isSenderOwner(evt) {
		replyQuote(evt, "Perintah ini khusus untuk *Owner* bot.")
		return
	}
	if len(args) == 0 {
		replyQuote(evt, "Gunakan:\n• `/online <id_ff>`\n• `/online watch <id_ff> <interval>` (misal `5m`, `1h`)\n• `/online watch list`\n• `/online watch stop [id_ff]`")
		return
	}

	if strings.EqualFold(args[0], "watch") {
		sub := ""
		if len(args) > 1 {
			sub = strings.ToLower(args[1])
		}
		switch sub {
		case "list":
			snap := botCfg.Snapshot()
			if len(snap.OnlineSchedules) == 0 {
				replyQuote(evt, "Tidak ada jadwal cek FF aktif.")
				return
			}
			var sb strings.Builder
			sb.WriteString("🔔 *JADWAL FF ONLINE*\n────────────────\n")
			for _, sc := range snap.OnlineSchedules {
				sb.WriteString(fmt.Sprintf("• `%s` setiap *%s*\n", sc.ID, fmtInterval(sc.IntervalSecs)))
			}
			replyQuote(evt, sb.String())
		case "stop":
			targetID := ""
			if len(args) > 2 {
				targetID = strings.TrimSpace(args[2])
			}
			botCfg.UpdateSchedules(func(cur []OnlineSchedule) []OnlineSchedule {
				if targetID == "" {
					return nil
				}
				var out []OnlineSchedule
				for _, sc := range cur {
					if sc.ID != targetID {
						out = append(out, sc)
					}
				}
				return out
			})
			if targetID == "" {
				replyQuote(evt, "Semua jadwal FF online dihentikan.")
			} else {
				replyQuote(evt, fmt.Sprintf("Jadwal FF untuk `%s` dihentikan.", targetID))
			}
		default:
			if len(args) < 3 {
				replyQuote(evt, "Gunakan: `/online watch <id_ff> <interval>` (misal `/online watch 123456789 5m`)")
				return
			}
			id := strings.TrimSpace(args[1])
			secs, ok := parseIntervalSecs(args[2])
			if !ok || secs < 30 {
				replyQuote(evt, "Interval tidak valid (minimal `30s`).")
				return
			}
			botCfg.UpdateSchedules(func(cur []OnlineSchedule) []OnlineSchedule {
				next := time.Now().Unix() + int64(secs)
				for i := range cur {
					if cur[i].ID == id {
						cur[i].IntervalSecs = secs
						cur[i].NextRun = next
						return cur
					}
				}
				return append(cur, OnlineSchedule{ID: id, IntervalSecs: secs, NextRun: next})
			})
			replyQuote(evt, fmt.Sprintf("🔔 Jadwal cek FF untuk `%s` setiap *%s* aktif (notifikasi dikirim ke DM owner).", id, fmtInterval(secs)))
		}
		return
	}

	reactMsg(evt, "⏳")
	res, err := checkFFOnline(strings.TrimSpace(args[0]))
	if err != nil {
		replyQuote(evt, "❌ Gagal cek FF: "+err.Error())
		return
	}
	replyQuote(evt, formatFFResult(res, false, ""))
	reactMsg(evt, "✅")
}

func startOnlineScheduler() {
	go func() {
		for {
			time.Sleep(5 * time.Second)
			if client == nil || !client.IsConnected() {
				continue
			}
			now := time.Now().Unix()
			snap := botCfg.Snapshot()
			var due *OnlineSchedule
			for i := range snap.OnlineSchedules {
				sc := snap.OnlineSchedules[i]
				if sc.NextRun <= now {
					due = &sc
					break
				}
			}
			if due == nil {
				continue
			}
			botCfg.UpdateSchedules(func(cur []OnlineSchedule) []OnlineSchedule {
				for i := range cur {
					if cur[i].ID == due.ID {
						cur[i].NextRun = now + int64(cur[i].IntervalSecs)
					}
				}
				return cur
			})
			res, err := checkFFOnline(due.ID)
			var msg string
			if err != nil {
				msg = fmt.Sprintf("🔔 *FF ONLINE CHECK (RUTIN)*\n• ID: `%s`\n• Status: ⚠️ GAGAL\n• Error: %s", due.ID, err.Error())
			} else {
				msg = formatFFResult(res, true, fmtInterval(due.IntervalSecs))
			}
			for _, num := range owners.List() {
				jid := types.NewJID(num, types.DefaultUserServer)
				reply(jid, msg)
			}
		}
	}()
}

// --- AutoUpdate & Update (/autoupdate & /update) ---

func shortSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 7 {
		return sha[:7]
	}
	if sha == "" {
		return "dev"
	}
	return sha
}

func handleAutoUpdateCommand(evt *events.Message, args []string) string {
	if !isSenderOwner(evt) {
		return "Perintah ini khusus untuk *Owner* bot."
	}
	if len(args) == 0 {
		state := "OFF"
		if botCfg.Snapshot().AutoUpdate {
			state = "ON"
		}
		return fmt.Sprintf("Auto-update saat ini: *%s*\nBuild: `%s`\nGunakan `/autoupdate on|off`", state, shortSHA(buildSHA))
	}
	switch strings.ToLower(args[0]) {
	case "on", "1", "true":
		botCfg.SetAutoUpdate(true)
		return fmt.Sprintf("Auto-update *AKTIF* (cek otomatis tiap %d menit).", int(updateInterval.Minutes()))
	case "off", "0", "false":
		botCfg.SetAutoUpdate(false)
		return "Auto-update *NONAKTIF*."
	default:
		return "Gunakan `/autoupdate on` atau `/autoupdate off`"
	}
}

func handleUpdateCommand(evt *events.Message, args []string) string {
	if !isSenderOwner(evt) {
		return "Perintah ini khusus untuk *Owner* bot."
	}
	if len(args) == 0 {
		snap := botCfg.Snapshot()
		return fmt.Sprintf("*UPDATE BOT*\n• Build: `%s`\n• AutoUpdate: `%v`\n\nGunakan `/update now` untuk cek dan terapkan update sekarang.", shortSHA(buildSHA), snap.AutoUpdate)
	}
	if strings.EqualFold(args[0], "now") {
		reactMsg(evt, "⏳")
		msg, updated, err := checkAndApplyUpdate(true)
		if err != nil {
			return "❌ Cek update gagal: " + err.Error()
		}
		if updated {
			replyQuote(evt, msg)
			go triggerRestartAfterReply()
			return ""
		}
		reactMsg(evt, "✅")
		return msg
	}
	return "Gunakan `/update now`"
}

func startAutoUpdateScheduler() {
	go func() {
		for {
			time.Sleep(updateInterval)
			if client == nil || !client.IsConnected() {
				continue
			}
			if !botCfg.Snapshot().AutoUpdate || buildSHA == "dev" {
				continue
			}
			msg, updated, err := checkAndApplyUpdate(false)
			if err != nil {
				log.Printf("auto-update cek gagal: %v", err)
				continue
			}
			if updated {
				for _, num := range owners.List() {
					reply(types.NewJID(num, types.DefaultUserServer), msg)
				}
				triggerRestartAfterReply()
			}
		}
	}()
}

func triggerRestartAfterReply() {
	time.Sleep(1 * time.Second)
	exe, err := os.Executable()
	if err != nil {
		os.Exit(0)
	}
	log.Println("memuat ulang bot dengan binary baru...")
	restartSelf(exe)
}

type releaseMeta struct {
	SHA    string `json:"sha"`
	SHA256 string `json:"sha256"`
	URL    string `json:"url"`
}

func fetchReleaseMeta() (*releaseMeta, error) {
	body, _, err := downloadURLBytes(releaseJSON, 1024*1024, "")
	if err != nil {
		return nil, err
	}
	var rel releaseMeta
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, err
	}
	if rel.SHA == "" {
		return nil, fmt.Errorf("release.json tidak memiliki field sha")
	}
	return &rel, nil
}

func resolveExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil && real != "" {
		return real, nil
	}
	return exe, nil
}

func checkAndApplyUpdate(manual bool) (string, bool, error) {
	if !updateMu.TryLock() {
		return "Proses update sedang berjalan.", false, nil
	}
	defer updateMu.Unlock()

	rel, err := fetchReleaseMeta()
	if err != nil {
		return "", false, err
	}
	if buildSHA != "dev" && strings.EqualFold(rel.SHA, buildSHA) {
		return fmt.Sprintf("Sudah menggunakan versi terbaru (`%s`).", shortSHA(buildSHA)), false, nil
	}
	if !manual && buildSHA == "dev" {
		return "Mode dev (`buildSHA=dev`), auto-update dilewati.", false, nil
	}

	binURL := strings.TrimSpace(rel.URL)
	if binURL == "" {
		binURL = releaseBinURL
	}
	binBytes, _, err := downloadURLBytes(binURL, 100*1024*1024, "")
	if err != nil {
		return "", false, err
	}
	if rel.SHA256 != "" {
		sum := sha256.Sum256(binBytes)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), rel.SHA256) {
			return "", false, fmt.Errorf("verifikasi SHA256 gagal")
		}
	}
	exe, err := resolveExecutablePath()
	if err != nil {
		return "", false, err
	}
	tmpPath := exe + ".new"
	if err := os.WriteFile(tmpPath, binBytes, 0o755); err != nil {
		return "", false, err
	}
	if err := os.Rename(tmpPath, exe); err != nil {
		_ = os.Remove(tmpPath)
		return "", false, err
	}
	return fmt.Sprintf("✅ Bot diperbarui ke versi `%s` (dari `%s`). Memuat ulang...", shortSHA(rel.SHA), shortSHA(buildSHA)), true, nil
}
