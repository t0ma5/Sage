//go:build windows

package main

import (
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                      = windows.NewLazySystemDLL("user32.dll")
	procOpenClipboard           = user32.NewProc("OpenClipboard")
	procCloseClipboard          = user32.NewProc("CloseClipboard")
	procEmptyClipboard          = user32.NewProc("EmptyClipboard")
	procSetClipboardData        = user32.NewProc("SetClipboardData")
	procRegisterClipboardFormat = user32.NewProc("RegisterClipboardFormatW")

	kernel32         = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalAlloc  = kernel32.NewProc("GlobalAlloc")
	procGlobalFree   = kernel32.NewProc("GlobalFree")
	procGlobalLock   = kernel32.NewProc("GlobalLock")
	procGlobalUnlock = kernel32.NewProc("GlobalUnlock")
	procMoveMemory   = kernel32.NewProc("RtlMoveMemory")
)

const cfUnicodeText = 13

// clipboardOptOuts are the formats that keep a clipboard entry out of the clipboard
// history (Win+V), the cloud clipboard and clipboard managers that respect them, as
// password managers do. Each holds a DWORD 0; for the first, being there is enough.
var clipboardOptOuts = []string{
	"ExcludeClipboardContentFromMonitorProcessing",
	"CanIncludeInClipboardHistory",
	"CanUploadToCloudClipboard",
}

// copySecret puts text on the clipboard with the opt-outs above.
func copySecret(text string) error {
	u, err := windows.UTF16FromString(text)
	if err != nil {
		return err
	}
	// The clipboard belongs to the thread that opened it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	for try := 0; ; try++ {
		r, _, err := procOpenClipboard.Call(0)
		if r != 0 {
			break
		}
		if try == 20 {
			return fmt.Errorf("the clipboard is in use by another program (%v)", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	defer procCloseClipboard.Call()
	if r, _, err := procEmptyClipboard.Call(); r == 0 {
		return fmt.Errorf("the clipboard can't be cleared: %v", err)
	}

	// The opt-outs go first: if one fails, the passphrase is never put there without it.
	var zero uint32
	for _, name := range clipboardOptOuts {
		p, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return err
		}
		format, _, err := procRegisterClipboardFormat.Call(uintptr(unsafe.Pointer(p)))
		if format == 0 {
			return fmt.Errorf("can't copy: %v", err)
		}
		if err := setClipboard(format, unsafe.Pointer(&zero), unsafe.Sizeof(zero)); err != nil {
			return err
		}
	}
	return setClipboard(cfUnicodeText, unsafe.Pointer(&u[0]), uintptr(len(u))*2)
}

// setClipboard copies size bytes into global memory and hands it to the clipboard,
// which then owns it.
func setClipboard(format uintptr, data unsafe.Pointer, size uintptr) error {
	const gmemMoveable = 2
	h, _, err := procGlobalAlloc.Call(gmemMoveable, size)
	if h == 0 {
		return fmt.Errorf("can't copy: %v", err)
	}
	dst, _, err := procGlobalLock.Call(h)
	if dst == 0 {
		procGlobalFree.Call(h)
		return fmt.Errorf("can't copy: %v", err)
	}
	procMoveMemory.Call(dst, uintptr(data), size)
	procGlobalUnlock.Call(h)
	if r, _, err := procSetClipboardData.Call(format, h); r == 0 {
		procGlobalFree.Call(h)
		return fmt.Errorf("can't copy: %v", err)
	}
	return nil
}
