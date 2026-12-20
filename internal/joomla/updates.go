package joomla

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"tufpub/internal/tuf"
)

// Attributes returns the signed attributes of the archive of one version.
// Everything updates.xml says about the version comes from them.
func Attributes(m Manifest, s Settings) tuf.Attributes {
	return tuf.Attributes{
		Type: m.Type, Element: m.Element, Folder: m.Folder, Client: m.Client, Version: m.Version,
		Joomla: s.Majors(), Platform: s.Joomla, Name: s.Name, Description: s.Description,
		PHPMinimum: s.PHPMinimum, InfoURL: s.InfoURL, Maintainer: s.Maintainer, MaintainerURL: s.MaintainerURL,
	}
}

// TargetPlatform returns the regular expression Joomla matches against its
// own version, e.g. ((4\.4)|(5)|(6)) for the prefixes 4.4, 5 and 6. A prefix
// ends at a version boundary, so "5" matches 5.4.1 but not a future 50.0.
func TargetPlatform(prefixes []string) string {
	parts := make([]string, len(prefixes))
	for i, p := range prefixes {
		parts[i] = "(" + regexp.QuoteMeta(p) + ")"
	}
	return "(" + strings.Join(parts, "|") + ")(\\.|$)"
}

// Derive returns the function that regenerates the updates.xml of every
// extension directory from the targets about to be signed. Archived versions
// are not offered as updates. A directory whose last version was removed gets
// an empty updates.xml, so that sites stop being offered the withdrawn one.
// An updates.xml that was added by hand is never touched.
func Derive(baseURL string) func([]tuf.TargetInfo) ([]tuf.Target, error) {
	return func(infos []tuf.TargetInfo) ([]tuf.Target, error) {
		byDir := map[string][]tuf.TargetInfo{}
		paths, generated := map[string]bool{}, map[string]bool{}
		for _, in := range infos {
			paths[in.Path] = true
			if path.Base(in.Path) == "updates.xml" && in.Attributes.Generated {
				generated[path.Dir(in.Path)] = true
			}
			if path.Base(in.Path) == "updates.xml" && in.Attributes.Generated {
				if _, ok := byDir[path.Dir(in.Path)]; !ok {
					byDir[path.Dir(in.Path)] = nil
				}
			}
			if in.Attributes.Element != "" && in.Attributes.Version != "" && in.Attributes.Name != "" {
				byDir[path.Dir(in.Path)] = append(byDir[path.Dir(in.Path)], in)
			}
		}
		if len(byDir) > 0 && baseURL == "" {
			return nil, fmt.Errorf("tufpub.json needs base_url to write updates.xml")
		}
		var out []tuf.Target
		for dir, list := range byDir {
			changelog := ""
			if paths[dir+"/changelog.xml"] {
				changelog = baseURL + "/" + dir + "/changelog.xml"
			}
			data, err := UpdatesXML(list, baseURL, changelog)
			if err != nil {
				return nil, err
			}
			if paths[dir+"/updates.xml"] && !generated[dir] {
				return nil, fmt.Errorf("%s/updates.xml was added by hand; remove it before releasing into that directory", dir)
			}
			out = append(out, tuf.Target{Path: dir + "/updates.xml", Data: data, Custom: tuf.Attributes{Generated: true}.Map()})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
		return out, nil
	}
}

// UpdatesXML writes the update list for the given archives, newest first.
func UpdatesXML(list []tuf.TargetInfo, baseURL, changelogURL string) ([]byte, error) {
	type item struct {
		in tuf.TargetInfo
		v  tuf.Version
	}
	var items []item
	for _, in := range list {
		if in.Attributes.Archived {
			continue
		}
		v, ok := tuf.ParseVersion(in.Attributes.Version)
		if !ok {
			return nil, fmt.Errorf("target %q: version %q is not accepted", in.Path, in.Attributes.Version)
		}
		items = append(items, item{in, v})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].v.Compare(items[j].v) > 0 })

	var b bytes.Buffer
	tag := func(name, value string) {
		if value == "" {
			return
		}
		b.WriteString("\t\t<" + name + ">")
		_ = xml.EscapeText(&b, []byte(value))
		b.WriteString("</" + name + ">\n")
	}
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<updates>\n")
	for _, it := range items {
		a := it.in.Attributes
		url := baseURL + "/" + it.in.Path
		b.WriteString("\t<update>\n")
		tag("name", a.Name)
		tag("description", a.Description)
		tag("element", a.Element)
		tag("type", a.Type)
		tag("folder", a.Folder)
		tag("client", a.Client) // always written: Joomla assumes administrator if it is missing
		tag("version", a.Version)
		tag("infourl", a.InfoURL)
		b.WriteString("\t\t<downloads>\n\t\t\t<downloadurl type=\"full\" format=\"zip\">")
		_ = xml.EscapeText(&b, []byte(url))
		b.WriteString("</downloadurl>\n\t\t</downloads>\n")
		b.WriteString("\t\t<tags>\n\t\t\t<tag>" + it.v.Stability() + "</tag>\n\t\t</tags>\n")
		tag("maintainer", a.Maintainer)
		tag("maintainerurl", a.MaintainerURL)
		b.WriteString("\t\t<targetplatform name=\"joomla\" version=\"")
		_ = xml.EscapeText(&b, []byte(TargetPlatform(a.Platform)))
		b.WriteString("\"/>\n")
		tag("php_minimum", a.PHPMinimum)
		tag("sha256", it.in.SHA256)
		tag("sha512", it.in.SHA512)
		tag("changelogurl", changelogURL)
		b.WriteString("\t</update>\n")
	}
	b.WriteString("</updates>\n")
	return b.Bytes(), nil
}
