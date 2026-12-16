package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type OnlineSchedule struct {
	ID           string `json:"id"`
	IntervalSecs uint64 `json:"interval_secs"`
	NextRun      int64  `json:"next_run"`
}

type BotConfig struct {
	PrivateMode     bool             `json:"private_mode"`
	GroupMode       string           `json:"group_mode"` // all, whitelist, blacklist
	AllowGroups     []string         `json:"allow_groups"`
	BlockGroups     []string         `json:"block_groups"`
	AutoUpdate      bool             `json:"autoupdate"`
	WebhookURL      string           `json:"webhook_url"`
	OnlineSchedules []OnlineSchedule `json:"online_schedules"`
}

type ConfigManager struct {
	path string
	mu   sync.RWMutex
	cfg  BotConfig
}

func NewConfigManager(path string) *ConfigManager {
	cm := &ConfigManager{
		path: path,
		cfg: BotConfig{
			GroupMode: "all",
		},
	}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &cm.cfg)
	}
	if cm.cfg.GroupMode == "" {
		cm.cfg.GroupMode = "all"
	}
	return cm
}

func (c *ConfigManager) saveLocked() {
	data, _ := json.MarshalIndent(c.cfg, "", "  ")
	_ = os.WriteFile(c.path, data, 0o600)
}

func (c *ConfigManager) IsAllowed(evt *events.Message) bool {
	if isSenderOwner(evt) {
		return true
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.cfg.PrivateMode {
		return false
	}

	chat := evt.Info.Chat
	if chat.Server != types.GroupServer {
		return true
	}

	jidStr := chat.String()
	switch c.cfg.GroupMode {
	case "whitelist":
		return containsStr(c.cfg.AllowGroups, jidStr)
	case "blacklist":
		return !containsStr(c.cfg.BlockGroups, jidStr)
	default:
		return true
	}
}

func (c *ConfigManager) SetPrivateMode(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.PrivateMode = on
	c.saveLocked()
}

func (c *ConfigManager) PrivateMode() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg.PrivateMode
}

func (c *ConfigManager) SetGroupMode(mode string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.GroupMode = mode
	c.saveLocked()
}

func (c *ConfigManager) AllowGroup(jid string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if containsStr(c.cfg.AllowGroups, jid) {
		return false
	}
	c.cfg.AllowGroups = append(c.cfg.AllowGroups, jid)
	c.saveLocked()
	return true
}

func (c *ConfigManager) BlockGroup(jid string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if containsStr(c.cfg.BlockGroups, jid) {
		return false
	}
	c.cfg.BlockGroups = append(c.cfg.BlockGroups, jid)
	c.saveLocked()
	return true
}

func (c *ConfigManager) UnallowGroup(jid string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	var removed bool
	c.cfg.AllowGroups, removed = removeStr(c.cfg.AllowGroups, jid)
	if removed {
		c.saveLocked()
	}
	return removed
}

func (c *ConfigManager) UnblockGroup(jid string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	var removed bool
	c.cfg.BlockGroups, removed = removeStr(c.cfg.BlockGroups, jid)
	if removed {
		c.saveLocked()
	}
	return removed
}

func (c *ConfigManager) Snapshot() BotConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := c.cfg
	out.AllowGroups = append([]string(nil), c.cfg.AllowGroups...)
	out.BlockGroups = append([]string(nil), c.cfg.BlockGroups...)
	out.OnlineSchedules = append([]OnlineSchedule(nil), c.cfg.OnlineSchedules...)
	return out
}

func (c *ConfigManager) SetAutoUpdate(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.AutoUpdate = on
	c.saveLocked()
}

func (c *ConfigManager) SetWebhookURL(u string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.WebhookURL = u
	c.saveLocked()
}

func (c *ConfigManager) UpdateSchedules(fn func([]OnlineSchedule) []OnlineSchedule) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.OnlineSchedules = fn(c.cfg.OnlineSchedules)
	c.saveLocked()
}

func handlePrivateCommand(evt *events.Message, args []string) string {
	if !isSenderOwner(evt) {
		return "Perintah ini khusus untuk *Owner* bot."
	}
	if len(args) == 0 {
		state := "OFF"
		if botCfg.PrivateMode() {
			state = "ON"
		}
		return fmt.Sprintf("Mode Private saat ini: *%s*\nGunakan `/private on` atau `/private off`", state)
	}
	switch strings.ToLower(args[0]) {
	case "on", "1", "true", "aktif":
		botCfg.SetPrivateMode(true)
		return "Mode Private *AKTIF* (hanya Owner yang bisa memakai bot)."
	case "off", "0", "false", "nonaktif":
		botCfg.SetPrivateMode(false)
		return "Mode Private *NONAKTIF* (semua user sesuai aturan grup bisa memakai bot)."
	default:
		return "Gunakan `/private on` atau `/private off`"
	}
}

