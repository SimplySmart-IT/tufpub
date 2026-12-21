package tuf

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/secure-systems-lab/go-securesystemslib/cjson"
	"github.com/theupdateframework/go-tuf/v2/metadata"
)

// validRootSignatures counts the signatures on root that verify with a root
// key listed in trust, and returns trust's threshold.
func validRootSignatures(root, trust *metadata.Metadata[metadata.RootType]) (int, int, error) {
	payload, err := cjson.EncodeCanonical(root.Signed)
	if err != nil {
		return 0, 0, err
	}
	role := trust.Signed.Roles[Root]
	trusted := map[string]bool{}
	for _, id := range role.KeyIDs {
		trusted[id] = true
	}
	n := 0
	for _, sig := range root.Signatures {
		key := trust.Signed.Keys[sig.KeyID]
		if !trusted[sig.KeyID] || key == nil {
			continue
		}
		pub, err := hex.DecodeString(key.Value.PublicKey)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			continue
		}
		if ed25519.Verify(pub, payload, sig.Signature) {
			n++
			trusted[sig.KeyID] = false // count each key once
		}
	}
	return n, role.Threshold, nil
}

// RootStatus tells whether the newest root can be published.
type RootStatus struct {
	Version                int64
	Have, Need             int // signatures by the keys of this root version
	PreviousHave, Previous int // signatures by the keys of the previous version (0/0 for version 1)
}

// Complete reports whether both thresholds are met. A client that trusts the
// previous root only accepts the new one if both sets of keys signed it.
func (s RootStatus) Complete() bool {
	return s.Have >= s.Need && s.PreviousHave >= s.Previous
}

// RootStatus inspects the newest root version.
func (r Repo) RootStatus() (RootStatus, error) {
	root, err := r.LoadRoot()
	if err != nil {
		return RootStatus{}, err
	}
	st := RootStatus{Version: root.Signed.Version}
	if st.Have, st.Need, err = validRootSignatures(root, root); err != nil {
		return st, err
	}
	if st.Version > 1 {
		prev, err := metadata.Root().FromFile(r.versioned(Root, st.Version-1))
		if err != nil {
			return st, err
		}
		if st.PreviousHave, st.Previous, err = validRootSignatures(root, prev); err != nil {
			return st, err
		}
	}
	return st, nil
}

// RootChange describes the next root version. Keys replaces the complete key
// set of each role it names; roles it does not name keep their keys.
type RootChange struct {
	Keys          map[string][]ed25519.PublicKey
	Add           map[string][]ed25519.PublicKey // keys added to those a role has, e.g. of a further signer
	Remove        map[string][]string            // IDs of keys a role loses, e.g. of a signer who left
	RootThreshold int                            // 0 keeps the current threshold
	Days          int
}

