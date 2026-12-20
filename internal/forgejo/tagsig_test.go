package forgejo

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

func testPayload(tag string) string {
	return "object " + testCommit + "\ntype commit\ntag " + tag + "\ntagger A Person <person@example.org> 1700000000 +0000\n\nRelease " + tag + "\n"
}

// signTag signs payload the way "git tag -s" does with an SSH key.
func signTag(t *testing.T, signer ssh.Signer, payload, namespace string) string {
	t.Helper()
	digest := sha512.Sum512([]byte(payload))
	blob := append([]byte(sshsigMagic), ssh.Marshal(signedBlob{namespace, nil, "sha512", digest[:]})...)
	sig, err := signer.Sign(rand.Reader, blob)
	if err != nil {
		t.Fatal(err)
	}
	return armorSSHSig(sshsig{1, signer.PublicKey().Marshal(), namespace, nil, "sha512", ssh.Marshal(sig)})
}

func newSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestVerifyTag(t *testing.T) {
	mine, other := newSigner(t), newSigner(t)
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(mine.PublicKey()))) + " releases"
	signers, err := ParseSigners([]string{line})
	if err != nil {
		t.Fatal(err)
	}
	payload := testPayload("2.1.0")
	good := signTag(t, mine, payload, gitNamespace)

	commit, fp, err := VerifyTag(payload, good, signers, "2.1.0")
	if err != nil || commit != testCommit || fp != ssh.FingerprintSHA256(mine.PublicKey()) {
		t.Fatalf("good tag: %q %q %v", commit, fp, err)
	}

	bad := map[string]struct{ payload, sig, tag, want string }{
		"other tag asked":   {payload, good, "2.2.0", "belongs to tag"},
		"payload changed":   {strings.Replace(payload, testCommit, strings.Repeat("f", 40), 1), good, "2.1.0", "does not match"},
		"signature reused":  {testPayload("2.2.0"), good, "2.2.0", "does not match"},
		"unknown key":       {payload, signTag(t, other, payload, gitNamespace), "2.1.0", "not listed in tag_signers"},
		"other namespace":   {payload, signTag(t, mine, payload, "file"), "2.1.0", "not for Git"},
		"not signed":        {payload, "", "2.1.0", "not signed with an SSH key"},
		"OpenPGP":           {payload, "-----BEGIN PGP SIGNATURE-----\nxx\n-----END PGP SIGNATURE-----\n", "2.1.0", "OpenPGP"},
		"tag of a tree":     {strings.Replace(payload, "type commit", "type tree", 1), "", "2.1.0", ""},
		"second tag header": {strings.Replace(payload, "\n\n", "\ntag 9.9.9\n\n", 1), "", "2.1.0", "twice"},
	}
	for name, c := range bad {
		sig := c.sig
		if sig == "" && name != "not signed" {
			sig = signTag(t, mine, c.payload, gitNamespace) // genuinely signed, but not acceptable
		}
		_, _, err := VerifyTag(c.payload, sig, signers, c.tag)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want an error with %q", name, err, c.want)
		}
	}

	if _, err := ParseSigners([]string{"not a key"}); err == nil {
		t.Error("ParseSigners accepted nonsense")
	}
}

// armorSSHSig wraps a signature the way OpenSSH prints it.
func armorSSHSig(sig sshsig) string {
	raw := append([]byte(sshsigMagic), ssh.Marshal(sig)...)
	b64 := base64.StdEncoding.EncodeToString(raw)
	var out strings.Builder
	out.WriteString("-----BEGIN SSH SIGNATURE-----\n")
	for len(b64) > 70 {
		out.WriteString(b64[:70] + "\n")
		b64 = b64[70:]
	}
	out.WriteString(b64 + "\n-----END SSH SIGNATURE-----\n")
	return out.String()
}
