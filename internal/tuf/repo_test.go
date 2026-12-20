package tuf

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/theupdateframework/go-tuf/v2/metadata"
)

type keys map[string]ed25519.PrivateKey

func newRepo(t *testing.T) (Repo, keys) {
	t.Helper()
	r := Repo{Dir: t.TempDir()}
	ks := keys{}
	pubs := map[string][]ed25519.PublicKey{}
	for _, role := range Roles {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		ks[role], pubs[role] = priv, []ed25519.PublicKey{pub}
	}
	if err := r.Init(InitOptions{Keys: pubs, RootThreshold: 1, Expiry: DefaultExpiry}, []ed25519.PrivateKey{ks[Root]}); err != nil {
		t.Fatal(err)
	}
	return r, ks
}

func TestSignatureUsesKeyIDFromRoot(t *testing.T) {
	r, ks := newRepo(t)
	root, err := r.LoadRoot()
	if err != nil {
		t.Fatal(err)
	}
	if !root.Signed.ConsistentSnapshot {
		t.Error("consistent_snapshot must be true for php-tuf")
	}
	want := root.Signed.Roles[Root].KeyIDs[0]
	if got := root.Signatures[0].KeyID; got != want {
		t.Errorf("signature key ID %s, root lists %s", got, want)
	}
	spec, _ := specKeyID(ks[Root].Public().(ed25519.PublicKey))
	if want == spec {
		t.Error("root lists the spec key ID; php-tuf needs the legacy one")
	}
	raw, _ := os.ReadFile(r.versioned(Root, 1))
	if !strings.Contains(string(raw), "keyid_hash_algorithms") {
		t.Error("keys must carry keyid_hash_algorithms")
	}
}

func TestFullCycleAndVersions(t *testing.T) {
	r, ks := newRepo(t)
	add := []Target{{Path: "pkg_demo/pkg_demo-1.0.0.zip", Data: []byte("zip"), Custom: map[string]any{"element": "pkg_demo"}}}
	for want := int64(1); want <= 2; want++ {
		if v, _, err := r.UpdateTargets(TargetsUpdate{Add: add, Days: 180}, ks[Targets]); err != nil || v != want {
			t.Fatalf("targets: version %d, err %v", v, err)
		}
		if v, err := r.WriteSnapshot(ks[Snapshot], 14); err != nil || v != want {
			t.Fatalf("snapshot: version %d, err %v", v, err)
		}
		if v, err := r.WriteTimestamp(ks[Timestamp], 7); err != nil || v != want {
			t.Fatalf("timestamp: version %d, err %v", v, err)
		}
	}
	ts, err := metadata.Timestamp().FromFile(filepath.Join(r.metaDir(), "timestamp.json"))
	if err != nil {
		t.Fatal(err)
	}
	mf := ts.Signed.Meta["snapshot.json"]
	if mf.Version != 2 || mf.Length == 0 || len(mf.Hashes["sha256"]) == 0 {
		t.Errorf("timestamp must carry version, length and sha256 of the snapshot: %+v", mf)
	}
	paths, _ := r.TargetPaths()
	if len(paths) != 1 || paths[0] != add[0].Path {
		t.Errorf("unexpected targets %v", paths)
	}
}

