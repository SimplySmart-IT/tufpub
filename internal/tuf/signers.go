package tuf

import (
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"sort"

	"github.com/secure-systems-lab/go-securesystemslib/cjson"
	"github.com/theupdateframework/go-tuf/v2/metadata"
)

// TargetsSigners tells who signed the newest targets version.
type TargetsSigners struct {
	Version   int64
	Signed    []string // IDs of the trusted keys with a valid signature
	Trusted   []string // IDs of all keys the newest root trusts for targets
	Threshold int
}

// TargetsSigners inspects the signatures of the newest targets version
// against the keys of the newest root.
func (r Repo) TargetsSigners() (TargetsSigners, error) {
	var out TargetsSigners
	root, err := r.LoadRoot()
	if err != nil {
		return out, err
	}
	if out.Version, err = r.latest(Targets); err != nil || out.Version == 0 {
		return out, err
	}
	targets, err := metadata.Targets().FromFile(r.versioned(Targets, out.Version))
	if err != nil {
		return out, err
	}
	payload, err := cjson.EncodeCanonical(targets.Signed)
	if err != nil {
		return out, err
	}
	role := root.Signed.Roles[Targets]
	out.Threshold = role.Threshold
	out.Trusted = append(out.Trusted, role.KeyIDs...)
	sort.Strings(out.Trusted)
	trusted := map[string]bool{}
	for _, id := range role.KeyIDs {
		trusted[id] = true
	}
	for _, sig := range targets.Signatures {
		key := root.Signed.Keys[sig.KeyID]
		if !trusted[sig.KeyID] || key == nil {
			continue
		}
		pub, err := hex.DecodeString(key.Value.PublicKey)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			continue
		}
		if ed25519.Verify(pub, payload, sig.Signature) {
			out.Signed = append(out.Signed, sig.KeyID)
			trusted[sig.KeyID] = false // count each key once
		}
	}
	sort.Strings(out.Signed)
	return out, nil
}

// SignTargets adds the signature of one more targets key to the newest
// targets version without changing what is signed. The file changes, so the
// snapshot, which records its hash, has to be written again afterwards.
func (r Repo) SignTargets(priv ed25519.PrivateKey) (TargetsSigners, error) {
	if _, err := r.verified(true); err != nil {
		return TargetsSigners{}, err
	}
	if err := r.authorize(Targets, priv); err != nil {
		return TargetsSigners{}, err
	}
	before, err := r.TargetsSigners()
	if err != nil {
		return before, err
	}
	if before.Version == 0 {
		return before, fmt.Errorf("there is no targets metadata to sign yet")
	}
	if len(before.Signed) < before.Threshold {
		return before, fmt.Errorf("targets version %d carries no valid signature of a trusted key; it has to be published again, not signed along", before.Version)
	}
	_, id, err := LegacyKey(priv.Public().(ed25519.PublicKey))
	if err != nil {
		return before, err
	}
	for _, have := range before.Signed {
		if have == id {
			return before, fmt.Errorf("key %s has signed targets version %d already", id[:12], before.Version)
		}
	}
	targets, err := metadata.Targets().FromFile(r.versioned(Targets, before.Version))
	if err != nil {
		return before, err
	}
	// drop what does not count: signatures of keys that are no longer trusted, or broken ones
	valid := map[string]bool{}
	for _, have := range before.Signed {
		valid[have] = true
	}
	kept := targets.Signatures[:0]
	for _, sig := range targets.Signatures {
		if valid[sig.KeyID] {
			kept = append(kept, sig)
			valid[sig.KeyID] = false
		}
	}
	targets.Signatures = kept
	if err := sign(targets, priv); err != nil {
		return before, err
	}
	if _, err := write(targets, r.metaDir(), fmt.Sprintf("%d.targets.json", before.Version)); err != nil {
		return before, err
	}
	return r.TargetsSigners()
}

// TargetsChange lists how the newest targets version differs from the one
// before it: what a further signer puts a name to.
type TargetsChange struct {
	Version                 int64
	Added, Removed, Changed []string
}

// TargetsChange compares the newest targets version with its predecessor.
func (r Repo) TargetsChange() (TargetsChange, error) {
	var out TargetsChange
	var err error
	if out.Version, err = r.latest(Targets); err != nil || out.Version == 0 {
		return out, err
	}
	load := func(v int64) (map[string]string, error) {
		m, err := metadata.Targets().FromFile(r.versioned(Targets, v))
		if err != nil {
			return nil, err
		}
		infos, err := targetInfos(m.Signed.Targets)
		if err != nil {
			return nil, err
		}
		sums := map[string]string{}
		for _, in := range infos {
			sums[in.Path] = in.SHA256
		}
		return sums, nil
	}
	now, err := load(out.Version)
	if err != nil {
		return out, err
	}
	old := map[string]string{}
	if out.Version > 1 {
		if old, err = load(out.Version - 1); err != nil {
			return out, err
		}
	}
	for p, sum := range now {
		switch before, ok := old[p]; {
		case !ok:
			out.Added = append(out.Added, p)
		case before != sum:
			out.Changed = append(out.Changed, p)
		}
	}
	for p := range old {
		if _, ok := now[p]; !ok {
			out.Removed = append(out.Removed, p)
		}
	}
	sort.Strings(out.Added)
	sort.Strings(out.Changed)
	sort.Strings(out.Removed)
	return out, nil
}
