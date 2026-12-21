package joomla

import (
	"fmt"
	"path"
	"strings"

	"github.com/SimplySmart-IT/tufpub/internal/tuf"
)

// Plan is a checked release, ready to be shown and signed.
type Plan struct {
	Manifest   Manifest
	Settings   Settings
	Path       string          // target path of the archive
	Attributes tuf.Attributes  // signed attributes of the archive
	Files      []string        // files in the archive
	Previous   *tuf.TargetInfo // newest version published so far, if any
	Warnings   []string
}

// NewPlan checks an archive and its package.json against the targets that
// are already published. It refuses anything that would change a published
// version or mix two extensions in one directory.
func NewPlan(archive, packageJSON []byte, existing []tuf.TargetInfo) (Plan, error) {
	var p Plan
	var err error
	if p.Manifest, p.Files, err = ReadManifest(archive); err != nil {
		return p, err
	}
	var pkgVersion string
	if p.Settings, pkgVersion, err = ReadSettings(packageJSON); err != nil {
		return p, err
	}
	m := p.Manifest
	v, ok := tuf.ParseVersion(m.Version)
	if !ok {
		return p, fmt.Errorf("manifest version %q is not accepted; use MAJOR.MINOR.PATCH, optionally with -alpha, -beta or -rc and a number", m.Version)
	}
	if pkgVersion != "" {
		if pv, ok := tuf.ParseVersion(pkgVersion); !ok || pv.Compare(v) != 0 {
			return p, fmt.Errorf("package.json says version %q, the manifest in the archive says %q", pkgVersion, m.Version)
		}
	}
	p.Path = p.Settings.Path + "/" + m.PackageName() + "-" + m.Version + ".zip"
	p.Attributes = Attributes(m, p.Settings)

	var newest tuf.Version
	for i, in := range existing {
		a := in.Attributes
		if a.Element == "" || a.Version == "" {
			continue
		}
		same := a.Type == m.Type && a.Element == m.Element && a.Folder == m.Folder && a.Client == m.Client
		if path.Dir(in.Path) == p.Settings.Path && !same {
			return p, fmt.Errorf("%s already holds %s %s; one directory serves one extension", p.Settings.Path, a.Type, a.Element)
		}
		if !same {
			continue
		}
		if path.Dir(in.Path) != p.Settings.Path {
			return p, fmt.Errorf("this extension is published under %s, config.release.path says %s", path.Dir(in.Path), p.Settings.Path)
		}
		ev, ok := tuf.ParseVersion(a.Version)
		if !ok {
			continue
		}
		if ev.Compare(v) == 0 {
			return p, fmt.Errorf("version %s is already published as %s; a published version is never replaced - withdraw it or release a new version", a.Version, in.Path)
		}
		if p.Previous == nil || ev.Compare(newest) > 0 {
			newest, p.Previous = ev, &existing[i]
		}
	}
	if p.Previous != nil && v.Compare(newest) < 0 {
		p.Warnings = append(p.Warnings, fmt.Sprintf("version %s is older than the newest published version %s", m.Version, p.Previous.Attributes.Version))
	}
	if v.PreRelease() {
		p.Warnings = append(p.Warnings, "this is a pre-release ("+v.Stability()+"); sites only see it if their minimum stability allows it")
	}
	return p, nil
}

// AddressWarnings compares the addresses in the manifest with the ones the
// release is published at. A mismatch does not stop the release, because an
// old address may be redirected, but sites would not find the update without
// such a redirect.
func (p Plan) AddressWarnings(baseURL string, withChangelog bool) []string {
	var out []string
	dir := baseURL + "/" + p.Settings.Path
	found := false
	for _, u := range p.Manifest.UpdateServers {
		found = found || u == dir+"/updates.xml"
	}
	if !found {
		out = append(out, fmt.Sprintf("the manifest has no update server %s/updates.xml (it names: %s); installed sites will not find this release unless one of those addresses leads there",
			dir, strings.Join(p.Manifest.UpdateServers, ", ")))
	}
	if c := p.Manifest.ChangelogURL; withChangelog && c != dir+"/changelog.xml" {
		out = append(out, fmt.Sprintf("the manifest's changelogurl is %q, the changelog is published at %s/changelog.xml", c, dir))
	}
	return out
}

// DiffFiles returns the files only in now and the files only in before.
func DiffFiles(before, now []string) (added, removed []string) {
	had := map[string]bool{}
	for _, f := range before {
		had[f] = true
	}
	has := map[string]bool{}
	for _, f := range now {
		has[f] = true
		if !had[f] {
			added = append(added, f)
		}
	}
	for _, f := range before {
		if !has[f] {
			removed = append(removed, f)
		}
	}
	return added, removed
}
