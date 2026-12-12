//go:build !windows

package main

import "errors"

// 非 Windows 平台没有开机启动注册表键：接口保持同名，界面功能如实降级为不可用。
// （本程序实际只在 Windows 桌面运行，这份桩保证其他平台能编译。）

var errAutoStartUnsupported = errors.New("开机启动仅支持 Windows")

// applyAutoStart 非 Windows 平台不支持开机启动。
func applyAutoStart(enabled bool) error {
	return errAutoStartUnsupported
}

// autoStartEnabled 非 Windows 平台读不到注册表，恒为不可用。
func autoStartEnabled() (bool, error) {
	return false, errAutoStartUnsupported
}
