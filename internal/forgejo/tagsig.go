package forgejo

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/pem"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/crypto/ssh"
)

// sshsigMagic starts every SSH signature (PROTOCOL.sshsig of OpenSSH).
const sshsigMagic = "SSHSIG"

// gitNamespace is the namespace Git uses for signed tags and commits.
const gitNamespace = "git"

var commitID = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// sshsig is the body of an SSH signature after the magic.
type sshsig struct {
	Version   uint32
	PublicKey []byte
	Namespace string
	Reserved  []byte
	Hash      string
	Signature []byte
}

// signedBlob is what the key signs.
type signedBlob struct {
	Namespace string
	Reserved  []byte
	Hash      string
	Digest    []byte
}

// ParseSigners reads public keys in the format of authorized_keys
// ("ssh-ed25519 AAAA... comment"), one per entry.
func ParseSigners(lines []string) ([]ssh.PublicKey, error) {
	var keys []ssh.PublicKey
	for _, line := range lines {
		key, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil || len(bytes.TrimSpace(rest)) > 0 {
			return nil, fmt.Errorf("tag_signers: %q is not one SSH public key", line)
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// VerifyTag checks the SSH signature of an annotated tag. payload is the tag
// object without its signature, signature the armored SSH signature. The
// signature must come from one of signers, and the payload must name tag.
// It returns the commit the tag points to and the fingerprint of the key.
//
// This proves that a holder of one of the keys created this tag for this
// commit. It does not prove anything about the files of the release: those
// are built and uploaded after the tag.
func VerifyTag(payload, signature string, signers []ssh.PublicKey, tag string) (commit, fingerprint string, err error) {
	if strings.Contains(signature, "BEGIN PGP") {
		return "", "", fmt.Errorf("the tag has an OpenPGP signature; only SSH signatures are checked")
	}
	block, _ := pem.Decode([]byte(signature))
	if block == nil || block.Type != "SSH SIGNATURE" {
		return "", "", fmt.Errorf("the tag is not signed with an SSH key")
	}
	if !bytes.HasPrefix(block.Bytes, []byte(sshsigMagic)) {
		return "", "", fmt.Errorf("the tag signature is damaged")
	}
	var sig sshsig
	if err := ssh.Unmarshal(block.Bytes[len(sshsigMagic):], &sig); err != nil || sig.Version != 1 {
		return "", "", fmt.Errorf("the tag signature is damaged or of an unknown version")
	}
	if sig.Namespace != gitNamespace {
		return "", "", fmt.Errorf("the signature was made for %q, not for Git", sig.Namespace)
	}
	var signer ssh.PublicKey
	for _, k := range signers {
		if bytes.Equal(k.Marshal(), sig.PublicKey) {
			signer = k
		}
	}
	if signer == nil {
		fp := "unreadable key"
		if k, err := ssh.ParsePublicKey(sig.PublicKey); err == nil {
			fp = ssh.FingerprintSHA256(k)
		}
		return "", "", fmt.Errorf("the tag is signed by %s, which is not listed in tag_signers", fp)
	}
	var digest []byte
	switch sig.Hash {
	case "sha256":
		d := sha256.Sum256([]byte(payload))
		digest = d[:]
	case "sha512":
		d := sha512.Sum512([]byte(payload))
		digest = d[:]
	default:
		return "", "", fmt.Errorf("the tag signature uses the unknown hash %q", sig.Hash)
	}
	var inner ssh.Signature
	if err := ssh.Unmarshal(sig.Signature, &inner); err != nil {
		return "", "", fmt.Errorf("the tag signature is damaged")
	}
	if inner.Format == ssh.KeyAlgoRSA {
		return "", "", fmt.Errorf("the tag signature uses RSA with SHA-1, which is not accepted")
	}
	blob := append([]byte(sshsigMagic), ssh.Marshal(signedBlob{sig.Namespace, sig.Reserved, sig.Hash, digest})...)
	if err := signer.Verify(blob, &inner); err != nil {
		return "", "", fmt.Errorf("the tag signature does not match the tag: %w", err)
	}

	// The signature is genuine; now read what was signed.
	head, _, _ := strings.Cut(payload, "\n\n")
	fields := map[string]string{}
	for _, line := range strings.Split(head, "\n") {
		name, value, _ := strings.Cut(line, " ")
		if _, twice := fields[name]; twice {
			return "", "", fmt.Errorf("the signed tag names %q twice", name)
		}
		fields[name] = value
	}
	switch {
	case fields["tag"] != tag:
		return "", "", fmt.Errorf("the signature belongs to tag %q, not to %q", fields["tag"], tag)
	case fields["type"] != "commit" || !commitID.MatchString(fields["object"]):
		return "", "", fmt.Errorf("the signed tag does not point to a commit")
	}
	return fields["object"], ssh.FingerprintSHA256(signer), nil
}
