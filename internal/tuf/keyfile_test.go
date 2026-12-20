package tuf

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEncryptedKeyFile(t *testing.T) {
	base := filepath.Join(t.TempDir(), "role")
	pass := []byte("correct horse battery")
	if _, err := GenerateKey(base, pass); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(base + ".key")
	if err != nil {
		t.Fatal(err)
	}
	if !IsEncryptedKey(raw) {
		t.Fatal("key file is not encrypted")
	}
	pub, err := ReadPublicKey(base + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	ask := func(p string) func() ([]byte, error) { return func() ([]byte, error) { return []byte(p), nil } }

	priv, err := ReadPrivateKey(base+".key", nil, ask(string(pass)))
	if err != nil {
		t.Fatal(err)
	}
	if !pub.Equal(priv.Public()) {
		t.Fatal("decrypted key does not match the public key")
	}
	// the same file through standard input
	if _, err := ReadPrivateKey("-", bytes.NewReader(raw), ask(string(pass))); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPrivateKey(base+".key", nil, ask("wrong passphrase!")); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("wrong passphrase: got %v", err)
	}
	if _, err := ReadPrivateKey(base+".key", nil, nil); err == nil {
		t.Fatal("encrypted key without a way to ask must fail")
	}

	// a changed header field must not decrypt, even with the right passphrase
	for _, swap := range [][2]string{{`"time": 3`, `"time": 2`}, {`"threads": 4`, `"threads": 2`}} {
		changed := strings.Replace(string(raw), swap[0], swap[1], 1)
		if changed == string(raw) {
			t.Fatalf("field %s not found", swap[0])
		}
		if _, err := DecryptKey([]byte(changed), pass); !errors.Is(err, ErrPassphrase) {
			t.Fatalf("changed %s: got %v", swap[0], err)
		}
	}
	// absurd cost values are refused before any memory is allocated
	huge := strings.Replace(string(raw), `"memory_kib": 65536`, `"memory_kib": 4000000000`, 1)
	if _, err := DecryptKey([]byte(huge), pass); err == nil || errors.Is(err, ErrPassphrase) {
		t.Fatalf("huge memory cost: got %v", err)
	}

	// change the passphrase, then remove it
	if err := RewriteKey(base+".key", priv, []byte("another long passphrase")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPrivateKey(base+".key", nil, ask(string(pass))); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("old passphrase after change: got %v", err)
	}
	again, err := ReadPrivateKey(base+".key", nil, ask("another long passphrase"))
	if err != nil || !again.Equal(priv) {
		t.Fatalf("new passphrase: %v", err)
	}
	if err := RewriteKey(base+".key", priv, nil); err != nil {
		t.Fatal(err)
	}
	plain, err := ReadPrivateKey(base+".key", nil, nil)
	if err != nil || !plain.Equal(priv) {
		t.Fatalf("plain key: %v", err)
	}
}

func TestShortPassphrase(t *testing.T) {
	base := filepath.Join(t.TempDir(), "role")
	if _, err := GenerateKey(base, []byte("short")); err == nil {
		t.Fatal("short passphrase accepted")
	}
	if _, err := os.Stat(base + ".key"); err == nil {
		t.Fatal("key file written despite the error")
	}
}

func TestPassphraseLimits(t *testing.T) {
	dir := t.TempDir()
	r := Repo{Dir: dir}
	cfg, err := r.LoadConfig()
	if err != nil || cfg.MinPassphrase != 12 || cfg.MinMasterPassword != 8 {
		t.Fatalf("defaults: %+v %v", cfg, err)
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "tufpub.json"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"min_passphrase": 20, "min_master_password": 9}`)
	if cfg, err = r.LoadConfig(); err != nil || cfg.MinPassphrase != 20 || cfg.MinMasterPassword != 9 {
		t.Fatalf("set: %+v %v", cfg, err)
	}
	write(`{"min_master_password": 4}`)
	if _, err = r.LoadConfig(); err == nil {
		t.Fatal("a limit below the floor was accepted")
	}
	// characters, not bytes: eight umlauts are eight characters
	if _, err := EncryptKey(ed25519.NewKeyFromSeed(make([]byte, 32)), []byte("ääääääää")); err != nil {
		t.Errorf("8 characters refused: %v", err)
	}
	if _, err := EncryptKey(ed25519.NewKeyFromSeed(make([]byte, 32)), []byte("äääääää")); err == nil {
		t.Error("7 characters accepted")
	}
}

func TestSetConfigStrings(t *testing.T) {
	dir := t.TempDir()
	r := Repo{Dir: dir}
	file := filepath.Join(dir, "tufpub.json")
	before := "{\n  \"base_url\": \"https://updates.example.org\",\n  \"retention\": \"all\",\n  \"expiry_days\": {\"root\": 365, \"timestamp\": 7}\n}\n"
	if err := os.WriteFile(file, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.SetConfigStrings(map[string]string{"server": "https://git.example.org"}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(file)
	want := strings.Replace(before, "7}\n}", "7},\n  \"server\": \"https://git.example.org\"\n}", 1)
	if string(got) != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	// an invalid value leaves the file as it was
	if err := r.SetConfigStrings(map[string]string{"server": "http://plain.example.org"}); err == nil {
		t.Error("a server without https was accepted")
	}
	if again, _ := os.ReadFile(file); string(again) != want {
		t.Errorf("file changed by a refused value:\n%s", again)
	}
	// empty removes; a missing file is created
	if err := r.SetConfigStrings(map[string]string{"server": ""}); err != nil {
		t.Fatal(err)
	}
	if got, _ = os.ReadFile(file); string(got) != before {
		t.Errorf("after removing:\n%s", got)
	}
	fresh := Repo{Dir: t.TempDir()}
	if err := fresh.SetConfigStrings(map[string]string{"base_url": "https://u.example.org"}); err != nil {
		t.Fatal(err)
	}
	if cfg, err := fresh.LoadConfig(); err != nil || cfg.BaseURL != "https://u.example.org" {
		t.Errorf("fresh: %+v %v", cfg, err)
	}
}
