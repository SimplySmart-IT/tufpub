package joomla

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"sort"
	"strings"

	"tufpub/internal/tuf"
)

type changelogEntry struct {
	Sections []struct {
		XMLName xml.Name
		Inner   string `xml:",innerxml"`
	} `xml:",any"`
}

func (e changelogEntry) version() string {
	for _, s := range e.Sections {
		if s.XMLName.Local == "version" {
			return strings.TrimSpace(s.Inner)
		}
	}
	return ""
}

// withIdentity returns the entry with <element> and <type> set, in front.
func (e changelogEntry) withIdentity(element, typ string) changelogEntry {
	var out changelogEntry
	for _, name := range []string{"element", "type"} {
		s := e.Sections[0]
		s.XMLName, s.Inner = xml.Name{Local: name}, map[string]string{"element": element, "type": typ}[name]
		out.Sections = append(out.Sections, s)
	}
	for _, s := range e.Sections {
		if s.XMLName.Local != "element" && s.XMLName.Local != "type" {
			out.Sections = append(out.Sections, s)
		}
	}
	return out
}

// text returns the entry as it is written to the file.
func (e changelogEntry) text() string {
	var b strings.Builder
	b.WriteString("\t<changelog>\n")
	for _, s := range e.Sections {
		inner := s.Inner
		if !strings.Contains(inner, "<") {
			inner = strings.TrimSpace(inner)
		}
		b.WriteString("\t\t<" + s.XMLName.Local + ">" + inner + "</" + s.XMLName.Local + ">\n")
	}
	b.WriteString("\t</changelog>\n")
	return b.String()
}

func parseChangelog(data []byte) ([]changelogEntry, error) {
	var doc struct {
		XMLName xml.Name
		Entries []changelogEntry `xml:"changelog"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("changelog.xml: %w", err)
	}
	if doc.XMLName.Local != "changelogs" {
		return nil, fmt.Errorf("changelog.xml: root element is <%s>, expected <changelogs>", doc.XMLName.Local)
	}
	for _, e := range doc.Entries {
		if e.version() == "" {
			return nil, fmt.Errorf("changelog.xml: a <changelog> entry has no <version>")
		}
	}
	return doc.Entries, nil
}

// MergeChangelog adds the entries of incoming to the published changelog
// (existing, may be nil) and returns the new document, newest version first,
// with the versions that were added. The changelog is one continuous
// document: entries of earlier versions stay, whatever the retention mode.
// incoming must describe version release; other versions in it are added
// only if they are not published yet, which allows seeding the history with
// the first release. <element> and <type> of new entries are set from the
// manifest.
func MergeChangelog(existing, incoming []byte, m Manifest) ([]byte, []string, error) {
	var entries []changelogEntry
	var err error
	if existing != nil {
		if entries, err = parseChangelog(existing); err != nil {
			return nil, nil, fmt.Errorf("published %w", err)
		}
	}
	have := map[string]bool{}
	for _, e := range entries {
		have[e.version()] = true
	}
	fresh, err := parseChangelog(incoming)
	if err != nil {
		return nil, nil, err
	}
	var added []string
	found := false
	for _, e := range fresh {
		v := e.version()
		found = found || sameVersion(v, m.Version)
		if have[v] {
			continue
		}
		have[v] = true
		entries = append(entries, e.withIdentity(m.Element, m.Type))
		added = append(added, v)
	}
	if !found {
		return nil, nil, fmt.Errorf("changelog.xml has no entry for version %s", m.Version)
	}
	return writeChangelog(entries), added, nil
}

// RemoveChangelogVersion returns the changelog without the entry of version.
func RemoveChangelogVersion(existing []byte, version string) ([]byte, error) {
	entries, err := parseChangelog(existing)
	if err != nil {
		return nil, err
	}
	kept := entries[:0]
	for _, e := range entries {
		if !sameVersion(e.version(), version) {
			kept = append(kept, e)
		}
	}
	return writeChangelog(kept), nil
}

// ChangelogChange is one difference between the published changelog and an
// edited one.
type ChangelogChange struct {
	Version string
	Kind    string // "adds", "changes" or "removes"
	Old     string // the entry as published, empty for "adds"
	New     string // the entry as it will be published, empty for "removes"
}

// ReviseChangelog replaces the published changelog (existing, may be nil) by
// an edited one and reports what changes, newest version first. Every entry
// gets element and typ. With keepPublished, entries of versions that are
// published already stay as they are and only missing versions are taken
// from edited: that adds older history without touching anything else.
func ReviseChangelog(existing, edited []byte, element, typ string, keepPublished bool) ([]byte, []ChangelogChange, error) {
	var old []changelogEntry
	var err error
	if existing != nil {
		if old, err = parseChangelog(existing); err != nil {
			return nil, nil, fmt.Errorf("published %w", err)
		}
	}
	fresh, err := parseChangelog(edited)
	if err != nil {
		return nil, nil, err
	}
	find := func(list []changelogEntry, v string) *changelogEntry {
		for i := range list {
			if sameVersion(list[i].version(), v) {
				return &list[i]
			}
		}
		return nil
	}
	var result []changelogEntry
	var changes []ChangelogChange
	for i, e := range fresh {
		v := e.version()
		if find(fresh[:i], v) != nil {
			return nil, nil, fmt.Errorf("changelog.xml has two entries for version %s", v)
		}
		e = e.withIdentity(element, typ)
		switch was := find(old, v); {
		case was == nil:
			changes = append(changes, ChangelogChange{Version: v, Kind: "adds", New: e.text()})
		case keepPublished:
			e = *was
		case was.text() != e.text():
			changes = append(changes, ChangelogChange{Version: v, Kind: "changes", Old: was.text(), New: e.text()})
		}
		result = append(result, e)
	}
	for _, was := range old {
		if find(fresh, was.version()) != nil {
			continue
		}
		if keepPublished {
			result = append(result, was)
		} else {
			changes = append(changes, ChangelogChange{Version: was.version(), Kind: "removes", Old: was.text()})
		}
	}
	out := writeChangelog(result)
	sort.SliceStable(changes, func(i, j int) bool {
		a, oka := tuf.ParseVersion(changes[i].Version)
		b, okb := tuf.ParseVersion(changes[j].Version)
		return oka && okb && a.Compare(b) > 0
	})
	return out, changes, nil
}

func sameVersion(a, b string) bool {
	va, oka := tuf.ParseVersion(a)
	vb, okb := tuf.ParseVersion(b)
	if oka && okb {
		return va.Compare(vb) == 0
	}
	return a == b
}

func writeChangelog(entries []changelogEntry) []byte {
	sort.SliceStable(entries, func(i, j int) bool {
		a, oka := tuf.ParseVersion(entries[i].version())
		b, okb := tuf.ParseVersion(entries[j].version())
		if oka != okb {
			return oka // versions in an unknown format go last, in their old order
		}
		return oka && a.Compare(b) > 0
	})
	var b bytes.Buffer
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<changelogs>\n")
	for _, e := range entries {
		b.WriteString(e.text())
	}
	b.WriteString("</changelogs>\n")
	return b.Bytes()
}