func TestRejects(t *testing.T) {
	r, ks := newRepo(t)
	cases := map[string]func() error{
		"non-ASCII in custom": func() error {
			_, _, err := r.UpdateTargets(TargetsUpdate{Add: []Target{{Path: "a.zip", Data: []byte("x"), Custom: map[string]any{"note": "Größe"}}}, Days: 1}, ks[Targets])
			return err
		},
		"path with ..": func() error {
			_, _, err := r.UpdateTargets(TargetsUpdate{Add: []Target{{Path: "../a.zip", Data: []byte("x")}}, Days: 1}, ks[Targets])
			return err
		},
		"path with umlaut": func() error {
			_, _, err := r.UpdateTargets(TargetsUpdate{Add: []Target{{Path: "ä.zip", Data: []byte("x")}}, Days: 1}, ks[Targets])
			return err
		},
		"wrong key for role": func() error {
			_, _, err := r.UpdateTargets(TargetsUpdate{Add: []Target{{Path: "a.zip", Data: []byte("x")}}, Days: 1}, ks[Snapshot])
			return err
		},
		"remove unknown target": func() error {
			_, _, err := r.UpdateTargets(TargetsUpdate{Remove: []string{"nope.zip"}, Days: 1}, ks[Targets])
			return err
		},
		"version that is not semver": func() error {
			_, _, err := r.UpdateTargets(TargetsUpdate{Add: []Target{{Path: "a.zip", Data: []byte("x"), Custom: map[string]any{"element": "a", "version": "1.2"}}}, Days: 1}, ks[Targets])
			return err
		},
		"snapshot without targets": func() error {
			_, err := r.WriteSnapshot(ks[Snapshot], 1)
			return err
		},
		"second init": func() error {
			return r.Init(InitOptions{}, nil)
		},
	}
	for name, run := range cases {
		if err := run(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if v, _ := r.latest(Targets); v != 0 {
		t.Errorf("a rejected update must not write metadata, found targets version %d", v)
	}
}

func zipTarget(version string, joomla ...string) Target {
	return Target{
		Path: "pkg_demo/pkg_demo-" + version + ".zip", Data: []byte(version),
		Custom: map[string]any{"type": "package", "element": "pkg_demo", "version": version, "joomla": joomla},
	}
}

func archived(t *testing.T, r Repo) string {
	t.Helper()
	v, _ := r.latest(Targets)
	m, err := metadata.Targets().FromFile(r.versioned(Targets, v))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for path, tf := range m.Signed.Targets {
		var attrs Attributes
		if tf.Custom != nil && json.Unmarshal(*tf.Custom, &attrs) == nil && attrs.Archived {
			out = append(out, strings.TrimSuffix(strings.TrimPrefix(path, "pkg_demo/pkg_demo-"), ".zip"))
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func TestRetentionModes(t *testing.T) {
	r, ks := newRepo(t)
	add := []Target{
		zipTarget("1.0.0", "4", "5"), zipTarget("1.9.0", "4", "5"), // 1.9.0 is the last one for Joomla 4
		zipTarget("2.0.0", "5", "6"), zipTarget("2.1.0", "5", "6"), zipTarget("2.10.0", "5", "6"),
		zipTarget("3.0.0.rc1", "6"), // pre-release ahead of the newest stable version
		{Path: "pkg_demo/updates.xml", Data: []byte("<updates/>")},
		{Path: "other/other-1.0.0.zip", Data: []byte("o"), Custom: map[string]any{"type": "plugin", "element": "other", "version": "1.0.0", "note": "kept"}},
	}
	run := func(mode string, add []Target) RetentionResult {
		t.Helper()
		_, res, err := r.UpdateTargets(TargetsUpdate{Add: add, Retention: mode, Days: 1}, ks[Targets])
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	// all: everything stays, nothing is marked
	if res := run(RetainAll, add); len(res.Removed)+len(res.Archived) != 0 || archived(t, r) != "" {
		t.Errorf("all: %+v, archived %q", res, archived(t, r))
	}
	// archive: superseded versions are marked, nothing is removed
	if res := run(RetainArchive, nil); len(res.Removed) != 0 || archived(t, r) != "1.0.0 2.0.0 2.1.0" {
		t.Errorf("archive: %+v, archived %q", res, archived(t, r))
	}
	if paths, _ := r.TargetPaths(); len(paths) != len(add) {
		t.Errorf("archive must keep all %d targets, has %d", len(add), len(paths))
	}
	// back to all: the marks disappear again
	if res := run("", nil); len(res.Unarchived) != 3 || archived(t, r) != "" {
		t.Errorf("back to all: %+v, archived %q", res, archived(t, r))
	}
	// prune: superseded versions leave the metadata
	res := run(RetainPrune, nil)
	if got := strings.Join(res.Removed, " "); got != "pkg_demo/pkg_demo-1.0.0.zip pkg_demo/pkg_demo-2.0.0.zip pkg_demo/pkg_demo-2.1.0.zip" {
		t.Errorf("pruned %q", got)
	}
	left, _ := r.TargetPaths()
	if got := strings.Join(left, " "); got != "other/other-1.0.0.zip pkg_demo/pkg_demo-1.9.0.zip pkg_demo/pkg_demo-2.10.0.zip pkg_demo/pkg_demo-3.0.0.rc1.zip pkg_demo/updates.xml" {
		t.Errorf("left %q", got)
	}
	// a stable 3.0.0 supersedes its release candidate; 2.10.0 stays, it is the newest for Joomla 5
	if res := run(RetainPrune, []Target{zipTarget("3.0.0", "6")}); strings.Join(res.Removed, " ") != "pkg_demo/pkg_demo-3.0.0.rc1.zip" {
		t.Errorf("after 3.0.0: removed %v", res.Removed)
	}
	if _, _, err := r.UpdateTargets(TargetsUpdate{Retention: "sometimes", Days: 1}, ks[Targets]); err == nil {
		t.Error("an unknown mode must be rejected")
	}
}

func TestRootRotationNeedsOldAndNewKeys(t *testing.T) {
	r, ks := newRepo(t)
	newPub, newPriv, _ := ed25519.GenerateKey(rand.Reader)
	tsPub, tsPriv, _ := ed25519.GenerateKey(rand.Reader)
	change := RootChange{Keys: map[string][]ed25519.PublicKey{Root: {newPub}, Timestamp: {tsPub}}, Days: 365}

	st, err := r.RotateRoot(change, []ed25519.PrivateKey{newPriv})
	if err != nil {
		t.Fatal(err)
	}
	if st.Version != 2 || st.Complete() || st.Have != 1 || st.PreviousHave != 0 {
		t.Fatalf("signed by the new key only, status %+v", st)
	}
	if _, err := r.RotateRoot(change, []ed25519.PrivateKey{newPriv}); err == nil {
		t.Error("a new rotation must wait until the current root is complete")
	}
	if _, err := r.SignRoot(ks[Targets]); err == nil {
		t.Error("a non-root key must not sign root")
	}
	if st, err = r.SignRoot(ks[Root]); err != nil || !st.Complete() {
		t.Fatalf("after the old key signed: %+v, %v", st, err)
	}
	if err := r.authorize(Timestamp, ks[Timestamp]); err == nil {
		t.Error("the replaced timestamp key must no longer be trusted")
	}
	if err := r.authorize(Timestamp, tsPriv); err != nil {
		t.Error(err)
	}
	if err := r.authorize(Targets, ks[Targets]); err != nil {
		t.Error("roles that were not named keep their keys:", err)
	}
}

func TestConfigOverridesDefaults(t *testing.T) {
	r, _ := newRepo(t)
	cfg, err := r.LoadConfig()
	if err != nil || cfg.ExpiryDays[Timestamp] != 7 {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}
	os.WriteFile(filepath.Join(r.Dir, "tufpub.json"), []byte(`{"expiry_days":{"timestamp":3}}`), 0o644)
	if cfg, err = r.LoadConfig(); err != nil || cfg.ExpiryDays[Timestamp] != 3 || cfg.ExpiryDays[Root] != 365 {
		t.Fatalf("override: %+v, %v", cfg, err)
	}
	os.WriteFile(filepath.Join(r.Dir, "tufpub.json"), []byte(`{"expiry_days":{"timestamp":0}}`), 0o644)
	if _, err = r.LoadConfig(); err == nil {
		t.Error("zero days must be rejected")
	}
}
