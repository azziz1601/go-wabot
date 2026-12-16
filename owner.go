package main

import (
	"encoding/json"
	"os"
	"strings"
	"sync"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// OwnerManager menyimpan daftar nomor owner yang boleh menjalankan
// perintah administrasi. Disimpan ke file JSON agar persisten.
type OwnerManager struct {
	path   string
	mu     sync.Mutex
	owners map[string]bool
}

func NewOwnerManager(path string) *OwnerManager {
	om := &OwnerManager{path: path, owners: map[string]bool{}}
	if data, err := os.ReadFile(path); err == nil {
		raw := map[string]bool{}
		if json.Unmarshal(data, &raw) == nil {
			for k, v := range raw {
				if !v {
					continue
				}
				if p := normalizePhoneNumber(k); p != "" {
					om.owners[p] = true
				} else if d := normalizeDigits(k); d != "" {
					om.owners[d] = true
				}
			}
		}
	}
	if rawEnv := strings.TrimSpace(os.Getenv("WA_OWNER")); rawEnv != "" {
		if envOwner := normalizePhoneNumber(rawEnv); envOwner != "" {
			om.owners[envOwner] = true
			om.save()
		} else if envDigits := normalizeDigits(rawEnv); envDigits != "" {
			om.owners[envDigits] = true
			om.save()
		}
	}
	return om
}

func (o *OwnerManager) IsOwner(jid types.JID) bool {
	if jid.User == "" {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.owners[jid.User] {
		return true
	}
	if d := normalizeDigits(jid.User); d != "" && o.owners[d] {
		return true
	}
	if p := normalizePhoneNumber(jid.User); p != "" && o.owners[p] {
		return true
	}
	return false
}

func (o *OwnerManager) HasAny() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.owners) > 0
}

func (o *OwnerManager) Add(user string) bool {
	user = normalizePhoneNumber(user)
	if user == "" {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.owners[user] {
		return false
	}
	o.owners[user] = true
	o.save()
	return true
}

func (o *OwnerManager) Del(user string) bool {
	user = normalizePhoneNumber(user)
	if user == "" {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.owners[user] {
		return false
	}
	delete(o.owners, user)
	o.save()
	return true
}

func (o *OwnerManager) List() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]string, 0, len(o.owners))
	for k := range o.owners {
		out = append(out, k)
	}
	return out
}

func (o *OwnerManager) save() {
	data, _ := json.MarshalIndent(o.owners, "", "  ")
	_ = os.WriteFile(o.path, data, 0o600)
}

func botOwnerPhone() string {
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return ""
	}
	if p := normalizePhoneNumber(client.Store.ID.User); p != "" {
		return p
	}
	return normalizeDigits(client.Store.ID.User)
}

func ensureBotOwner() {
	if owners == nil {
		return
	}
	if p := botOwnerPhone(); p != "" {
		owners.Add(p)
	}
}

func isSenderOwner(evt *events.Message) bool {
	if evt == nil {
		return false
	}
	if evt.Info.IsFromMe {
		return true
	}
	resolved := resolveSenderPhone(evt.Info.Sender)
	if botPhone := botOwnerPhone(); botPhone != "" {
		if normalizePhoneNumber(resolved.User) == botPhone || normalizePhoneNumber(evt.Info.Sender.User) == botPhone {
			return true
		}
		if client != nil && client.Store != nil && client.Store.LID.User != "" && evt.Info.Sender.User == client.Store.LID.User {
			return true
		}
	}
	return owners.IsOwner(resolved) || owners.IsOwner(evt.Info.Sender)
}

func handleOwnerCommand(evt *events.Message, args []string) string {
	if !isSenderOwner(evt) {
		return "Perintah ini khusus untuk *Owner* bot."
	}
	if len(args) == 0 {
		return "Gunakan:\n• `/owner add <nomor>`\n• `/owner del <nomor>`\n• `/owner list`"
	}
	switch strings.ToLower(args[0]) {
	case "add", "tambah":
		target := extractTargetPhone(evt, strings.Join(args[1:], " "))
		if target == "" {
			return "Masukkan nomor yang valid atau reply pesan user.\nContoh: `/owner add 081234567890`"
		}
		if owners.Add(target) {
			return "Berhasil menambahkan @" + target + " sebagai Owner."
		}
		return "Nomor @" + target + " sudah terdaftar sebagai Owner."
	case "del", "delete", "remove", "rm", "hapus":
		target := extractTargetPhone(evt, strings.Join(args[1:], " "))
		if target == "" {
			return "Masukkan nomor yang valid.\nContoh: `/owner del 081234567890`"
		}
		if botPhone := botOwnerPhone(); botPhone != "" && normalizePhoneNumber(target) == botPhone {
			return "Nomor bot otomatis menjadi Owner dan tidak bisa dihapus."
		}
		if owners.Del(target) {
			return "Berhasil menghapus @" + target + " dari daftar Owner."
		}
		return "Nomor @" + target + " tidak ada di daftar Owner."
	case "list", "daftar":
		list := owners.List()
		if len(list) == 0 {
			return "Belum ada owner terdaftar."
		}
		return "*Daftar Owner:*\n• " + strings.Join(list, "\n• ")
	default:
		return "Sub-perintah tidak dikenal. Gunakan `/owner add|del|list`"
	}
}

func extractTargetPhone(evt *events.Message, arg string) string {
	if p := normalizePhoneNumber(arg); p != "" {
		return p
	}
	if ci := getContextInfo(evt.Message); ci != nil {
		if part := ci.GetParticipant(); part != "" {
			if jid, err := types.ParseJID(part); err == nil {
				return resolveSenderPhone(jid).User
			}
			if p := normalizePhoneNumber(part); p != "" {
				return p
			}
		}
		for _, m := range ci.GetMentionedJID() {
			if jid, err := types.ParseJID(m); err == nil {
				return resolveSenderPhone(jid).User
			}
			if p := normalizePhoneNumber(m); p != "" {
				return p
			}
		}
	}
	return ""
}
