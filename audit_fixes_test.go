package main

// Tests for the fixes from the December 2026 audit.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
)

func encryptTo(t *testing.T, path, content string, useArmor bool, r age.Recipient) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src")
	write(t, src, content)
	out, err := processFile(context.Background(), src, true, []age.Recipient{r}, nil, useArmor, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := renameNoReplace(out, path); err != nil {
		t.Fatal(err)
	}
	return path
}

func newKey(t *testing.T) *age.HybridIdentity {
	t.Helper()
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestKeyFilesWithBOMAndSpaces(t *testing.T) {
	id, _ := age.GenerateX25519Identity()
	dir := t.TempDir()
	for name, wrap := range map[string]func(string) string{
		"bom":    func(s string) string { return "\xef\xbb\xbf" + s },
		"spaces": func(s string) string { return "  # note\r\n\t" + s + "  \r\n" },
	} {
		p := filepath.Join(dir, name+".txt")
		write(t, p, wrap(id.String()))
		if ids, err := parseIdentityFile(p); err != nil || len(ids) != 1 {
			t.Errorf("identity, %s: %v", name, err)
		}
		write(t, p, wrap(id.Recipient().String()))
		if recs, err := parseRecipientsFile(p); err != nil || len(recs) != 1 {
			t.Errorf("recipients, %s: %v", name, err)
		}
	}
	p := filepath.Join(dir, "utf16.txt")
	write(t, p, "\xff\xfeA\x00G\x00E\x00")
	if _, err := parseIdentityFile(p); err == nil || !strings.Contains(err.Error(), "UTF-16") {
		t.Errorf("identity, UTF-16: %v", err)
	}
	if _, err := parseRecipientsFile(p); err == nil || !strings.Contains(err.Error(), "UTF-16") {
		t.Errorf("recipients, UTF-16: %v", err)
	}
}

func TestDecryptedNameIsOpenable(t *testing.T) {
	for in, want := range map[string]string{
		`report .age`:    `report`,
		`report..age`:    `report`,
		`a.txt. .AGE`:    `a.txt`,
		`...age`:         `...age.decrypted`,
		`message.asc`:    `message.asc.decrypted`,
		`.gitignore.age`: `.gitignore`,
	} {
		dir := t.TempDir()
		if got := decryptedName(filepath.Join(dir, in)); got != filepath.Join(dir, want) {
			t.Errorf("%q: got %q, want %q", in, filepath.Base(got), want)
		}
	}
}

// Someone else's file first in the list must not stop the rest.
func TestWrongKeyDoesNotStopTheBatch(t *testing.T) {
	dir := t.TempDir()
	me := newKey(t)
	a := encryptTo(t, filepath.Join(dir, "a.txt.age"), "A", false, newKey(t).Recipient())
	b := encryptTo(t, filepath.Join(dir, "b.txt.age"), "B", false, me.Recipient())
	done := (&SageService{}).run(context.Background(), []string{a, b}, false, nil, []age.Identity{me}, false)
	if !strings.HasPrefix(done.Summary, "Finished: 1 OK, 1 failed.") || read(t, filepath.Join(dir, "b.txt")) != "B" {
		t.Fatalf("summary %q", done.Summary)
	}
	if done.Results[0].Error != "none of your keys can open this file" {
		t.Fatalf("error %q", done.Results[0].Error)
	}
}

func TestWrongTabIsExplained(t *testing.T) {
	dir := t.TempDir()
	me := newKey(t)
	passFile := encryptWith(t, dir, "p.txt", "P", "one")
	keyFile := encryptTo(t, filepath.Join(dir, "k.txt.age"), "K", false, me.Recipient())
	s := &SageService{}

	done := s.run(context.Background(), []string{passFile}, false, nil, []age.Identity{me}, false)
	if !strings.Contains(done.Results[0].Error, "use the Passphrase tab") {
		t.Errorf("passphrase file with keys: %q", done.Results[0].Error)
	}
	// A key file first doesn't stop a passphrase batch: no passphrase was tried on it.
	done = s.run(context.Background(), []string{keyFile, passFile}, false, nil, identityFor(t, "one"), false)
	if !strings.Contains(done.Results[0].Error, "use the Keys tab") || len(done.Results) != 2 || !done.Results[1].OK {
		t.Errorf("key file with a passphrase: %+v", done.Results)
	}
	os.Remove(filepath.Join(dir, "p.txt"))
	done = s.run(context.Background(), []string{passFile, keyFile}, false, nil, identityFor(t, "two"), false)
	if done.Results[0].Error != "wrong passphrase" || !strings.Contains(done.Summary, "1 not processed (after a wrong passphrase)") {
		t.Errorf("wrong passphrase: %+v", done)
	}
}

func TestStrayAgeFileDoesNotEmptyTheList(t *testing.T) {
	dir := t.TempDir()
	txt, enc := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.age")
	write(t, txt, "a")
	write(t, enc, "x")
	s := &SageService{}
	res := s.AddPaths([]string{txt}, "encrypt", []string{enc})
	if res.Mode != "encrypt" || len(res.Files) != 1 || res.Files[0] != txt || !res.Warn || !strings.Contains(res.Note, "1 .age file(s) not added") {
		t.Fatalf("%+v", res)
	}
	res = s.AddPaths([]string{enc}, "decrypt", []string{txt})
	if res.Mode != "decrypt" || len(res.Files) != 1 || res.Files[0] != enc || !res.Warn || !strings.Contains(res.Note, "1 other file(s) not added") {
		t.Fatalf("%+v", res)
	}
}

func TestAgeFileWithoutTheName(t *testing.T) {
	dir := t.TempDir()
	me := newKey(t)
	asc := encryptTo(t, filepath.Join(dir, "message.asc"), "hello", true, me.Recipient())
	bin := encryptTo(t, filepath.Join(dir, "blob"), "hello", false, me.Recipient())
	txt := filepath.Join(dir, "a.txt")
	write(t, txt, "a")
	s := &SageService{}

	res := s.AddPaths(nil, "", []string{asc, bin})
	if res.Mode != "decrypt" || len(res.AgeFiles) != 2 || res.Warn {
		t.Fatalf("%+v", res)
	}
	keyFile := filepath.Join(t.TempDir(), "key.txt")
	write(t, keyFile, me.String())
	if err := s.Start(Request{Files: res.Files, Tab: "recipient", Identities: keyFile}); err != nil {
		t.Fatal(err)
	}
	s.inflight.Wait()
	if read(t, asc+".decrypted") != "hello" || read(t, bin+".decrypted") != "hello" {
		t.Fatal("not decrypted")
	}
	// Among ordinary files it doesn't turn the list into a decrypt list.
	res = s.AddPaths(nil, "", []string{txt, asc})
	if res.Mode != "encrypt" || len(res.Files) != 2 || !res.Warn || !strings.Contains(res.Note, "1 file(s) already encrypted") {
		t.Fatalf("mixed: %+v", res)
	}
	// Nor does it when the ordinary files have left the list (removed, or done).
	if st := s.Status(Request{Files: []string{asc}, Mode: "encrypt"}); st.Button != "Encrypt 1 file" {
		t.Fatalf("after removing the others: %+v", st)
	}
	if res := s.AddPaths([]string{asc}, "encrypt", []string{txt}); res.Mode != "encrypt" || len(res.Files) != 2 {
		t.Fatalf("adding to it: %+v", res)
	}
}

// A listed file whose content changed is still what it was when it was added, so
// dropping it again can't turn the list around behind the window's back.
func TestAddingAListedFileAgainKeepsTheMode(t *testing.T) {
	asc := encryptTo(t, filepath.Join(t.TempDir(), "message.asc"), "hello", true, newKey(t).Recipient())
	s := &SageService{}
	s.AddPaths(nil, "", []string{asc})
	write(t, asc, "now plain text")
	if res := s.AddPaths([]string{asc}, "decrypt", []string{asc}); res.Mode != "decrypt" || len(res.AgeFiles) != 1 {
		t.Fatalf("%+v", res)
	}
	// Once it has left the list, it is looked at afresh.
	if res := s.AddPaths(nil, "", []string{asc}); res.Mode != "encrypt" || len(res.AgeFiles) != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestWindowCannotEncryptNamedAgeFiles(t *testing.T) {
	if m := (&SageService{}).modeOf([]string{`C:\x.age`}, "encrypt"); m != "decrypt" {
		t.Fatalf("mode %q", m)
	}
}

func TestAskBeforeClosing(t *testing.T) {
	s := &SageService{}
	if s.askBeforeClosing() {
		t.Error("nothing runs: just close")
	}
	s.running = true
	if !s.askBeforeClosing() {
		t.Error("a job runs: ask")
	}
	s.closeAnyway.Store(true)
	if s.askBeforeClosing() {
		t.Error("already answered: close")
	}
}
