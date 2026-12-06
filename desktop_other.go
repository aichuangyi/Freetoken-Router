//go:build !windows

package main

import "log"

// runDesktop 在非 Windows 平台不启用原生窗口，回落到系统浏览器。
func runDesktop(url string) bool { return false }

func showFatal(title, msg string) {
	log.Printf("%s: %s", title, msg)
}
