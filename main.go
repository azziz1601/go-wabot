package main

import (
	"context"
	"fmt"
	"log"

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

func main() {
	ctx := context.Background()
	logger := waLog.Stdout("WA", "INFO", true)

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
		// Belum pair: tampilkan QR untuk discan.
		qrChan, _ := client.GetQRChannel(ctx)
		if err := client.Connect(); err != nil {
			log.Fatalf("gagal koneksi: %v", err)
		}
		for evt := range qrChan {
			if evt.Event == "code" {
				fmt.Println("Scan QR berikut dengan WhatsApp (Linked Devices):")
				fmt.Println(evt.Code)
			} else {
				log.Println("QR event:", evt.Event)
			}
		}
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
	case *events.Message:
		from := v.Info.Sender.String()
		text := extractText(v.Message)
		log.Printf("pesan dari %s: %s", from, text)

		if text == "ping" {
			reply(v.Info.Chat, "pong")
		}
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

func reply(to types.JID, text string) {
	_, err := client.SendMessage(context.Background(), to, &waE2E.Message{
		Conversation: &text,
	})
	if err != nil {
		log.Printf("gagal membalas: %v", err)
	}
}