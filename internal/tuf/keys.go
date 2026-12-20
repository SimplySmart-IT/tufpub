package tuf

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
)

// GenerateKey writes <base>.key (private, mode 0600) and <base>.pub (public
// key, hex) and returns the legacy key ID.
//
// With a passphrase the private key is stored encrypted (see EncryptKey).
// A nil passphrase stores the bare hex seed: meant for a key that lives in a
// secret store anyway, such as the timestamp key of a scheduled job.
func GenerateKey(base string, passphrase []byte) (string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	private, err := encodePrivate(priv, passphrase)
	if err != nil {
		return "", err
	}
	if err := writeNew(base+".key", private, 0o600); err != nil {
		return "", err
	}
	if err := writeNew(base+".pub", []byte(hex.EncodeToString(pub)+"\n"), 0o644); err != nil {
		return "", err
	}
	_, id, err := LegacyKey(pub)
	return id, err
}

func encodePrivate(priv ed25519.PrivateKey, passphrase []byte) ([]byte, error) {
	if passphrase == nil {
		return []byte(hex.EncodeToString(priv.Seed()) + "\n"), nil
	}
	return EncryptKey(priv, passphrase)
}

// writeNew creates name and refuses to overwrite an existing file.
func writeNew(name string, data []byte, mode os.FileMode) error {
	out, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := out.Write(data); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// RewriteKey replaces the key file at path with priv under a new passphrase
// (nil: unencrypted). The new content is written next to the file and then
// renamed over it, so an interrupted run leaves the old file intact.
func RewriteKey(path string, priv ed25519.PrivateKey, passphrase []byte) error {
	data, err := encodePrivate(priv, passphrase)
	if err != nil {
		return err
	}
	tmp := path + ".new"
	if err := writeNew(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readHex(r io.Reader, size int, what string) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, 4096))
	if err != nil {
		return nil, err
	}
	data, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(data) != size {
		return nil, fmt.Errorf("%s must be %d bytes in hex", what, size)
	}
	return data, nil
}

// ReadPrivateKey reads a private key from path, or from stdin when path is
// "-". An encrypted key file is opened with the passphrase that ask returns;
// ask is not called for a plain hex seed.
func ReadPrivateKey(path string, stdin io.Reader, ask func() ([]byte, error)) (ed25519.PrivateKey, error) {
	in := stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		in = f
	}
	raw, err := io.ReadAll(io.LimitReader(in, 4096))
	if err != nil {
		return nil, err
	}
	if IsEncryptedKey(raw) {
		if ask == nil {
			return nil, fmt.Errorf("the key is encrypted and no passphrase can be asked")
		}
		passphrase, err := ask()
		if err != nil {
			return nil, err
		}
		return DecryptKey(raw, passphrase)
	}
	seed, err := readHex(bytes.NewReader(raw), ed25519.SeedSize, "private key")
	if err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// ReadPublicKey reads a hex public key from path.
func ReadPublicKey(path string) (ed25519.PublicKey, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	pub, err := readHex(f, ed25519.PublicKeySize, "public key")
	return ed25519.PublicKey(pub), err
}
