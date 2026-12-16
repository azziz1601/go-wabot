# go-wabot

Bot WhatsApp sederhana ber-Golang memakai [whatsmeow](https://github.com/tulir/whatsmeow).

## Fitur
- Pair lewat pairing code (WhatsApp > Linked Devices > Link with phone number)
- Sesi persisten di SQLite (`whatsmeow.db`)
- Balas otomatis `ping` -> `pong`

## Menjalankan secara lokal
```bash
go run . -phone 6281234567890
```
Atau jalankan `go run .` (atau set `WA_PHONE=6281234567890`) lalu masukkan nomor WhatsApp saat diminta. Ketik pairing code yang muncul ke aplikasi WhatsApp, lalu kirim `ping` ke nomor bot.

## Build via GitHub Actions
Workflow `.github/workflows/build.yml` melakukan build & vet dengan cache modul + cache build serta optimasi ukuran binary (`-trimpath -ldflags="-s -w"` dan kompresi UPX).