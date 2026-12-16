package main

import (
	"encoding/json"
	"os"
	"sync"

	"go.mau.fi/whatsmeow/types"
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
	data, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(data, &om.owners)
	}
	return om
}

func (o *OwnerManager) IsOwner(jid types.JID) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.owners[jid.User]
}

func (o *OwnerManager) Add(user string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.owners[user] = true
	o.save()
}

func (o *OwnerManager) Del(user string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.owners, user)
	o.save()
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
