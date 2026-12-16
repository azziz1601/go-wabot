//go:build !unix

package main

import "os"

func restartSelf(_ string) {
	os.Exit(0)
}
