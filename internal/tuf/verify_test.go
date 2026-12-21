package tuf

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// published returns a repository with one release, all roles signed.
func published(t *testing.T) (Repo, keys) {
	t.Helper()
	r, ks := newRepo(t)
	add := []Target{{Path: "demo/pkg_demo/pkg_demo-1.0.0.zip", Data: []byte("zip")}}
	if _, _, err := r.UpdateTargets(TargetsUpdate{Add: add, Days: 180}, ks[Targets]); err != nil {
		t.Fatal(err)
	}
	if _, err := r.WriteSnapshot(ks[Snapshot], 14); err != nil {
		t.Fatal(err)
	}
	if _, err := r.WriteTimestamp(ks[Timestamp], 7); err != nil {
		t.Fatal(err)
	}
	return r, ks
}

// edit replaces old by new in a metadata file, without signing anything.
func edit(t *testing.T, r Repo, name, old, new string) {
	t.Helper()
	file := filepath.Join(r.metaDir(), name)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s does not contain %q", name, old)
	}
	if err := os.WriteFile(file, []byte(strings.Replace(string(data), old, new, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func brokenFile(t *testing.T, err error) string {
	t.Helper()
	var ce *ChainError
	if !errors.As(err, &ce) {
		t.Fatalf("want an error that names a metadata file, got %v", err)
	}
	return ce.File
}

func TestVerifyAcceptsEveryStepOfARelease(t *testing.T) {
	r, ks := newRepo(t)
	c, err := r.Verify()
	if err != nil || c.Root != 1 || c.Publishable() || len(c.RootSHA256) != 64 {
		t.Fatalf("new repository: %+v, %v", c, err)
	}
	if _, _, err := r.UpdateTargets(TargetsUpdate{Add: []Target{{Path: "a/b-1.0.0.zip", Data: []byte("x")}}, Days: 180}, ks[Targets]); err != nil {
		t.Fatal(err)
	}
	if c, err = r.Verify(); err != nil || c.Publishable() || c.Incomplete() == "" {
		t.Fatalf("after targets: %+v, %v", c, err)
	}
	if _, err := r.WriteSnapshot(ks[Snapshot], 14); err != nil {
		t.Fatal(err)
	}
	if c, err = r.Verify(); err != nil || !c.SnapshotCurrent || c.Publishable() {
		t.Fatalf("after snapshot: %+v, %v", c, err)
	}
	if _, err := r.WriteTimestamp(ks[Timestamp], 7); err != nil {
		t.Fatal(err)
	}
	if c, err = r.Verify(); err != nil || !c.Publishable() || c.Incomplete() != "" {
		t.Fatalf("complete: %+v, %v (%s)", c, err, c.Incomplete())
	}
	// the next release leaves snapshot and timestamp one step behind: no error, not publishable
	if _, _, err := r.UpdateTargets(TargetsUpdate{Add: []Target{{Path: "a/b-1.0.1.zip", Data: []byte("y")}}, Days: 180}, ks[Targets]); err != nil {
		t.Fatal(err)
	}
	if c, err = r.Verify(); err != nil || c.SnapshotCurrent || c.Publishable() {
		t.Fatalf("second targets: %+v, %v", c, err)
	}
}

// A target added by hand, without any key: what somebody with write access
// to the repository could do. Nothing may be signed on top of it.
func TestInjectedTargetStopsEverySigner(t *testing.T) {
	r, ks := published(t)
	edit(t, r, "1.targets.json", `"demo/pkg_demo/pkg_demo-1.0.0.zip"`, `"demo/pkg_demo/pkg_demo-9.9.9.zip"`)
	_, err := r.Verify()
	if got := brokenFile(t, err); got != "1.targets.json" {
		t.Errorf("verify blames %s", got)
	}
	if _, _, err := r.UpdateTargets(TargetsUpdate{Add: []Target{{Path: "demo/pkg_demo/pkg_demo-1.0.1.zip", Data: []byte("z")}}, Days: 180}, ks[Targets]); err == nil {
		t.Error("a release was signed on top of a changed targets file")
	}
	if _, err := r.WriteSnapshot(ks[Snapshot], 14); err == nil {
		t.Error("a snapshot was signed over a changed targets file")
	}
	if _, err := r.WriteTimestamp(ks[Timestamp], 7); err == nil {
		t.Error("a timestamp was signed over a changed targets file")
	}
	if _, err := r.SignTargets(ks[Targets]); err == nil {
		t.Error("a signature was added to a changed targets file")
	}
	if v, _ := r.latest(Targets); v != 1 {
		t.Errorf("targets version %d was written", v)
	}
}

func TestVerifyBlamesTheChangedFile(t *testing.T) {
	for _, c := range []struct{ file, old, new string }{
		{"1.snapshot.json", `"version": 1`, `"version": 1 `},
		{"1.snapshot.json", `"length"`, `"lenght"`},
		{"timestamp.json", `"spec_version"`, `"spec_versio"`},
		{"1.root.json", `"consistent_snapshot": true`, `"consistent_snapshot": false`},
	} {
		r, _ := published(t)
		edit(t, r, c.file, c.old, c.new)
		_, err := r.Verify()
		if c.new == `"version": 1 ` {
			// white space is not part of what is signed
			if err != nil {
				t.Errorf("%s with changed white space: %v", c.file, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: %s -> %s was accepted", c.file, c.old, c.new)
		} else if got := brokenFile(t, err); got != c.file {
			t.Errorf("%s changed, verify blames %s", c.file, got)
		}
	}
}

func TestVerifyRefusesMetadataWithoutSignatures(t *testing.T) {
	for _, file := range []string{"1.targets.json", "1.snapshot.json", "timestamp.json"} {
		r, _ := published(t)
		path := filepath.Join(r.metaDir(), file)
		data, _ := os.ReadFile(path)
		i, j := strings.Index(string(data), `"signatures": [`), strings.Index(string(data), `"signed"`)
		if i < 0 || j < i {
			t.Fatalf("%s: layout not as expected", file)
		}
		stripped := string(data[:i]) + `"signatures": [],` + "\n\t" + string(data[j:])
		if err := os.WriteFile(path, []byte(stripped), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Verify(); err == nil {
			t.Errorf("%s without signatures was accepted", file)
		} else if got := brokenFile(t, err); got != file {
			t.Errorf("%s stripped, verify blames %s", file, got)
		}
	}
}

// A whole chain made with other keys verifies in itself. Only the remembered
// hash of the first root tells it apart.
func TestCheckRootSeesAReplacedChain(t *testing.T) {
	r, _ := published(t)
	other, _ := published(t)
	c, err := r.Verify()
	if err != nil {
		t.Fatal(err)
	}
	trusted := c.RootSHA256
	CheckRoot = func(dir, sum string) error {
		if sum != trusted {
			return errors.New("not the trusted root")
		}
		return nil
	}
	defer func() { CheckRoot = nil }()
	if _, err := r.Verify(); err != nil {
		t.Fatalf("the trusted root was refused: %v", err)
	}
	if _, err := other.Verify(); err == nil {
		t.Error("a repository with another first root was accepted")
	}
}

func TestReplacedKeyAsksForANewSignature(t *testing.T) {
	r, ks := published(t)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := r.RotateRoot(RootChange{Keys: map[string][]ed25519.PublicKey{Targets: {pub}}, Days: 365}, []ed25519.PrivateKey{ks[Root]}); err != nil {
		t.Fatal(err)
	}
	c, err := r.Verify()
	if err != nil || c.Publishable() || len(c.Resign) != 1 || c.Resign[0] != Targets {
		t.Fatalf("after replacing the targets key: %+v, %v", c, err)
	}
	if _, _, err := r.UpdateTargets(TargetsUpdate{Add: []Target{{Path: "demo/pkg_demo/pkg_demo-1.0.1.zip", Data: []byte("z")}}, Days: 180}, ks[Targets]); err == nil {
		t.Error("the replaced key could still sign")
	}
	if _, _, err := r.UpdateTargets(TargetsUpdate{Add: []Target{{Path: "demo/pkg_demo/pkg_demo-1.0.1.zip", Data: []byte("z")}}, Days: 180}, priv); err != nil {
		t.Fatalf("the new key could not sign: %v", err)
	}
	if _, err := r.WriteSnapshot(ks[Snapshot], 14); err != nil {
		t.Fatal(err)
	}
	if _, err := r.WriteTimestamp(ks[Timestamp], 7); err != nil {
		t.Fatal(err)
	}
	if c, err = r.Verify(); err != nil || !c.Publishable() {
		t.Fatalf("after signing again: %+v, %v", c, err)
	}
}

func TestVerifyRefusesAGapInTheRootChain(t *testing.T) {
	r, ks := published(t)
	for i := 0; i < 2; i++ {
		if _, err := r.RotateRoot(RootChange{Days: 365}, []ed25519.PrivateKey{ks[Root]}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(r.versioned(Root, 2), r.versioned(Root, 2)+".away"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Verify(); err == nil {
		t.Error("a root chain with a missing version was accepted")
	}
}
