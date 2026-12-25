//go:build windows

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"filippo.io/age"
	"golang.org/x/sys/windows"
)

func setAttributes(t *testing.T, path string, attrs uint32) {
	t.Helper()
	p, _ := windows.UTF16PtrFromString(path)
	if err := windows.SetFileAttributes(p, attrs); err != nil {
		t.Fatal(err)
	}
}

// A settings file another program holds open must not be replaced by blank settings.
func TestLockedSettingsAreNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, settingsFile)
	write(t, path, `{"activeTab":"recipient","identities":"C:\\keys\\me.txt"}`)
	p, _ := windows.UTF16PtrFromString(path)
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	s := &SageService{baseDir: dir}
	st := s.LoadSettings()
	windows.CloseHandle(h)
	if !strings.Contains(st.Notice, "could not be read") {
		t.Errorf("notice %q", st.Notice)
	}
	if err := s.SaveSettings(st); err == nil {
		t.Error("saving should be refused")
	}
	if !strings.Contains(read(t, path), "me.txt") {
		t.Error("the settings were overwritten")
	}
}

func TestFolderLeavesOutSystemFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.txt"), "a")
	ini, hidden := filepath.Join(dir, "desktop.ini"), filepath.Join(dir, "hidden.txt")
	write(t, ini, "x")
	write(t, hidden, "x")
	setAttributes(t, ini, windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM)
	setAttributes(t, hidden, windows.FILE_ATTRIBUTE_HIDDEN) // the user's own: added
	gone := filepath.Join(dir, "gone")
	os.Mkdir(gone, 0o700)
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(dir, "link"), gone).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	os.Remove(gone)

	files, _, system, problems := expandPaths([]string{dir})
	if len(files) != 2 || system != 1 {
		t.Errorf("files %v, system %d", files, system)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "link: not found") {
		t.Errorf("a dangling link should be reported: %v", problems)
	}
	// Chosen by hand, it is added.
	if files, _, _, _ := expandPaths([]string{ini}); len(files) != 1 {
		t.Error("a system file added by itself should be accepted")
	}
}

func TestZoneMarkIsKept(t *testing.T) {
	dir := t.TempDir()
	id := newKey(t)
	const mark = "[ZoneTransfer]\r\nZoneId=3\r\n"
	src := filepath.Join(dir, "setup.exe")
	write(t, src, "program")
	write(t, src+":Zone.Identifier", mark)
	enc, err := processFile(context.Background(), src, true, []age.Recipient{id.Recipient()}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := processFile(context.Background(), enc, false, nil, []age.Identity{id}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if read(t, out) != "program" || read(t, out+":Zone.Identifier") != mark {
		t.Error("content or mark lost")
	}
}

// Runs in a window station of its own, which has its own clipboard, so the test never
// touches the clipboard of whoever runs it.
func TestCopySecret(t *testing.T) {
	createWinsta := user32.NewProc("CreateWindowStationW")
	setWinsta := user32.NewProc("SetProcessWindowStation")
	getWinsta := user32.NewProc("GetProcessWindowStation")
	isAvailable := user32.NewProc("IsClipboardFormatAvailable")
	getData := user32.NewProc("GetClipboardData")

	old, _, _ := getWinsta.Call()
	const allAccess = 0x37F
	own, _, err := createWinsta.Call(0, 0, allAccess, 0)
	if own == 0 {
		t.Skipf("no window station: %v", err)
	}
	if r, _, err := setWinsta.Call(own); r == 0 {
		t.Skipf("can't switch window station: %v", err)
	}
	defer func() {
		setWinsta.Call(old)
		user32.NewProc("CloseWindowStation").Call(own)
	}()

	const secret = "abcde-fghjk-ä€"
	if err := copySecret(secret); err != nil {
		t.Fatal(err)
	}
	for _, name := range clipboardOptOuts {
		p, _ := windows.UTF16PtrFromString(name)
		format, _, _ := procRegisterClipboardFormat.Call(uintptr(unsafe.Pointer(p)))
		if r, _, _ := isAvailable.Call(format); r == 0 {
			t.Errorf("%s is missing", name)
		}
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if r, _, err := procOpenClipboard.Call(0); r == 0 {
		t.Fatal(err)
	}
	defer procCloseClipboard.Call()
	h, _, _ := getData.Call(cfUnicodeText)
	src, _, _ := procGlobalLock.Call(h)
	if src == 0 {
		t.Fatal("no text on the clipboard")
	}
	defer procGlobalUnlock.Call(h)
	want, _ := windows.UTF16FromString(secret)
	got := make([]uint16, len(want))
	procMoveMemory.Call(uintptr(unsafe.Pointer(&got[0])), src, uintptr(len(got))*2)
	if windows.UTF16ToString(got) != secret || got[len(got)-1] != 0 {
		t.Errorf("got %q", windows.UTF16ToString(got))
	}
}
