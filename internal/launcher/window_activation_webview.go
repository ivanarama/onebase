//go:build webview

package launcher

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

var (
	procEnumWindows          = user32.NewProc("EnumWindows")
	procSetWindowProp        = user32.NewProc("SetPropW")
	procGetWindowProp        = user32.NewProc("GetPropW")
	procRemoveWindowProp     = user32.NewProc("RemovePropW")
	procWindowProcess        = user32.NewProc("GetWindowThreadProcessId")
	procAllowForeground      = user32.NewProc("AllowSetForegroundWindow")
	procFlashWindow          = user32.NewProc("FlashWindow")
	enumerateLauncherWindows = syscall.NewCallback(collectLauncherWindow)
)

const (
	mainLauncherWindow uintptr = iota + 1
	enterpriseLauncherWindow
)

func launcherWindowProperty() *uint16 {
	path, err := OnebasePath(instanceLockFileName)
	if err != nil {
		return nil
	}
	key := sha256.Sum256([]byte(strings.ToLower(path)))
	property, _ := syscall.UTF16PtrFromString(fmt.Sprintf("OneBase.Launcher.%x", key))
	return property
}

type launcherWindowSearch struct {
	property         *uint16
	main, enterprise uintptr
}

func collectLauncherWindow(hwnd uintptr, search *launcherWindowSearch) uintptr {
	kind, _, _ := procGetWindowProp.Call(hwnd, uintptr(unsafe.Pointer(search.property)))
	switch kind {
	case mainLauncherWindow:
		search.main = hwnd
	case enterpriseLauncherWindow:
		search.enterprise = hwnd
		return 0
	}
	return 1
}

// ActivateExistingWindow restores an exact OneBase window on this desktop.
// Windows may decline focus when the shell did not grant foreground rights;
// the window is still shown and its taskbar button signals the operator.
func ActivateExistingWindow() bool {
	property := launcherWindowProperty()
	if property == nil {
		return false
	}
	search := launcherWindowSearch{property: property}
	procEnumWindows.Call(enumerateLauncherWindows, uintptr(unsafe.Pointer(&search)))
	hwnd := search.enterprise
	if hwnd == 0 {
		hwnd = search.main
	}
	if hwnd == 0 {
		return false
	}
	var processID uint32
	if thread, _, _ := procWindowProcess.Call(hwnd, uintptr(unsafe.Pointer(&processID))); thread == 0 {
		return false
	}
	procAllowForeground.Call(uintptr(processID))
	posted, _, _ := procPostMessage.Call(hwnd, wmActivateLauncher, 0, 0)
	return posted != 0
}
