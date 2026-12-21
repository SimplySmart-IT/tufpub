package tuf

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/secure-systems-lab/go-securesystemslib/cjson"
	"github.com/theupdateframework/go-tuf/v2/metadata"
)

// Chain is what Verify found in a repository whose signatures hold.
type Chain struct {
	// RootSHA256 is the sha256 of metadata/1.root.json, the file every other
	// check starts from.
	RootSHA256 string
	// Newest version of each role on disk, 0 if there is none yet.
	Root, Targets, Snapshot, Timestamp int64
	// RootPending: the newest root still lacks signatures (root-sign). The
	// other roles were then checked against the root version before it.
	RootPending bool
	// TargetsPending: the newest targets version carries valid signatures,
	// but fewer than the threshold; further signers have to add theirs.
	TargetsPending bool
	// SnapshotCurrent: the newest snapshot describes the newest targets file
	// as it is on disk. TimestampCurrent: the same for timestamp and snapshot.
	SnapshotCurrent, TimestampCurrent bool
	// Resign names the roles whose newest metadata is signed by keys of an
	// earlier root version only: after their keys were replaced, they have to
	// be signed again before clients accept them.
	Resign []string
}

// Publishable tells whether the repository is complete: every role signed
// and each describing the newest version of the one below it.
func (c Chain) Publishable() bool {
	return c.Timestamp > 0 && !c.RootPending && !c.TargetsPending && len(c.Resign) == 0 && c.SnapshotCurrent && c.TimestampCurrent
}

// Incomplete says in words what Publishable misses, or "".
func (c Chain) Incomplete() string {
	switch {
	case c.RootPending:
		return fmt.Sprintf("root version %d still lacks signatures", c.Root)
	case c.Targets == 0:
		return "there is no targets metadata yet"
	case len(c.Resign) > 0:
		return fmt.Sprintf("%s is signed with keys the newest root no longer trusts: sign it again", c.Resign[0])
	case c.TargetsPending:
		return fmt.Sprintf("targets version %d still lacks signatures", c.Targets)
	case c.Snapshot == 0 || !c.SnapshotCurrent:
		return fmt.Sprintf("the snapshot does not describe targets version %d as it is now: sign the snapshot again", c.Targets)
	case c.Timestamp == 0 || !c.TimestampCurrent:
		return fmt.Sprintf("the timestamp does not describe snapshot version %d: sign the timestamp again", c.Snapshot)
	}
	return ""
}

// ChainError names the metadata file that does not hold and why.
type ChainError struct {
	File   string
	Reason string
}

func (e *ChainError) Error() string { return "metadata/" + e.File + ": " + e.Reason }

func broken(file, format string, args ...any) error {
	return &ChainError{File: file, Reason: fmt.Sprintf(format, args...)}
}

// CheckRoot, if set, is asked whether the root a repository starts from is
// the one its user trusts: dir is the repository, sum the sha256 of its
// metadata/1.root.json. Without it a repository is checked against itself
// only, which somebody who can replace all of its files can satisfy.
var CheckRoot func(dir, sum string) error

// signatures counts the signatures over signed that verify with a key root
// trusts for role, each key once. It refuses a signature of a trusted key
// that does not verify: that file was changed after it was signed.
func signatures(signed any, sigs []metadata.Signature, root *metadata.Metadata[metadata.RootType], role string) (valid, threshold int, err error) {
	payload, err := cjson.EncodeCanonical(signed)
	if err != nil {
		return 0, 0, err
	}
	r := root.Signed.Roles[role]
	if r == nil {
		return 0, 0, fmt.Errorf("the root names no keys for the role %s", role)
	}
	trusted := map[string]bool{}
	for _, id := range r.KeyIDs {
		trusted[id] = true
	}
	seen := map[string]bool{}
	for _, sig := range sigs {
		key := root.Signed.Keys[sig.KeyID]
		if !trusted[sig.KeyID] || key == nil || seen[sig.KeyID] {
			continue
		}
		seen[sig.KeyID] = true
		pub, err := hex.DecodeString(key.Value.PublicKey)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			return 0, 0, fmt.Errorf("key %.12s in the root is not an ed25519 key", sig.KeyID)
		}
		if !ed25519.Verify(pub, payload, sig.Signature) {
			return 0, 0, fmt.Errorf("the signature of key %.12s does not match the content: the file was changed after it was signed", sig.KeyID)
		}
		valid++
	}
	return valid, r.Threshold, nil
}

