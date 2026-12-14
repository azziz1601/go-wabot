package main

import (
	"context"
	"fmt"
	"log"
	"strings"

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

func main() {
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
	parts := strings.Fields(text)
	cmd := strings.ToLower(strings.TrimPrefix(parts[0], "/"))
	args := parts[1:]
	chat := evt.Info.Chat
	isOwner := owners.IsOwner(evt.Info.Sender)

	switch cmd {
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

func reply(to types.JID, text string) {
	_, err := client.SendMessage(context.Background(), to, &waE2E.Message{
		Conversation: &text,
	})
	if err != nil {
		log.Printf("gagal membalas: %v", err)
	}
}