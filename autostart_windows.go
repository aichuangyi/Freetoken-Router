//go:build windows

package main

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 开机自启动：写 HKCU\Software\Microsoft\Windows\CurrentVersion\Run。
// 用 Run 键而不是启动文件夹快捷方式：无需管理员权限、任务管理器「启动」页可见可禁用，
// 用户在系统层面禁用它时以系统为准（Run 键仍在但 Windows 不再执行）。

const (
	autoStartKeyName = "FreeTokenRouter"
	autoStartRunPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	hkeyCurrentUser  = 0x80000001
	keySetValue      = 2   // KEY_SET_VALUE（0x0002）
	keyQueryValue    = 1   // KEY_QUERY_VALUE（0x0001）
	valueTypeString  = 1   // REG_SZ
	errorMoreData    = 234 // ERROR_MORE_DATA
	errorNotFound    = 2   // ERROR_FILE_NOT_FOUND
)

var (
	procRegOpenKeyExW    = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegOpenKeyExW")
	procRegSetValueExW   = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegSetValueExW")
	procRegDeleteValueW  = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegDeleteValueW")
	procRegCloseKey      = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegCloseKey")
	procRegQueryValueExW = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegQueryValueExW")
)

// unsafeStringPtr 把字符串转成 UTF-16 指针（syscall 的 API 约定）。
func unsafeStringPtr(s string) uintptr {
	p, _ := windows.UTF16PtrFromString(s)
	return uintptr(unsafe.Pointer(p))
}

// applyAutoStart 把「开机启动」开关落到注册表。enabled=true 写入 exe 路径（带引号，
// 路径里有空格也不会被拆开），false 删除值。值已存在/已不存在时不报错（幂等）。
func applyAutoStart(enabled bool) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("取 exe 路径失败：%v", err)
	}
	// 写路径要 SET+QUERY 两个权限：写之前先确认键能打开，读取时用 QUERY
	var h windows.Handle
	r, _, lastErr := procRegOpenKeyExW.Call(
		hkeyCurrentUser, unsafeStringPtr(autoStartRunPath), 0, keySetValue|keyQueryValue,
		uintptr(unsafe.Pointer(&h)))
	if r != 0 || h == 0 {
		return fmt.Errorf("打开注册表 Run 键失败：%v", lastErr)
	}
	defer procRegCloseKey.Call(uintptr(h))

	if enabled {
		valStr := `"` + exe + `"`
		val, _ := windows.UTF16PtrFromString(valStr)
		if r, _, e := procRegSetValueExW.Call(uintptr(h), uintptr(unsafeStringPtr(autoStartKeyName)), 0,
			valueTypeString, uintptr(unsafe.Pointer(val)), uintptr(len(valStr)*2)); r != 0 {
			return fmt.Errorf("写入注册表失败：%v", e)
		}
		return nil
	}
	if r, _, _ := procRegDeleteValueW.Call(uintptr(h), uintptr(unsafeStringPtr(autoStartKeyName))); r != 0 {
		// 值本来就不存在（首次关闭）：不算失败
		if int(r) != errorNotFound {
			return fmt.Errorf("删除注册表值失败（错误码 %d）", r)
		}
	}
	return nil
}

// autoStartEnabled 读注册表看「开机启动」当前是否真的启用。
// 界面勾选框据此显示真实状态，避免「勾了但系统没生效」的假成功。
func autoStartEnabled() (bool, error) {
	var h windows.Handle
	r, _, lastErr := procRegOpenKeyExW.Call(
		hkeyCurrentUser, unsafeStringPtr(autoStartRunPath), 0, keyQueryValue,
		uintptr(unsafe.Pointer(&h)))
	if r != 0 || h == 0 {
		return false, fmt.Errorf("打开注册表 Run 键失败：%v", lastErr)
	}
	defer procRegCloseKey.Call(uintptr(h))

	var buf [1024]uint16
	cbData := uint32(unsafe.Sizeof(buf)) // lpcbData 是入出参：指向存放字节数的 DWORD
	r, _, e := procRegQueryValueExW.Call(uintptr(h), uintptr(unsafeStringPtr(autoStartKeyName)), 0, 0,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&cbData)))
	if r == 0 {
		return true, nil
	}
	if int(r) == errorNotFound {
		return false, nil
	}
	if int(r) == errorMoreData {
		return false, fmt.Errorf("注册表值过大")
	}
	return false, fmt.Errorf("读取注册表失败：%v", e)
}
