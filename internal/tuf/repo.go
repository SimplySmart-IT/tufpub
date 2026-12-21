// Package tuf writes TUF metadata that Joomla's bundled php-tuf 1.0.3 accepts.
//
// php-tuf differs from the current TUF specification in ways that matter here
// (see docs in the repository root): key IDs are computed over a key object
// that includes "keyid_hash_algorithms", timestamp must carry hashes for
// snapshot.json, metadata without a length is capped at 100 000 bytes, and its
// canonical JSON escapes non-ASCII characters, so metadata must be pure ASCII.
package tuf

import (
	"crypto"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sigstore/sigstore/pkg/signature"
	"github.com/theupdateframework/go-tuf/v2/metadata"
)

// Role names of the four top-level roles.
const (
	Root      = "root"
	Targets   = "targets"
	Snapshot  = "snapshot"
	Timestamp = "timestamp"
)

// Roles lists the top-level roles in the order they are created.
var Roles = []string{Root, Targets, Snapshot, Timestamp}

// Expiry holds the lifetime of each role's metadata in days.
type Expiry map[string]int

// DefaultExpiry is used when a command gives no explicit lifetime.
var DefaultExpiry = Expiry{Root: 365, Targets: 180, Snapshot: 14, Timestamp: 7}

// Repo is a TUF repository on disk: <Dir>/metadata holds the metadata files.
type Repo struct {
	Dir string
	// Now returns the current time; tests replace it.
	Now func() time.Time
}

