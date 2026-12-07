//go:build windows

package keybind

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procSetWindowsHookExW        = user32.NewProc("SetWindowsHookExW")
	procCallNextHookEx           = user32.NewProc("CallNextHookEx")
	procUnhookWindowsHookEx      = user32.NewProc("UnhookWindowsHookEx")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procPeekMessageW             = user32.NewProc("PeekMessageW")
	procPostThreadMessageW       = user32.NewProc("PostThreadMessageW")
	procGetAsyncKeyState         = user32.NewProc("GetAsyncKeyState")
	procGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")

	procGetModuleHandleW           = kernel32.NewProc("GetModuleHandleW")
	procGetCurrentThreadId         = kernel32.NewProc("GetCurrentThreadId")
	procOpenProcess                = kernel32.NewProc("OpenProcess")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
	procCloseHandle                = kernel32.NewProc("CloseHandle")
)

const (
	whKeyboardLL  = 13
	wmKeyDown     = 0x100
	wmKeyUp       = 0x101
	wmSysKeyDown  = 0x104
	wmSysKeyUp    = 0x105
	wmQuit        = 0x12
	queryLimited  = 0x1000
	hcAction      = 0
	keyDownBitAKS = 0x8000
)

type kbdLLHook struct {
	VkCode, ScanCode, Flags, Time uint32
	ExtraInfo                     uintptr
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	x, y    int32
	private uint32
}

// Supported reports whether global keybinds work on this OS.
func Supported() bool { return true }

func keyHeld(vk uintptr) bool {
	r, _, _ := procGetAsyncKeyState.Call(vk)
	return r&keyDownBitAKS != 0
}

// CurrentMods reads the modifier keys held right now.
func CurrentMods() Mod {
	var m Mod
	if keyHeld(0x11) {
		m |= ModCtrl
	}
	if keyHeld(0x12) {
		m |= ModAlt
	}
	if keyHeld(0x10) {
		m |= ModShift
	}
	if keyHeld(0x5B) || keyHeld(0x5C) {
		m |= ModWin
	}
	return m
}

// ForegroundExe returns the lowercase executable name of the window in front, or "".
func ForegroundExe() string {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return ""
	}
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return ""
	}
	h, _, _ := procOpenProcess.Call(queryLimited, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	buf := make([]uint16, 512)
	size := uint32(len(buf))
	if r, _, _ := procQueryFullProcessImageNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
		return ""
	}
	return strings.ToLower(filepath.Base(syscall.UTF16ToString(buf[:size])))
}

// MuMuInFront reports whether a MuMu emulator window has keyboard focus.
func MuMuInFront() bool { return strings.HasPrefix(ForegroundExe(), "mumu") }

// Run installs a low-level keyboard hook and feeds m until ctx ends. fire runs on its own
// goroutine so the hook always returns quickly. It blocks; call it on its own goroutine.
func Run(ctx context.Context, m *Matcher, fire func(action string)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	cb := syscall.NewCallback(func(code int, wParam uintptr, lParam uintptr) uintptr {
		if int32(code) == hcAction {
			ev := *(**kbdLLHook)(unsafe.Pointer(&lParam))
			swallow := false
			switch wParam {
			case wmKeyDown, wmSysKeyDown:
				var action string
				action, swallow = m.KeyDown(ev.VkCode)
				if action != "" {
					go fire(action)
				}
			case wmKeyUp, wmSysKeyUp:
				swallow = m.KeyUp(ev.VkCode)
			}
			if swallow {
				return 1
			}
		}
		r, _, _ := procCallNextHookEx.Call(0, uintptr(int32(code)), wParam, lParam)
		return r
	})
	mod, _, _ := procGetModuleHandleW.Call(0)
	hook, _, err := procSetWindowsHookExW.Call(whKeyboardLL, cb, mod, 0)
	if hook == 0 {
		return errors.New("install keyboard hook: " + err.Error())
	}
	defer procUnhookWindowsHookEx.Call(hook)

	// Force-create this thread's message queue before the cancel goroutine can call
	// PostThreadMessageW(WM_QUIT), preventing a lost quit message if ctx cancels early.
	var msg winMsg
	procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 0)

	tid, _, _ := procGetCurrentThreadId.Call()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			procPostThreadMessageW.Call(tid, wmQuit, 0, 0)
		case <-done:
		}
	}()
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			return nil
		}
	}
}
