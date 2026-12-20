package tuf

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/theupdateframework/go-tuf/v2/metadata"
)

// Config is the optional file tufpub.json in the repository directory.
type Config struct {
	// ExpiryDays overrides DefaultExpiry per role.
	ExpiryDays Expiry `json:"expiry_days"`
	// Retention is the default retention mode: all, archive or prune.
	Retention string `json:"retention"`
	// BaseURL is the public address the targets are served from, without a
	// trailing slash, e.g. "https://updates.example.org". A target with the
	// path a/b.zip is downloaded from <BaseURL>/a/b.zip. It is needed to
	// write updates.xml.
	BaseURL string `json:"base_url"`
	// TagSigners lists the SSH public keys (authorized_keys format) that may
	// sign the tag of a release. If set, "fetch" refuses any other tag.
	TagSigners []string `json:"tag_signers"`
	// Server is the Forgejo server "fetch" and "publish" download from when
	// -server is not given, e.g. "https://git.example.org".
	Server string `json:"server"`
	// MinPassphrase and MinMasterPassword are the shortest lengths, in
	// characters, accepted when a passphrase for key files or the master
	// password of a new KeePassXC database is chosen. Defaults: 12 and 8;
	// neither can be set below FloorPassphrase. Existing ones are never checked.
	MinPassphrase     int `json:"min_passphrase"`
	MinMasterPassword int `json:"min_master_password"`
}

// LoadConfig reads <Dir>/tufpub.json; a missing file yields the defaults.
func (r Repo) LoadConfig() (Config, error) {
	cfg := Config{ExpiryDays: Expiry{}, Retention: RetainAll, MinPassphrase: MinPassphrase, MinMasterPassword: FloorPassphrase}
	for role, days := range DefaultExpiry {
		cfg.ExpiryDays[role] = days
	}
	data, err := os.ReadFile(filepath.Join(r.Dir, "tufpub.json"))
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	var file Config
	if err := json.Unmarshal(data, &file); err != nil {
		return cfg, err
	}
	for role, days := range file.ExpiryDays {
		if _, ok := DefaultExpiry[role]; !ok || days < 1 {
			return cfg, errors.New("tufpub.json: expiry_days needs a positive number of days for root, targets, snapshot or timestamp")
		}
		cfg.ExpiryDays[role] = days
	}
	if file.BaseURL != "" {
		if !strings.HasPrefix(file.BaseURL, "https://") {
			return cfg, errors.New("tufpub.json: base_url must start with https://")
		}
		cfg.BaseURL = strings.TrimRight(file.BaseURL, "/")
	}
	for name, set := range map[string][2]*int{"min_passphrase": {&file.MinPassphrase, &cfg.MinPassphrase}, "min_master_password": {&file.MinMasterPassword, &cfg.MinMasterPassword}} {
		if *set[0] == 0 {
			continue
		}
		if *set[0] < FloorPassphrase {
			return cfg, fmt.Errorf("tufpub.json: %s cannot be lower than %d", name, FloorPassphrase)
		}
		*set[1] = *set[0]
	}
	cfg.TagSigners = file.TagSigners
	if file.Server != "" && !strings.HasPrefix(file.Server, "https://") {
		return cfg, errors.New("tufpub.json: server must start with https://")
	}
	cfg.Server = file.Server
	if file.Retention != "" {
		if !ValidRetention(file.Retention) {
			return cfg, errors.New("tufpub.json: retention must be all, archive or prune")
		}
		cfg.Retention = file.Retention
	}
	return cfg, nil
}

// RoleStatus is the state of one role's newest metadata.
type RoleStatus struct {
	Role    string
	Version int64
	Expires time.Time
	Targets int // number of targets, for the targets role
}

// Status returns the newest version and expiry of every role that exists.
func (r Repo) Status() ([]RoleStatus, error) {
	var out []RoleStatus
	if root, err := r.LoadRoot(); err != nil {
		return nil, err
	} else {
		out = append(out, RoleStatus{Role: Root, Version: root.Signed.Version, Expires: root.Signed.Expires})
	}
	if v, err := r.latest(Targets); err != nil {
		return nil, err
	} else if v > 0 {
		m, err := metadata.Targets().FromFile(r.versioned(Targets, v))
		if err != nil {
			return nil, err
		}
		out = append(out, RoleStatus{Role: Targets, Version: v, Expires: m.Signed.Expires, Targets: len(m.Signed.Targets)})
	}
	if v, err := r.latest(Snapshot); err != nil {
		return nil, err
	} else if v > 0 {
		m, err := metadata.Snapshot().FromFile(r.versioned(Snapshot, v))
		if err != nil {
			return nil, err
		}
		out = append(out, RoleStatus{Role: Snapshot, Version: v, Expires: m.Signed.Expires})
	}
	if m, err := metadata.Timestamp().FromFile(filepath.Join(r.metaDir(), "timestamp.json")); err == nil {
		out = append(out, RoleStatus{Role: Timestamp, Version: m.Signed.Version, Expires: m.Signed.Expires})
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return out, nil
}

// SetConfigStrings sets string values in <Dir>/tufpub.json and leaves
// everything else in the file as it is, in its order and layout. An empty
// value removes the key. The file is created if it is missing. The result is
// checked with LoadConfig; if it is not valid, the file is left unchanged.
func (r Repo) SetConfigStrings(values map[string]string) error {
	file := filepath.Join(r.Dir, "tufpub.json")
	old, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	type member struct {
		key string
		raw json.RawMessage
	}
	var members []member
	if len(bytes.TrimSpace(old)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(old))
		if t, err := dec.Token(); err != nil || t != json.Delim('{') {
			return errors.New("tufpub.json is not a JSON object")
		}
		for dec.More() {
			t, err := dec.Token()
			if err != nil {
				return err
			}
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return err
			}
			members = append(members, member{t.(string), raw})
		}
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		raw, _ := json.Marshal(values[k])
		at := -1
		for i, m := range members {
			if m.key == k {
				at = i
			}
		}
		switch {
		case values[k] == "" && at >= 0:
			members = append(members[:at], members[at+1:]...)
		case values[k] == "":
		case at >= 0:
			members[at].raw = raw
		default:
			members = append(members, member{k, raw})
		}
	}
	var b bytes.Buffer
	b.WriteString("{\n")
	for i, m := range members {
		key, _ := json.Marshal(m.key)
		b.WriteString("  " + string(key) + ": " + string(m.raw))
		if i < len(members)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("}\n")
	if err := os.WriteFile(file, b.Bytes(), 0o644); err != nil {
		return err
	}
	if _, err := r.LoadConfig(); err != nil {
		// put back what was there
		if old == nil {
			_ = os.Remove(file)
		} else {
			_ = os.WriteFile(file, old, 0o644)
		}
		return err
	}
	return nil
}
