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
	procSendMessageTimeout   = user32.NewProc("SendMessageTimeoutW")
	procWindowProcess        = user32.NewProc("GetWindowThreadProcessId")
	procAllowForeground      = user32.NewProc("AllowSetForegroundWindow")
	procFlashWindow          = user32.NewProc("FlashWindow")
	enumerateLauncherWindows = syscall.NewCallback(collectLauncherWindow)
)

const (
	mainLauncherWindow uintptr = iota + 1
	enterpriseLauncherWindow
	closingLauncherWindow
	closingEnterpriseWindow
)

const (
	windowActivationAccepted uintptr = iota + 1
	windowActivationClosing
	windowActivationFlags = 0x0001 | 0x0002 | 0x0020 // block, abort if hung, report window exit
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
	closing          bool
}

func collectLauncherWindow(hwnd uintptr, search *launcherWindowSearch) uintptr {
	kind, _, _ := procGetWindowProp.Call(hwnd, uintptr(unsafe.Pointer(search.property)))
	switch kind {
	case mainLauncherWindow:
		search.main = hwnd
	case enterpriseLauncherWindow:
		search.enterprise = hwnd
		return 0
	case closingLauncherWindow, closingEnterpriseWindow:
		search.closing = true
	}
	return 1
}

// ActivateExistingWindow succeeds only when the owning UI thread confirms it
// can keep the window open. The caller waits for the lease during shutdown.
func ActivateExistingWindow() (activated, closing bool) {
	property := launcherWindowProperty()
	if property == nil {
		return false, false
	}
	search := launcherWindowSearch{property: property}
	procEnumWindows.Call(enumerateLauncherWindows, uintptr(unsafe.Pointer(&search)))
	hwnd := search.enterprise
	if hwnd == 0 {
		if search.closing {
			return false, true
		}
		hwnd = search.main
	}
	if hwnd == 0 {
		return false, false
	}
	var processID uint32
	if thread, _, _ := procWindowProcess.Call(hwnd, uintptr(unsafe.Pointer(&processID))); thread == 0 {
		return false, search.closing
	}
	procAllowForeground.Call(uintptr(processID))
	var reply uintptr
	received, _, _ := procSendMessageTimeout.Call(hwnd, wmActivateLauncher, 0, 0, windowActivationFlags,
		200, uintptr(unsafe.Pointer(&reply)))
	if received == 0 {
		return false, search.closing
	}
	return reply == windowActivationAccepted, reply == windowActivationClosing
}