// RotateRoot writes the next root version, signed by signers. Further
// signatures can be added with SignRoot, for keys held by different people.
func (r Repo) RotateRoot(c RootChange, signers []ed25519.PrivateKey) (RootStatus, error) {
	if _, err := r.Verify(); err != nil {
		return RootStatus{}, fmt.Errorf("the metadata of this repository does not verify, nothing was signed: %w", err)
	}
	if st, err := r.RootStatus(); err != nil {
		return st, err
	} else if !st.Complete() {
		return st, fmt.Errorf("root version %d is not fully signed yet; finish it before starting the next", st.Version)
	}
	root, err := r.LoadRoot()
	if err != nil {
		return RootStatus{}, err
	}
	root.ClearSignatures()
	root.Signed.Version++
	root.Signed.Expires = r.expires(c.Days)
	for _, role := range Roles {
		pubs, ok := c.Keys[role]
		if !ok {
			continue
		}
		if len(pubs) == 0 {
			return RootStatus{}, fmt.Errorf("role %s would be left without keys", role)
		}
		wanted := map[string]bool{}
		for _, pub := range pubs {
			key, id, err := LegacyKey(pub)
			if err != nil {
				return RootStatus{}, err
			}
			wanted[id] = true
			if err := root.Signed.AddKey(key, role); err != nil {
				return RootStatus{}, err
			}
		}
		for _, id := range append([]string(nil), root.Signed.Roles[role].KeyIDs...) {
			if !wanted[id] {
				if err := root.Signed.RevokeKey(id, role); err != nil {
					return RootStatus{}, err
				}
			}
		}
	}
	for _, role := range Roles {
		for _, pub := range c.Add[role] {
			key, _, err := LegacyKey(pub)
			if err != nil {
				return RootStatus{}, err
			}
			if err := root.Signed.AddKey(key, role); err != nil {
				return RootStatus{}, err
			}
		}
	}
	for _, role := range Roles {
		for _, id := range c.Remove[role] {
			known := false
			for _, have := range root.Signed.Roles[role].KeyIDs {
				known = known || have == id
			}
			if !known {
				return RootStatus{}, fmt.Errorf("key %s is not a key of role %s", id[:min(12, len(id))], role)
			}
			if len(root.Signed.Roles[role].KeyIDs) == 1 {
				return RootStatus{}, fmt.Errorf("role %s would be left without keys", role)
			}
			if err := root.Signed.RevokeKey(id, role); err != nil {
				return RootStatus{}, err
			}
		}
	}
	if c.RootThreshold > 0 {
		root.Signed.Roles[Root].Threshold = c.RootThreshold
	}
	if t, n := root.Signed.Roles[Root].Threshold, len(root.Signed.Roles[Root].KeyIDs); t < 1 || t > n {
		return RootStatus{}, fmt.Errorf("root threshold %d does not fit %d root keys", t, n)
	}
	if len(signers) == 0 {
		return RootStatus{}, errors.New("at least one root key must sign the new root")
	}
	for _, priv := range signers {
		if err := r.signRoot(root, priv); err != nil {
			return RootStatus{}, err
		}
	}
	if _, err := write(root, r.metaDir(), fmt.Sprintf("%d.root.json", root.Signed.Version)); err != nil {
		return RootStatus{}, err
	}
	return r.RootStatus()
}

// signRoot signs root with priv if priv is a root key of this or the previous version.
func (r Repo) signRoot(root *metadata.Metadata[metadata.RootType], priv ed25519.PrivateKey) error {
	_, id, err := LegacyKey(priv.Public().(ed25519.PublicKey))
	if err != nil {
		return err
	}
	allowed := false
	for _, k := range root.Signed.Roles[Root].KeyIDs {
		allowed = allowed || k == id
	}
	if !allowed && root.Signed.Version > 1 {
		prev, err := metadata.Root().FromFile(r.versioned(Root, root.Signed.Version-1))
		if err != nil {
			return err
		}
		for _, k := range prev.Signed.Roles[Root].KeyIDs {
			allowed = allowed || k == id
		}
	}
	if !allowed {
		return fmt.Errorf("key %s is not a root key of version %d or its predecessor", id[:12], root.Signed.Version)
	}
	return sign(root, priv)
}

// SignRoot adds one signature to the newest root version without changing it.
func (r Repo) SignRoot(priv ed25519.PrivateKey) (RootStatus, error) {
	if _, err := r.Verify(); err != nil {
		return RootStatus{}, fmt.Errorf("the metadata of this repository does not verify, nothing was signed: %w", err)
	}
	root, err := r.LoadRoot()
	if err != nil {
		return RootStatus{}, err
	}
	if err := r.signRoot(root, priv); err != nil {
		return RootStatus{}, err
	}
	if _, err := write(root, r.metaDir(), fmt.Sprintf("%d.root.json", root.Signed.Version)); err != nil {
		return RootStatus{}, err
	}
	return r.RootStatus()
}

// RoleKeys returns the IDs of the keys the newest root trusts for role.
func (r Repo) RoleKeys(role string) ([]string, error) {
	root, err := r.LoadRoot()
	if err != nil {
		return nil, err
	}
	return append([]string(nil), root.Signed.Roles[role].KeyIDs...), nil
}
