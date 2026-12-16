# go-wabot

Bot WhatsApp berbasis Golang ([whatsmeow](https://github.com/tulir/whatsmeow)) dengan fitur lengkap mengikuti `Ajizzz13/wa-bot`.

## Fitur
- **Koneksi & Background Daemon**: Pairing code (`go-wabot pair -bg`), manajemen background bawaan (`run` / `stop` / `restart` / `log`), dan seluruh data sesi tersimpan rapi di `~/.go-wabot/`.
- **Downloader**: `/yt`, `/ytmp3`, `/tt`, `/ig`, `/fb`.
- **Creative**: `/s [atas | bawah]` (stiker gambar pure-Go & video opsional `ffmpeg`), `/brat <teks>`, `/hd [2x|4x]`, `/rvo`, `/swgc`.
- **Games (23 game + leaderboard)**: `/family100`, `/caklontong`, `/asahotak`, `/susunkata`, `/siapakahaku`, `/tebakkata`, `/tebaktebakan`, `/lengkapikalimat`, `/tebakkimia`, `/tebakgambar`, `/tebakbendera`, `/bomb`, `/minesweeper`, `/hangman`, `/angka`, `/suit`, `/slot`, `/blackjack`, `/ww`, `/hint`, `/nyerah`, `/top`, `/poin`.
- **System**: `/ping`, `/uptime`, `/help` (`/menu`).
- **Owner & Grup**: `/owner`, `/private`, `/gc`, `/online` (FF online checker & watcher), `/autoupdate`, `/update`, `/gi`, `/invite`, `/add`, `/remove`, `/promote`, `/demote`, `/leave`.

## Penggunaan TUI & CLI (`/usr/local/bin/go-wabot`)
```bash
go-wabot                        # Buka dashboard TUI interaktif (kontrol, log, akses, FF, skor)
go-wabot pair 6281234567890 -bg # Pairing lalu otomatis jalan di background
go-wabot log                    # Pantau output log secara realtime (Ctrl+C keluar)
go-wabot stop                   # Hentikan bot di background
go-wabot run                    # Jalankan kembali bot di background
go-wabot status                 # Cek status proses, sesi WA, owner, & pengaturan
go-wabot owner add|del|list     # Kelola owner dari terminal
go-wabot private on|off         # Atur mode private
go-wabot gc mode|allow|block    # Atur akses grup
go-wabot ff check <id_ff>       # Cek status online Free Fire
go-wabot update --check         # Cek / terapkan update dari GitHub Release
```

Seluruh file runtime (`whatsmeow.db`, `owners.json`, `bot_config.json`, `game_scores.json`, `go-wabot.pid`, `go-wabot.log`) disimpan di `~/.go-wabot/` (bisa diubah lewat `--data-dir` atau `WA_DATA_DIR`).

## Build via GitHub Actions
Workflow `.github/workflows/build.yml` melakukan `go vet`, static build (`CGO_ENABLED=0`, `-trimpath -ldflags="-s -w"`), kompresi UPX, rilis otomatis `latest` + `release.json`, serta cache terpisah untuk `GOMODCACHE` dan `GOCACHE`.