package tuf

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

// keyFormat names the encrypted private key file. It is part of the
// authenticated data, so a file cannot be relabelled as another format.
const keyFormat = "tufpub-key-v1"

// MinPassphrase is the shortest passphrase asked for a new key file, unless
// tufpub.json sets another length (min_passphrase). FloorPassphrase is the
// length no setting can go below; EncryptKey refuses anything shorter.
const (
	MinPassphrase   = 12
	FloorPassphrase = 8
)

// ErrPassphrase is returned when a key file cannot be decrypted: the
// passphrase is wrong, or the file was changed.
var ErrPassphrase = errors.New("wrong passphrase, or the key file was changed")

// Argon2id cost for new key files: 3 passes over 64 MiB. A file stores its
// own cost, so these values can be raised later without breaking old files.
const (
	kdfTime    = 3
	kdfMemory  = 64 * 1024 // KiB
	kdfThreads = 4

	// upper bounds accepted when reading, so a crafted file cannot exhaust memory
	maxKDFTime   = 16
	maxKDFMemory = 1024 * 1024 // KiB
)

// encryptedKey is the JSON document of an encrypted private key file.
type encryptedKey struct {
	Format     string `json:"format"`
	Public     string `json:"public"` // hex; lets a file be matched to its role without the passphrase
	KDF        string `json:"kdf"`
	Time       uint32 `json:"time"`
	Memory     uint32 `json:"memory_kib"`
	Threads    uint8  `json:"threads"`
	Salt       string `json:"salt"`
	Cipher     string `json:"cipher"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// header returns the authenticated data: every field except the ciphertext.
func (k encryptedKey) header() []byte {
	return []byte(fmt.Sprintf("%s|%s|%s|%d|%d|%d|%s|%s|%s",
		k.Format, k.Public, k.KDF, k.Time, k.Memory, k.Threads, k.Salt, k.Cipher, k.Nonce))
}

// EncryptKey returns the content of an encrypted key file for priv.
func EncryptKey(priv ed25519.PrivateKey, passphrase []byte) ([]byte, error) {
	if utf8.RuneCount(passphrase) < FloorPassphrase {
		return nil, fmt.Errorf("the passphrase needs at least %d characters", FloorPassphrase)
	}
	salt := make([]byte, 16)
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	k := encryptedKey{
		Format: keyFormat,
		Public: hex.EncodeToString(priv.Public().(ed25519.PublicKey)),
		KDF:    "argon2id", Time: kdfTime, Memory: kdfMemory, Threads: kdfThreads,
		Salt:   hex.EncodeToString(salt),
		Cipher: "xchacha20poly1305",
		Nonce:  hex.EncodeToString(nonce),
	}
	aead, err := chacha20poly1305.NewX(argon2.IDKey(passphrase, salt, k.Time, k.Memory, k.Threads, chacha20poly1305.KeySize))
	if err != nil {
		return nil, err
	}
	k.Ciphertext = hex.EncodeToString(aead.Seal(nil, nonce, priv.Seed(), k.header()))
	out, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// IsEncryptedKey reports whether data looks like an encrypted key file
// rather than a plain hex seed.
func IsEncryptedKey(data []byte) bool {
	return bytes.HasPrefix(bytes.TrimSpace(data), []byte("{"))
}

// DecryptKey opens the content of an encrypted key file.
func DecryptKey(data, passphrase []byte) (ed25519.PrivateKey, error) {
	var k encryptedKey
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&k); err != nil {
		return nil, fmt.Errorf("not a key file: %w", err)
	}
	if k.Format != keyFormat || k.KDF != "argon2id" || k.Cipher != "xchacha20poly1305" {
		return nil, fmt.Errorf("unsupported key file (format %q, kdf %q, cipher %q)", k.Format, k.KDF, k.Cipher)
	}
	if k.Time < 1 || k.Time > maxKDFTime || k.Memory < 8*uint32(max(k.Threads, 1)) || k.Memory > maxKDFMemory || k.Threads < 1 {
		return nil, fmt.Errorf("key file has unusable key derivation parameters")
	}
	salt, err1 := hex.DecodeString(k.Salt)
	nonce, err2 := hex.DecodeString(k.Nonce)
	ct, err3 := hex.DecodeString(k.Ciphertext)
	if err1 != nil || err2 != nil || err3 != nil || len(salt) < 8 || len(nonce) != chacha20poly1305.NonceSizeX {
		return nil, fmt.Errorf("key file is damaged")
	}
	aead, err := chacha20poly1305.NewX(argon2.IDKey(passphrase, salt, k.Time, k.Memory, k.Threads, chacha20poly1305.KeySize))
	if err != nil {
		return nil, err
	}
	seed, err := aead.Open(nil, nonce, ct, k.header())
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, ErrPassphrase
	}
	priv := ed25519.NewKeyFromSeed(seed)
	if hex.EncodeToString(priv.Public().(ed25519.PublicKey)) != k.Public {
		return nil, fmt.Errorf("key file is damaged: public key does not belong to the private key")
	}
	return priv, nil
}