var targetPath = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)*$`)

func (r Repo) metaDir() string { return filepath.Join(r.Dir, "metadata") }

func (r Repo) expires(days int) time.Time {
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	// php-tuf only accepts whole seconds.
	return now().UTC().Truncate(time.Second).AddDate(0, 0, days)
}

// LegacyKey returns the TUF key object for pub in the form php-tuf expects,
// and the key ID computed over that form.
func LegacyKey(pub ed25519.PublicKey) (*metadata.Key, string, error) {
	key, err := metadata.KeyFromPublicKey(pub)
	if err != nil {
		return nil, "", err
	}
	key.UnrecognizedFields = map[string]any{"keyid_hash_algorithms": []string{"sha256", "sha512"}}
	id, err := key.ID()
	return key, id, err
}

// specKeyID is the key ID go-tuf writes into a signature.
func specKeyID(pub ed25519.PublicKey) (string, error) {
	key, err := metadata.KeyFromPublicKey(pub)
	if err != nil {
		return "", err
	}
	return key.ID()
}

// sign signs meta and rewrites the signature's key ID to the legacy form.
func sign[T metadata.Roles](meta *metadata.Metadata[T], priv ed25519.PrivateKey) error {
	pub := priv.Public().(ed25519.PublicKey)
	_, legacy, err := LegacyKey(pub)
	if err != nil {
		return err
	}
	spec, err := specKeyID(pub)
	if err != nil {
		return err
	}
	signer, err := signature.LoadSigner(priv, crypto.Hash(0))
	if err != nil {
		return err
	}
	if _, err := meta.Sign(signer); err != nil {
		return err
	}
	for i := range meta.Signatures {
		if meta.Signatures[i].KeyID == spec {
			meta.Signatures[i].KeyID = legacy
		}
	}
	return nil
}

// write stores meta as <dir>/<name> after checking it is pure ASCII.
func write[T metadata.Roles](meta *metadata.Metadata[T], dir, name string) ([]byte, error) {
	data, err := meta.ToBytes(true)
	if err != nil {
		return nil, err
	}
	for i, b := range data {
		if b >= 0x80 {
			return nil, fmt.Errorf("%s contains a non-ASCII byte at offset %d; php-tuf would reject every signature over it", name, i)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return data, os.WriteFile(filepath.Join(dir, name), data, 0o644)
}

// latest returns the highest version of role present on disk, or 0.
func (r Repo) latest(role string) (int64, error) {
	entries, err := os.ReadDir(r.metaDir())
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var max int64
	suffix := "." + role + ".json"
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), suffix) {
			continue
		}
		v, err := strconv.ParseInt(strings.TrimSuffix(e.Name(), suffix), 10, 64)
		if err == nil && v > max {
			max = v
		}
	}
	return max, nil
}

func (r Repo) versioned(role string, v int64) string {
	return filepath.Join(r.metaDir(), fmt.Sprintf("%d.%s.json", v, role))
}

// LoadRoot returns the newest root metadata.
func (r Repo) LoadRoot() (*metadata.Metadata[metadata.RootType], error) {
	v, err := r.latest(Root)
	if err != nil {
		return nil, err
	}
	if v == 0 {
		return nil, errors.New("repository has no root metadata; run init first")
	}
	return metadata.Root().FromFile(r.versioned(Root, v))
}

// authorize checks that priv is a key the newest root trusts for role.
func (r Repo) authorize(role string, priv ed25519.PrivateKey) error {
	root, err := r.LoadRoot()
	if err != nil {
		return err
	}
	_, id, err := LegacyKey(priv.Public().(ed25519.PublicKey))
	if err != nil {
		return err
	}
	for _, k := range root.Signed.Roles[role].KeyIDs {
		if k == id {
			return nil
		}
	}
	return fmt.Errorf("key %s is not trusted for role %s in root version %d", id[:12], role, root.Signed.Version)
}

// InitOptions describes a new repository.
type InitOptions struct {
	Keys          map[string][]ed25519.PublicKey // public keys per role
	RootThreshold int
	Expiry        Expiry
}

// Init writes root version 1, signed by signers.
func (r Repo) Init(o InitOptions, signers []ed25519.PrivateKey) error {
	if v, err := r.latest(Root); err != nil {
		return err
	} else if v != 0 {
		return errors.New("repository already has root metadata")
	}
	root := metadata.Root(r.expires(o.Expiry[Root]))
	root.Signed.ConsistentSnapshot = true // php-tuf requires consistent snapshots
	for _, role := range Roles {
		if len(o.Keys[role]) == 0 {
			return fmt.Errorf("no key given for role %s", role)
		}
		for _, pub := range o.Keys[role] {
			key, _, err := LegacyKey(pub)
			if err != nil {
				return err
			}
			if err := root.Signed.AddKey(key, role); err != nil {
				return err
			}
		}
	}
	if o.RootThreshold < 1 || o.RootThreshold > len(o.Keys[Root]) {
		return fmt.Errorf("root threshold %d does not fit %d root keys", o.RootThreshold, len(o.Keys[Root]))
	}
	root.Signed.Roles[Root].Threshold = o.RootThreshold
	if len(signers) < o.RootThreshold {
		return fmt.Errorf("need %d root signatures, got %d", o.RootThreshold, len(signers))
	}
	for _, priv := range signers {
		if err := sign(root, priv); err != nil {
			return err
		}
	}
	_, err := write(root, r.metaDir(), "1.root.json")
	return err
}

// Target is one file to add to targets metadata.
type Target struct {
	Path   string         // path below the repository's target base
	Data   []byte         // file content, hashed here
	Custom map[string]any // signed attributes of the target
}

// TargetsUpdate describes one new targets version.
type TargetsUpdate struct {
	Add       []Target
	Remove    []string
	Retention string // RetainAll, RetainArchive or RetainPrune; "" means RetainAll
	Days      int    // lifetime of the new metadata
	// Derive, if set, is called with the targets as they will be signed
	// (after Add, Remove and retention). The targets it returns, such as a
	// regenerated updates.xml, are added to the same targets version.
	Derive func([]TargetInfo) ([]Target, error)
}

// TargetInfo describes one target of the targets metadata.
type TargetInfo struct {
	Path       string
	Length     int64
	SHA256     string
	SHA512     string
	Attributes Attributes // zero value if the target has no signed attributes
}

func targetInfos(targets map[string]*metadata.TargetFiles) ([]TargetInfo, error) {
	out := make([]TargetInfo, 0, len(targets))
	for path, tf := range targets {
		info := TargetInfo{Path: path, Length: tf.Length,
			SHA256: hex.EncodeToString(tf.Hashes["sha256"]), SHA512: hex.EncodeToString(tf.Hashes["sha512"])}
		if tf.Custom != nil {
			if err := json.Unmarshal(*tf.Custom, &info.Attributes); err != nil {
				return nil, fmt.Errorf("target %q: %w", path, err)
			}
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// TargetInfos lists the targets of the newest targets metadata, sorted by path.
func (r Repo) TargetInfos() ([]TargetInfo, error) {
	v, err := r.latest(Targets)
	if err != nil || v == 0 {
		return nil, err
	}
	targets, err := metadata.Targets().FromFile(r.versioned(Targets, v))
	if err != nil {
		return nil, err
	}
	return targetInfos(targets.Signed.Targets)
}

func addTarget(targets map[string]*metadata.TargetFiles, t Target) error {
	if !targetPath.MatchString(t.Path) {
		return fmt.Errorf("target path %q: only A-Z a-z 0-9 . _ - and / between segments are allowed", t.Path)
	}
	if t.Path == "metadata" || strings.HasPrefix(t.Path, "metadata/") {
		return fmt.Errorf("target path %q: metadata/ is reserved for the TUF metadata on the update host", t.Path)
	}
	tf, err := metadata.TargetFile().FromBytes(t.Path, t.Data, "sha256", "sha512")
	if err != nil {
		return err
	}
	if t.Custom != nil {
		if v, ok := t.Custom["version"]; ok {
			if s, _ := v.(string); !validVersion(s) {
				return fmt.Errorf("target %q: version %v is not accepted; use MAJOR.MINOR.PATCH, optionally with -alpha, -beta or -rc and a number", t.Path, v)
			}
		}
		raw, err := json.Marshal(t.Custom)
		if err != nil {
			return err
		}
		rm := json.RawMessage(raw)
		tf.Custom = &rm
	}
	targets[t.Path] = tf
	return nil
}

// UpdateTargets applies u and writes the next targets version. It returns the
// new version and what the retention mode changed.
func (r Repo) UpdateTargets(u TargetsUpdate, priv ed25519.PrivateKey) (int64, RetentionResult, error) {
	var none RetentionResult
	if _, err := r.verified(false); err != nil {
		return 0, none, err
	}
	if err := r.authorize(Targets, priv); err != nil {
		return 0, none, err
	}
	v, err := r.latest(Targets)
	if err != nil {
		return 0, none, err
	}
	targets := metadata.Targets(r.expires(u.Days))
	if v > 0 {
		if targets, err = metadata.Targets().FromFile(r.versioned(Targets, v)); err != nil {
			return 0, none, err
		}
		targets.ClearSignatures()
		targets.Signed.Expires = r.expires(u.Days)
	}
	targets.Signed.Version = v + 1
	for _, p := range u.Remove {
		if _, ok := targets.Signed.Targets[p]; !ok {
			return 0, none, fmt.Errorf("cannot remove %q: not a target", p)
		}
		delete(targets.Signed.Targets, p)
	}
	for _, t := range u.Add {
		if err := addTarget(targets.Signed.Targets, t); err != nil {
			return 0, none, err
		}
	}
	mode := u.Retention
	if mode == "" {
		mode = RetainAll
	}
	result, err := applyRetention(targets.Signed.Targets, mode)
	if err != nil {
		return 0, none, err
	}
	if u.Derive != nil {
		infos, err := targetInfos(targets.Signed.Targets)
		if err != nil {
			return 0, none, err
		}
		derived, err := u.Derive(infos)
		if err != nil {
			return 0, none, err
		}
		for _, t := range derived {
			if err := addTarget(targets.Signed.Targets, t); err != nil {
				return 0, none, err
			}
		}
	}
	if err := sign(targets, priv); err != nil {
		return 0, none, err
	}
	_, err = write(targets, r.metaDir(), fmt.Sprintf("%d.targets.json", v+1))
	return v + 1, result, err
}

// TargetPaths lists the paths in the newest targets metadata.
func (r Repo) TargetPaths() ([]string, error) {
	v, err := r.latest(Targets)
	if err != nil || v == 0 {
		return nil, err
	}
	targets, err := metadata.Targets().FromFile(r.versioned(Targets, v))
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(targets.Signed.Targets))
	for p := range targets.Signed.Targets {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths, nil
}

// metaFile describes a metadata file with version, length and sha256.
// php-tuf needs the hashes in timestamp and the length to lift its 100 kB cap.
func metaFile(version int64, path string) (*metadata.MetaFiles, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	tf, err := metadata.TargetFile().FromBytes("x", data, "sha256")
	if err != nil {
		return nil, err
	}
	mf := metadata.MetaFile(version)
	mf.Length, mf.Hashes = tf.Length, tf.Hashes
	return mf, nil
}

// WriteSnapshot writes the next snapshot version for the newest targets.
func (r Repo) WriteSnapshot(priv ed25519.PrivateKey, days int) (int64, error) {
	if _, err := r.verified(false); err != nil {
		return 0, err
	}
	if err := r.authorize(Snapshot, priv); err != nil {
		return 0, err
	}
	tv, err := r.latest(Targets)
	if err != nil {
		return 0, err
	}
	if tv == 0 {
		return 0, errors.New("no targets metadata to snapshot")
	}
	v, err := r.latest(Snapshot)
	if err != nil {
		return 0, err
	}
	snapshot := metadata.Snapshot(r.expires(days))
	snapshot.Signed.Version = v + 1
	if snapshot.Signed.Meta["targets.json"], err = metaFile(tv, r.versioned(Targets, tv)); err != nil {
		return 0, err
	}
	if err := sign(snapshot, priv); err != nil {
		return 0, err
	}
	_, err = write(snapshot, r.metaDir(), fmt.Sprintf("%d.snapshot.json", v+1))
	return v + 1, err
}

// WriteTimestamp writes timestamp.json for the newest snapshot. Its version
// always increases, also when only the expiry is refreshed.
func (r Repo) WriteTimestamp(priv ed25519.PrivateKey, days int) (int64, error) {
	if _, err := r.verified(false); err != nil {
		return 0, err
	}
	if err := r.authorize(Timestamp, priv); err != nil {
		return 0, err
	}
	sv, err := r.latest(Snapshot)
	if err != nil {
		return 0, err
	}
	if sv == 0 {
		return 0, errors.New("no snapshot metadata to timestamp")
	}
	var v int64
	path := filepath.Join(r.metaDir(), "timestamp.json")
	if old, err := metadata.Timestamp().FromFile(path); err == nil {
		v = old.Signed.Version
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	timestamp := metadata.Timestamp(r.expires(days))
	timestamp.Signed.Version = v + 1
	if timestamp.Signed.Meta["snapshot.json"], err = metaFile(sv, r.versioned(Snapshot, sv)); err != nil {
		return 0, err
	}
	if err := sign(timestamp, priv); err != nil {
		return 0, err
	}
	_, err = write(timestamp, r.metaDir(), "timestamp.json")
	return v + 1, err
}