// checkRootContent refuses a root whose key IDs are not the ones computed
// from the keys, or whose roles name keys it does not hold.
func checkRootContent(root *metadata.Metadata[metadata.RootType]) error {
	for id, key := range root.Signed.Keys {
		pub, err := hex.DecodeString(key.Value.PublicKey)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			return fmt.Errorf("key %.12s is not an ed25519 key", id)
		}
		if _, want, err := LegacyKey(ed25519.PublicKey(pub)); err != nil || want != id {
			return fmt.Errorf("key %.12s is listed under an ID that is not the one of the key", id)
		}
	}
	for _, role := range Roles {
		r := root.Signed.Roles[role]
		if r == nil || r.Threshold < 1 || len(r.KeyIDs) < r.Threshold {
			return fmt.Errorf("the role %s has fewer keys than its threshold", role)
		}
		for _, id := range r.KeyIDs {
			if root.Signed.Keys[id] == nil {
				return fmt.Errorf("the role %s names key %.12s, which the root does not hold", role, id)
			}
		}
	}
	return nil
}

// verifyRoots walks the root versions from 1 to the newest: every version
// has to be signed by its own keys and by the keys of the version before.
// Only the newest may still lack signatures. It returns the newest version
// versions that are complete, oldest first (none if version 1 is pending).
func (r Repo) verifyRoots(c *Chain) ([]*metadata.Metadata[metadata.RootType], error) {
	var err error
	if c.Root, err = r.latest(Root); err != nil {
		return nil, err
	}
	if c.Root == 0 {
		return nil, errors.New("repository has no root metadata; run init first")
	}
	first, err := os.ReadFile(r.versioned(Root, 1))
	if err != nil {
		return nil, broken("1.root.json", "the first root version is missing; without it nothing can be checked")
	}
	sum := sha256.Sum256(first)
	c.RootSHA256 = hex.EncodeToString(sum[:])
	if CheckRoot != nil {
		if err := CheckRoot(r.Dir, c.RootSHA256); err != nil {
			return nil, err
		}
	}
	var roots []*metadata.Metadata[metadata.RootType]
	var trusted *metadata.Metadata[metadata.RootType]
	for v := int64(1); v <= c.Root; v++ {
		file := fmt.Sprintf("%d.root.json", v)
		root, err := metadata.Root().FromFile(r.versioned(Root, v))
		if err != nil {
			return nil, broken(file, "cannot be read: %v", err)
		}
		if root.Signed.Version != v {
			return nil, broken(file, "says it is version %d", root.Signed.Version)
		}
		if err := checkRootContent(root); err != nil {
			return nil, broken(file, "%v", err)
		}
		have, need, err := signatures(root.Signed, root.Signatures, root, Root)
		if err != nil {
			return nil, broken(file, "%v", err)
		}
		complete := have >= need
		if trusted != nil {
			have, need, err := signatures(root.Signed, root.Signatures, trusted, Root)
			if err != nil {
				return nil, broken(file, "%v", err)
			}
			complete = complete && have >= need
		}
		if !complete {
			if v < c.Root {
				return nil, broken(file, "is not signed by enough keys of its own and of the version before, yet a newer root follows")
			}
			c.RootPending = true
			return roots, nil
		}
		trusted = root
		roots = append(roots, root)
	}
	return roots, nil
}

// sameFile tells whether want describes the file at path: length and sha256.
func sameFile(want *metadata.MetaFiles, version int64, path string) bool {
	have, err := metaFile(version, path)
	if err != nil || want == nil || want.Version != version {
		return false
	}
	return want.Length == have.Length && len(want.Hashes["sha256"]) > 0 && bytes.Equal(want.Hashes["sha256"], have.Hashes["sha256"])
}

