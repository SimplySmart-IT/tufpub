package tuf

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"testing"
)

func TestSeveralTargetsSigners(t *testing.T) {
	r, ks := newRepo(t)
	secondPub, second, _ := ed25519.GenerateKey(rand.Reader)
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	zip := func(v string) []Target {
		return []Target{{Path: "pkg_demo/pkg_demo-" + v + ".zip", Data: []byte("zip " + v), Custom: map[string]any{"element": "pkg_demo"}}}
	}
	if _, _, err := r.UpdateTargets(TargetsUpdate{Add: zip("1.0.0"), Days: 180}, ks[Targets]); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SignTargets(second); err == nil {
		t.Fatal("a key the root does not know must not sign along")
	}

	// the further signer is added to the keys of the role, not put in their place
	st, err := r.RotateRoot(RootChange{Add: map[string][]ed25519.PublicKey{Targets: {secondPub}}, Days: 365}, []ed25519.PrivateKey{ks[Root]})
	if err != nil || !st.Complete() {
		t.Fatalf("root with the added key: %+v, %v", st, err)
	}
	if err := r.authorize(Targets, ks[Targets]); err != nil {
		t.Fatal("the first key must stay trusted:", err)
	}

	// either of them publishes alone
	if _, _, err := r.UpdateTargets(TargetsUpdate{Add: zip("1.1.0"), Days: 180}, second); err != nil {
		t.Fatal(err)
	}
	who, err := r.TargetsSigners()
	if err != nil || who.Version != 2 || len(who.Signed) != 1 || len(who.Trusted) != 2 || who.Threshold != 1 {
		t.Fatalf("signed by the second key alone: %+v, %v", who, err)
	}
	change, err := r.TargetsChange()
	if err != nil || len(change.Added) != 1 || change.Added[0] != "pkg_demo/pkg_demo-1.1.0.zip" || len(change.Removed)+len(change.Changed) != 0 {
		t.Fatalf("change of version 2: %+v, %v", change, err)
	}

	// the other one adds a signature; what is signed stays the same
	before, _ := os.ReadFile(r.versioned(Targets, 2))
	who, err = r.SignTargets(ks[Targets])
	if err != nil || who.Version != 2 || len(who.Signed) != 2 {
		t.Fatalf("after signing along: %+v, %v", who, err)
	}
	after, _ := os.ReadFile(r.versioned(Targets, 2))
	if string(before) == string(after) {
		t.Error("the file must carry the second signature")
	}
	if _, err := r.SignTargets(ks[Targets]); err == nil {
		t.Error("the same key must not sign twice")
	}
	if _, err := r.SignTargets(stranger); err == nil {
		t.Error("a stranger must not sign along")
	}
	if _, err := r.SignTargets(ks[Snapshot]); err == nil {
		t.Error("a key of another role must not sign along")
	}
	// the snapshot records the hash of the file, so it is written again
	if _, err := r.WriteSnapshot(ks[Snapshot], 14); err != nil {
		t.Fatal(err)
	}
	if _, err := r.WriteTimestamp(ks[Timestamp], 7); err != nil {
		t.Fatal(err)
	}

	// a signer leaves: that key alone is dropped
	ids, err := r.RoleKeys(Targets)
	if err != nil || len(ids) != 2 {
		t.Fatalf("keys of targets: %q, %v", ids, err)
	}
	_, secondID, _ := LegacyKey(secondPub)
	if _, err := r.RotateRoot(RootChange{Remove: map[string][]string{Targets: {"0000"}}, Days: 365}, []ed25519.PrivateKey{ks[Root]}); err == nil {
		t.Error("an unknown key ID must be refused")
	}
	if _, err := r.RotateRoot(RootChange{Remove: map[string][]string{Targets: ids}, Days: 365}, []ed25519.PrivateKey{ks[Root]}); err == nil {
		t.Error("a role must keep one key")
	}
	if _, err := r.RotateRoot(RootChange{Remove: map[string][]string{Targets: {secondID}}, Days: 365}, []ed25519.PrivateKey{ks[Root]}); err != nil {
		t.Fatal(err)
	}
	if err := r.authorize(Targets, second); err == nil {
		t.Error("the removed key must no longer be trusted")
	}
	if err := r.authorize(Targets, ks[Targets]); err != nil {
		t.Error("the other key stays:", err)
	}
	// a signature of the removed key no longer counts
	if who, err := r.TargetsSigners(); err != nil || len(who.Signed) != 1 || len(who.Trusted) != 1 {
		t.Errorf("after the removal: %+v, %v", who, err)
	}
}
