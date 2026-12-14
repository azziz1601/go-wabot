# go-wabot

Bot WhatsApp sederhana ber-Golang memakai [whatsmeow](https://github.com/tulir/whatsmeow).

## Fitur
- Pair lewat QR (WhatsApp > Linked Devices)
- Sesi persisten di SQLite (`whatsmeow.db`)
- Balas otomatis `ping` -> `pong`

## Menjalankan secara lokal
```bash
go run .
```
Scan QR yang muncul, lalu kirim `ping` ke nomor bot.

## Build via GitHub Actions
Workflow `.github/workflows/build.yml` melakukan build & vet dengan cache modul + cache build agar build berulang lebih cepat.