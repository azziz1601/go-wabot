//go:build !unix

package main

import (
	"os"
	"syscall"
)

func daemonSysProcAttr() *syscall.SysProcAttr {
	return nil
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	return err == nil && p != nil
}

func terminateProcess(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

func forceKillProcess(pid int) error {
	return terminateProcess(pid)
}

func ensureAutoStart(paths botPaths) string {
	return ""
}

func removeAutoStart(paths botPaths) {}

func autoStartStatus() string {
	return "Tidak tersedia"
}
