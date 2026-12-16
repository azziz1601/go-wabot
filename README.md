# go-wabot

Bot WhatsApp berbasis Golang ([whatsmeow](https://github.com/tulir/whatsmeow)) dengan fitur lengkap mengikuti `Ajizzz13/wa-bot`.

## Fitur
- **Koneksi & Sesi**: Pairing code (`-phone` / `WA_PHONE` / terminal prompt) + sesi SQLite (`whatsmeow.db`).
- **Downloader**: `/yt`, `/ytmp3`, `/tt`, `/ig`, `/fb`.
- **Creative**: `/s [atas | bawah]` (stiker gambar pure-Go & video opsional `ffmpeg`), `/brat <teks>`, `/hd [2x|4x]`, `/rvo`, `/swgc`.
- **Games (23 game + leaderboard)**: `/family100`, `/caklontong`, `/asahotak`, `/susunkata`, `/siapakahaku`, `/tebakkata`, `/tebaktebakan`, `/lengkapikalimat`, `/tebakkimia`, `/tebakgambar`, `/tebakbendera`, `/bomb`, `/minesweeper`, `/hangman`, `/angka`, `/suit`, `/slot`, `/blackjack`, `/ww`, `/hint`, `/nyerah`, `/top`, `/poin`.
- **System**: `/ping`, `/uptime`, `/help` (`/menu`).
- **Owner & Grup**: `/owner`, `/private`, `/gc`, `/online` (FF online checker & watcher), `/autoupdate`, `/update`, `/gi`, `/invite`, `/add`, `/remove`, `/promote`, `/demote`, `/leave`.

## Menjalankan secara lokal / VPS
```bash
go run . -phone 6281234567890
```
Masukkan pairing code yang muncul di WhatsApp (**Linked Devices > Link with phone number**), lalu kirim `/help` ke bot.

## Build via GitHub Actions
Workflow `.github/workflows/build.yml` melakukan vet, static build (`CGO_ENABLED=0`, `-trimpath -ldflags="-s -w"`), kompresi UPX, serta cache terpisah untuk `GOMODCACHE` dan `GOCACHE`.