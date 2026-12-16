package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types/events"
)

func formatUptime(d time.Duration) string {
	secs := int64(d.Seconds())
	days := secs / 86400
	hours := (secs % 86400) / 3600
	mins := (secs % 3600) / 60
	rem := secs % 60
	var parts []string
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%dh", days))
	}
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%dj", hours))
	}
	if mins > 0 {
		parts = append(parts, fmt.Sprintf("%dm", mins))
	}
	parts = append(parts, fmt.Sprintf("%dd", rem))
	return strings.Join(parts, " ")
}

func botMemoryStat() string {
	var rssKB, anonKB int64
	if data, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					rssKB, _ = strconv.ParseInt(fields[1], 10, 64)
				}
			} else if strings.HasPrefix(line, "RssAnon:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					anonKB, _ = strconv.ParseInt(fields[1], 10, 64)
				}
			}
		}
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	if rssKB > 0 {
		if anonKB > 0 {
			return fmt.Sprintf("RSS: %.1f MB | Heap: %s", float64(rssKB)/1024.0, humanBytes(mem.HeapAlloc))
		}
		return fmt.Sprintf("RSS: %.1f MB | Heap: %s", float64(rssKB)/1024.0, humanBytes(mem.HeapAlloc))
	}
	return fmt.Sprintf("Heap: %s", humanBytes(mem.HeapAlloc))
}

func pingDetail(ctx context.Context, start time.Time) string {
	gCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	groups, _ := client.GetJoinedGroups(gCtx)
	return fmt.Sprintf(
		"pong!\n• Latensi  : %s\n• Uptime   : %s\n• Build    : %s\n• Grup     : %d\n• Owner    : %d\n• Goroutine: %d\n• Memori   : %s\n• Go       : %s",
		time.Since(start).Round(time.Millisecond),
		formatUptime(time.Since(startTime)),
		shortSHA(buildSHA),
		len(groups),
		len(owners.List()),
		runtime.NumGoroutine(),
		botMemoryStat(),
		runtime.Version(),
	)
}

func handleHelpCommand(evt *events.Message) string {
	phone := resolveSenderPhone(evt.Info.Sender).User
	isOwner := isSenderOwner(evt)
	role := "User"
	totalFeatures := 35
	ownerBlock := ""
	if isOwner {
		role = "Owner"
		totalFeatures = 46
		ownerBlock = `
*OWNER*
────────────────
• ` + "`/online <id>`" + ` — Cek status FF
• ` + "`/online watch <id> <interval>`" + ` — Jadwal cek FF
• ` + "`/online watch list`" + ` / ` + "`stop`" + ` — Kelola jadwal
• ` + "`/swgc [id_grup] <teks>`" + ` — Upload SW Grup
• ` + "`/gc mode all|whitelist|blacklist`" + ` — Mode akses grup
• ` + "`/gc allow|block [id]`" + ` — Atur daftar grup
• ` + "`/gc list [allow|block]`" + ` — Daftar grup bot
• ` + "`/private on|off`" + ` — Atur akses private
• ` + "`/owner add|del|list`" + ` — Kelola owner
• ` + "`/autoupdate on|off`" + ` — Toggle auto-update
• ` + "`/update now`" + ` — Update bot sekarang
• ` + "`/gi /invite /add /remove /promote /demote /leave`" + ` — Admin grup
`
	}

	return fmt.Sprintf(`*Z-BOT MENU (Go)*
────────────────
User   : @%s
Role   : %s
Uptime : %s
Fitur  : %d

*DOWNLOADER*
────────────────
• `+"`/yt <link>`"+` — Video YouTube
• `+"`/ytmp3 <link>`"+` — Audio YouTube
• `+"`/tt <link>`"+` — Foto/video TikTok
• `+"`/ig <link>`"+` — Foto/video Instagram
• `+"`/fb <link>`"+` — Video Facebook

*CREATIVE*
────────────────
• `+"`/s [atas | bawah]`"+` — Buat stiker
• `+"`/brat <teks>`"+` — Stiker teks Brat
• `+"`/hd [2x|4x]`"+` — Upscale gambar HD
• `+"`/rvo`"+` — Buka media 1x lihat

*GAMES*
────────────────
• `+"`/family100`"+` — Kuis multi-jawaban
• `+"`/caklontong`"+` — Teka-teki Cak Lontong
• `+"`/asahotak`"+` — Kuis asah otak
• `+"`/susunkata`"+` — Susun huruf acak
• `+"`/siapakahaku`"+` — Tebak tokoh/benda
• `+"`/tebakkata`"+` — Tebak kata petunjuk
• `+"`/tebaktebakan`"+` — Tebak-tebakan santai
• `+"`/lengkapikalimat`"+` — Lengkapi peribahasa
• `+"`/tebakkimia`"+` — Tebak unsur kimia
• `+"`/tebakgambar`"+` — Kuis tebak gambar
• `+"`/tebakbendera`"+` — Tebak bendera negara
• `+"`/bomb`"+` — Buka kotak hindari bom
• `+"`/minesweeper`"+` — Minesweeper 5x5
• `+"`/hangman`"+` — Tebak kata per huruf
• `+"`/angka`"+` — Tebak angka 1-100
• `+"`/suit [@user]`"+` — Suit bot atau PvP
• `+"`/slot`"+` — Putar slot poin
• `+"`/blackjack`"+` — Kartu 21 lawan dealer
• `+"`/ww`"+` — Werewolf multi-pemain
• `+"`/hint`"+` — Petunjuk kuis aktif
• `+"`/nyerah`"+` — Akhiri game aktif
• `+"`/top`"+` — Leaderboard poin
• `+"`/poin`"+` — Cek poin kamu

*SYSTEM*
────────────────
• `+"`/ping`"+` — Cek status & RAM
• `+"`/uptime`"+` — Info waktu aktif
• `+"`/help`"+` — Tampilkan menu
%s
_Tips: Ketik jawaban game langsung di chat tanpa garis miring._`,
		phone, role, formatUptime(time.Since(startTime)), totalFeatures, ownerBlock)
}
