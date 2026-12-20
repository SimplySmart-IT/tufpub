package tuf

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/theupdateframework/go-tuf/v2/metadata"
)

// Attributes are the signed "custom" fields tufpub understands. Targets
// without an element and a version (for example updates.xml) are left alone by
// every retention mode.
type Attributes struct {
	Type     string   `json:"type,omitempty"`
	Element  string   `json:"element,omitempty"`
	Folder   string   `json:"folder,omitempty"`
	Client   string   `json:"client,omitempty"`
	Version  string   `json:"version,omitempty"`
	Joomla   []string `json:"joomla,omitempty"`   // supported Joomla major versions, e.g. ["5","6"]
	Archived bool     `json:"archived,omitempty"` // superseded: downloadable, but not an update

	// The fields below are only used to write updates.xml.
	Name          string   `json:"name,omitempty"`
	Description   string   `json:"description,omitempty"`
	Platform      []string `json:"platform,omitempty"` // supported Joomla version prefixes, e.g. ["4.4","5","6"]
	PHPMinimum    string   `json:"php_minimum,omitempty"`
	InfoURL       string   `json:"infourl,omitempty"`
	Maintainer    string   `json:"maintainer,omitempty"`
	MaintainerURL string   `json:"maintainerurl,omitempty"`

	// Generated marks a file tufpub writes itself (updates.xml). Files added
	// by hand under the same name are never overwritten.
	Generated bool `json:"generated,omitempty"`
}

// Map returns a as the JSON object stored in the "custom" field of a target.
func (a Attributes) Map() map[string]any {
	raw, _ := json.Marshal(a)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

// Retention modes decide what happens to superseded versions of an extension.
const (
	// RetainAll keeps every version as a normal target. Nothing is marked.
	RetainAll = "all"
	// RetainArchive keeps every version, and marks superseded ones with
	// "archived": true in the signed attributes. They stay downloadable and
	// verifiable; a client must not offer or accept them as an update.
	RetainArchive = "archive"
	// RetainPrune removes superseded versions from the metadata. They can no
	// longer be verified, so a client or portal that only serves signed
	// targets stops serving them.
	RetainPrune = "prune"
)

// ValidRetention reports whether mode is one of the retention modes.
func ValidRetention(mode string) bool {
	return mode == RetainAll || mode == RetainArchive || mode == RetainPrune
}

// RetentionResult lists what a retention run changed.
type RetentionResult struct {
	Removed    []string // paths removed from the metadata (prune)
	Archived   []string // paths newly marked as archived (archive)
	Unarchived []string // paths whose archived mark was removed
}

// applyRetention applies mode to targets. A version is current, not
// superseded, if it is
//   - the newest stable version of its extension, or
//   - the newest stable version for one of the Joomla majors it supports, or
//   - a pre-release newer than the newest stable version, and the newest of those.
func applyRetention(targets map[string]*metadata.TargetFiles, mode string) (RetentionResult, error) {
	var res RetentionResult
	if !ValidRetention(mode) {
		return res, fmt.Errorf("unknown retention mode %q (use all, archive or prune)", mode)
	}
	type entry struct {
		path   string
		a      Attributes
		v      Version
		custom map[string]any
	}
	groups := map[string][]entry{}
	for path, tf := range targets {
		if tf.Custom == nil {
			continue
		}
		var a Attributes
		custom := map[string]any{}
		if err := json.Unmarshal(*tf.Custom, &a); err != nil {
			return res, fmt.Errorf("target %q: %w", path, err)
		}
		if err := json.Unmarshal(*tf.Custom, &custom); err != nil {
			return res, fmt.Errorf("target %q: %w", path, err)
		}
		if a.Element == "" || a.Version == "" {
			continue
		}
		v, ok := ParseVersion(a.Version)
		if !ok {
			return res, fmt.Errorf("target %q: version %q is not accepted (see Version)", path, a.Version)
		}
		key := strings.Join([]string{a.Type, a.Folder, a.Element, a.Client}, "\x00")
		groups[key] = append(groups[key], entry{path, a, v, custom})
	}
	for _, entries := range groups {
		sort.Slice(entries, func(i, j int) bool { return entries[i].v.Compare(entries[j].v) > 0 })
		current := map[string]bool{}
		seenMajor := map[string]bool{}
		stableSeen := false
		for i, e := range entries { // newest first
			if e.v.PreRelease() {
				if i == 0 {
					current[e.path] = true // newest of all, ahead of every stable version
				}
				continue
			}
			if !stableSeen {
				stableSeen, current[e.path] = true, true
			}
			for _, major := range e.a.Joomla {
				if !seenMajor[major] {
					seenMajor[major], current[e.path] = true, true
				}
			}
		}
		for _, e := range entries {
			superseded := !current[e.path]
			if superseded && mode == RetainPrune {
				delete(targets, e.path)
				res.Removed = append(res.Removed, e.path)
				continue
			}
			want := superseded && mode == RetainArchive
			if want == e.a.Archived {
				continue
			}
			if want {
				e.custom["archived"] = true
				res.Archived = append(res.Archived, e.path)
			} else {
				delete(e.custom, "archived")
				res.Unarchived = append(res.Unarchived, e.path)
			}
			raw, err := json.Marshal(e.custom)
			if err != nil {
				return res, err
			}
			rm := json.RawMessage(raw)
			targets[e.path].Custom = &rm
		}
	}
	sort.Strings(res.Removed)
	sort.Strings(res.Archived)
	sort.Strings(res.Unarchived)
	return res, nil
}