func handleGroupAccessCommand(evt *events.Message, args []string) string {
	if !isSenderOwner(evt) {
		return "Perintah ini khusus untuk *Owner* bot."
	}
	if len(args) == 0 {
		snap := botCfg.Snapshot()
		return fmt.Sprintf(
			"*GROUP ACCESS*\n• Mode: `%s`\n• Allow: %d grup\n• Block: %d grup\n\nGunakan:\n• `/gc mode all|whitelist|blacklist`\n• `/gc allow [id_grup]`\n• `/gc block [id_grup]`\n• `/gc list [allow|block]`",
			snap.GroupMode, len(snap.AllowGroups), len(snap.BlockGroups),
		)
	}

	sub := strings.ToLower(args[0])
	switch sub {
	case "mode":
		if len(args) < 2 {
			return "Gunakan: `/gc mode all|whitelist|blacklist`"
		}
		mode := strings.ToLower(args[1])
		if mode != "all" && mode != "whitelist" && mode != "blacklist" {
			return "Mode harus `all`, `whitelist`, atau `blacklist`."
		}
		botCfg.SetGroupMode(mode)
		return fmt.Sprintf("Mode akses grup diubah ke *%s*.", mode)
	case "allow", "unblock":
		targets := parseGroupTargets(evt, args[1:])
		if len(targets) == 0 {
			return "Masukkan ID grup atau jalankan di dalam grup."
		}
		for _, g := range targets {
			if sub == "unblock" {
				botCfg.UnblockGroup(g)
			} else {
				botCfg.AllowGroup(g)
			}
		}
		return "Daftar allow grup diperbarui: " + strings.Join(targets, ", ")
	case "block", "unallow":
		targets := parseGroupTargets(evt, args[1:])
		if len(targets) == 0 {
			return "Masukkan ID grup atau jalankan di dalam grup."
		}
		for _, g := range targets {
			if sub == "unallow" {
				botCfg.UnallowGroup(g)
			} else {
				botCfg.BlockGroup(g)
			}
		}
		return "Daftar block grup diperbarui: " + strings.Join(targets, ", ")
	case "list":
		snap := botCfg.Snapshot()
		kind := ""
		if len(args) > 1 {
			kind = strings.ToLower(args[1])
		}
		if kind == "allow" {
			if len(snap.AllowGroups) == 0 {
				return "Daftar allow kosong."
			}
			return "*Allowed Groups:*\n• " + strings.Join(snap.AllowGroups, "\n• ")
		}
		if kind == "block" {
			if len(snap.BlockGroups) == 0 {
				return "Daftar block kosong."
			}
			return "*Blocked Groups:*\n• " + strings.Join(snap.BlockGroups, "\n• ")
		}
		return fmt.Sprintf("Mode: `%s`\nAllow (%d): %s\nBlock (%d): %s",
			snap.GroupMode,
			len(snap.AllowGroups), strings.Join(snap.AllowGroups, ", "),
			len(snap.BlockGroups), strings.Join(snap.BlockGroups, ", "),
		)
	default:
		return "Gunakan `/gc mode|allow|block|list`"
	}
}

func parseGroupTargets(evt *events.Message, args []string) []string {
	var out []string
	for _, a := range args {
		for _, tok := range strings.Split(a, ",") {
			if g := normalizeGroupID(tok); g != "" {
				out = append(out, g)
			}
		}
	}
	if len(out) == 0 && evt.Info.Chat.Server == types.GroupServer {
		out = append(out, evt.Info.Chat.String())
	}
	return out
}

func normalizeGroupID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasSuffix(s, "@g.us") {
		return s
	}
	if len(s) >= 8 {
		return s + "@g.us"
	}
	return ""
}

func containsStr(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}

func removeStr(slice []string, target string) ([]string, bool) {
	out := make([]string, 0, len(slice))
	removed := false
	for _, s := range slice {
		if s == target {
			removed = true
			continue
		}
		out = append(out, s)
	}
	return out, removed
}
