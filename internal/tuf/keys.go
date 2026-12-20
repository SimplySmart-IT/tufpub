package tuf

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
)

// GenerateKey writes <base>.key (private seed, hex, mode 0600) and <base>.pub
// (public key, hex) and returns the legacy key ID.
//
// The private key is stored unencrypted. Keep it in a password manager or on
// an offline medium and pass it to the signing commands on standard input.
func GenerateKey(base string) (string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	for _, f := range []struct {
		name string
		data []byte
		mode os.FileMode
	}{
		{base + ".key", []byte(hex.EncodeToString(priv.Seed()) + "\n"), 0o600},
		{base + ".pub", []byte(hex.EncodeToString(pub) + "\n"), 0o644},
	} {
		out, err := os.OpenFile(f.name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, f.mode)
		if err != nil {
			return "", err
		}
		if _, err := out.Write(f.data); err != nil {
			out.Close()
			return "", err
		}
		if err := out.Close(); err != nil {
			return "", err
		}
	}
	_, id, err := LegacyKey(pub)
	return id, err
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

// ReadPrivateKey reads a hex seed from path, or from stdin when path is "-".
func ReadPrivateKey(path string, stdin io.Reader) (ed25519.PrivateKey, error) {
	in := stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		in = f
	}
	seed, err := readHex(in, ed25519.SeedSize, "private key")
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