// Verify checks the metadata of the repository the way a client would, from
// the first root on: the chain of root versions, then targets, snapshot and
// timestamp against the keys of the newest root. It returns an error naming
// the file when a signature is missing or does not match its content, and
// otherwise what it found. States a release passes through on the way are no
// errors: a snapshot or timestamp that is one step behind, or a newest
// version that waits for further signers.
func (r Repo) Verify() (Chain, error) {
	var c Chain
	roots, err := r.verifyRoots(&c)
	if err != nil {
		return c, err
	}
	if c.Targets, err = r.latest(Targets); err != nil {
		return c, err
	}
	if c.Snapshot, err = r.latest(Snapshot); err != nil {
		return c, err
	}
	tsFile := filepath.Join(r.metaDir(), "timestamp.json")
	timestamp, err := metadata.Timestamp().FromFile(tsFile)
	switch {
	case errors.Is(err, os.ErrNotExist):
		timestamp = nil
	case err != nil:
		return c, broken("timestamp.json", "cannot be read: %v", err)
	}
	if len(roots) == 0 {
		if c.Targets > 0 || c.Snapshot > 0 || timestamp != nil {
			return c, broken("1.root.json", "is not signed by enough of its keys, yet other metadata exists")
		}
		return c, nil
	}
	root := roots[len(roots)-1]
	// count returns the valid signatures of a role's metadata under the newest
	// root. Metadata that only an earlier root version accepts is what a key
	// replacement leaves behind until the role signs again: it counts as
	// complete for what is built on it, and is noted in Resign.
	count := func(signed any, sigs []metadata.Signature, role string) (int, int, error) {
		have, need, err := signatures(signed, sigs, root, role)
		if err != nil || have >= need {
			return have, need, err
		}
		for i := len(roots) - 2; i >= 0; i-- {
			if had, needed, err := signatures(signed, sigs, roots[i], role); err == nil && had >= needed {
				c.Resign = append(c.Resign, role)
				return need, need, nil
			}
		}
		return have, need, nil
	}

	if c.Targets > 0 {
		file := fmt.Sprintf("%d.targets.json", c.Targets)
		targets, err := metadata.Targets().FromFile(r.versioned(Targets, c.Targets))
		if err != nil {
			return c, broken(file, "cannot be read: %v", err)
		}
		if targets.Signed.Version != c.Targets {
			return c, broken(file, "says it is version %d", targets.Signed.Version)
		}
		for path := range targets.Signed.Targets {
			if !targetPath.MatchString(path) || path == "metadata" || len(path) > 9 && path[:9] == "metadata/" {
				return c, broken(file, "lists the path %q, which is not allowed", path)
			}
		}
		have, need, err := count(targets.Signed, targets.Signatures, Targets)
		if err != nil {
			return c, broken(file, "%v", err)
		}
		switch {
		case have == 0:
			return c, broken(file, "carries no signature of a key the root trusts for targets")
		case have < need:
			// waiting for further signers is fine if what they add to was complete
			if c.Targets == 1 {
				c.TargetsPending = true
				break
			}
			prevFile := fmt.Sprintf("%d.targets.json", c.Targets-1)
			prev, err := metadata.Targets().FromFile(r.versioned(Targets, c.Targets-1))
			if err != nil {
				return c, broken(prevFile, "cannot be read: %v", err)
			}
			had, _, err := signatures(prev.Signed, prev.Signatures, root, Targets)
			if err != nil {
				return c, broken(prevFile, "%v", err)
			}
			if had < need {
				return c, broken(file, "has %d of %d signatures, and the version before it is not complete either", have, need)
			}
			c.TargetsPending = true
		}
	}

	if c.Snapshot > 0 {
		file := fmt.Sprintf("%d.snapshot.json", c.Snapshot)
		snapshot, err := metadata.Snapshot().FromFile(r.versioned(Snapshot, c.Snapshot))
		if err != nil {
			return c, broken(file, "cannot be read: %v", err)
		}
		if snapshot.Signed.Version != c.Snapshot {
			return c, broken(file, "says it is version %d", snapshot.Signed.Version)
		}
		have, need, err := count(snapshot.Signed, snapshot.Signatures, Snapshot)
		if err != nil {
			return c, broken(file, "%v", err)
		}
		if have < need {
			return c, broken(file, "has %d of %d signatures of keys the root trusts for snapshot", have, need)
		}
		meta := snapshot.Signed.Meta["targets.json"]
		if meta == nil || meta.Version < 1 || meta.Version > c.Targets {
			return c, broken(file, "describes a targets version that does not exist")
		}
		c.SnapshotCurrent = sameFile(meta, c.Targets, r.versioned(Targets, c.Targets))
	}

	if timestamp != nil {
		c.Timestamp = timestamp.Signed.Version
		have, need, err := count(timestamp.Signed, timestamp.Signatures, Timestamp)
		if err != nil {
			return c, broken("timestamp.json", "%v", err)
		}
		if have < need {
			return c, broken("timestamp.json", "has %d of %d signatures of keys the root trusts for timestamp", have, need)
		}
		meta := timestamp.Signed.Meta["snapshot.json"]
		if meta == nil || meta.Version < 1 || meta.Version > c.Snapshot {
			return c, broken("timestamp.json", "describes a snapshot version that does not exist")
		}
		c.TimestampCurrent = sameFile(meta, c.Snapshot, r.versioned(Snapshot, c.Snapshot))
	}
	return c, nil
}

// verified runs Verify before something is signed and refuses what must not
// be built on: metadata that does not hold, and, unless allowed, versions
// that still wait for signatures.
func (r Repo) verified(allowTargetsPending bool) (Chain, error) {
	c, err := r.Verify()
	if err != nil {
		return c, fmt.Errorf("the metadata of this repository does not verify, nothing was signed: %w", err)
	}
	if c.RootPending {
		return c, fmt.Errorf("root version %d still lacks signatures (root-sign); nothing else is signed until it is complete", c.Root)
	}
	if c.TargetsPending && !allowTargetsPending {
		return c, fmt.Errorf("targets version %d still lacks signatures of further signers (cosign); nothing is built on it until it is complete", c.Targets)
	}
	return c, nil
}
