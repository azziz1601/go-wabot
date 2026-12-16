//go:build unix

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

const cronAutoStartTag = "# go-wabot-autostart"
const systemdUnitPath = "/etc/systemd/system/go-wabot.service"

func daemonSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func terminateProcess(pid int) error {
	if pid <= 0 {
		return os.ErrInvalid
	}
	return syscall.Kill(pid, syscall.SIGTERM)
}

func forceKillProcess(pid int) error {
	if pid <= 0 {
		return os.ErrInvalid
	}
	return syscall.Kill(pid, syscall.SIGKILL)
}

func cronLine(exe, dataDir string) string {
	return fmt.Sprintf(`@reboot %q run --data-dir %q %s`, exe, dataDir, cronAutoStartTag)
}

func readCrontabLines() ([]string, bool) {
	cmd := exec.Command("crontab", "-l")
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		if strings.Contains(strings.ToLower(errBuf.String()), "no crontab") {
			return nil, true
		}
		return nil, false
	}
	var lines []string
	for _, l := range strings.Split(out.String(), "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines, true
}

func writeCrontabLines(lines []string) error {
	if len(lines) == 0 {
		return exec.Command("crontab", "-r").Run()
	}
	cmd := exec.Command("crontab", "-")
	cmd.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	return cmd.Run()
}

func hasSystemd() bool {
	if os.Geteuid() != 0 {
		return false
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return false
	}
	_, err := exec.LookPath("systemctl")
	return err == nil
}

func ensureAutoStart(paths botPaths) string {
	exe, err := resolveExecutablePath()
	if err != nil {
		return ""
	}
	if _, err := exec.LookPath("crontab"); err == nil {
		want := cronLine(exe, paths.DataDir)
		lines, ok := readCrontabLines()
		if ok {
			var filtered []string
			already := false
			for _, l := range lines {
				if strings.Contains(l, cronAutoStartTag) {
					if l == want {
						already = true
					}
					continue
				}
				filtered = append(filtered, l)
			}
			if already {
				return "cron @reboot"
			}
			filtered = append(filtered, want)
			if writeCrontabLines(filtered) == nil {
				return "cron @reboot"
			}
		}
	}
	if hasSystemd() {
		unit := fmt.Sprintf(`[Unit]
Description=go-wabot WhatsApp Bot
After=network-online.target
Wants=network-online.target

[Service]
Type=forking
PIDFile=%s
ExecStart=%s run --data-dir %s
ExecStop=%s stop --data-dir %s
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
`, paths.PIDPath, exe, paths.DataDir, exe, paths.DataDir)
		if os.WriteFile(systemdUnitPath, []byte(unit), 0o644) == nil {
			_ = exec.Command("systemctl", "daemon-reload").Run()
			if exec.Command("systemctl", "enable", "go-wabot").Run() == nil {
				return "systemd"
			}
		}
	}
	return ""
}

func removeAutoStart(paths botPaths) {
	if _, err := exec.LookPath("crontab"); err == nil {
		if lines, ok := readCrontabLines(); ok {
			var kept []string
			changed := false
			for _, l := range lines {
				if strings.Contains(l, cronAutoStartTag) {
					changed = true
					continue
				}
				kept = append(kept, l)
			}
			if changed {
				_ = writeCrontabLines(kept)
			}
		}
	}
	if hasSystemd() {
		if _, err := os.Stat(systemdUnitPath); err == nil {
			_ = exec.Command("systemctl", "disable", "go-wabot").Run()
			_ = os.Remove(systemdUnitPath)
			_ = exec.Command("systemctl", "daemon-reload").Run()
		}
	}
}

func autoStartStatus() string {
	if _, err := exec.LookPath("crontab"); err == nil {
		if lines, ok := readCrontabLines(); ok {
			for _, l := range lines {
				if strings.Contains(l, cronAutoStartTag) {
					return "Aktif (cron @reboot)"
				}
			}
		}
	}
	if _, err := os.Stat(systemdUnitPath); err == nil {
		return "Aktif (systemd)"
	}
	return "Tidak aktif"
}
