// Package joomla reads Joomla extension packages and writes the update
// files (updates.xml) Joomla's updater expects.
package joomla

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Manifest is what tufpub needs from the installation manifest of an extension.
type Manifest struct {
	Type    string // plugin, module, component, package, library, template, file
	Element string // as stored in #__extensions, e.g. demo, mod_x, com_x, pkg_x
	Folder  string // plugin group, else empty
	Client  string // site or administrator
	Version string
	Name    string // <name> of the manifest
	// UpdateServers are the addresses in <updateservers>, ChangelogURL is
	// <changelogurl>; a site only finds updates published at these addresses.
	UpdateServers []string
	ChangelogURL  string
}

// PackageName is the conventional file name stem, e.g. plg_content_demo.
func (m Manifest) PackageName() string {
	switch m.Type {
	case "plugin":
		return "plg_" + m.Folder + "_" + m.Element
	case "library":
		return "lib_" + m.Element
	case "template":
		return "tpl_" + m.Element
	case "file":
		// Joomla's own prefix for this type, see FileAdapter::loadLanguage
		return "files_" + strings.TrimPrefix(m.Element, "files_")
	}
	return m.Element // mod_, com_ and pkg_ are part of the element
}

type xmlManifest struct {
	XMLName     xml.Name
	Type        string   `xml:"type,attr"`
	Group       string   `xml:"group,attr"`
	Client      string   `xml:"client,attr"`
	Name        string   `xml:"name"`
	Version     string   `xml:"version"`
	Element     string   `xml:"element"`
	PackageName string   `xml:"packagename"`
	LibraryName string   `xml:"libraryname"`
	Changelog   string   `xml:"changelogurl"`
	Servers     []string `xml:"updateservers>server"`
	Files       struct {
		Items []struct {
			Plugin string `xml:"plugin,attr"`
			Module string `xml:"module,attr"`
		} `xml:",any"`
	} `xml:"files"`
}

// ReadManifest finds the installation manifest in the top level of an
// extension ZIP and returns it with the sorted list of files in the archive.
func ReadManifest(archive []byte) (Manifest, []string, error) {
	var m Manifest
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return m, nil, fmt.Errorf("not a ZIP archive: %w", err)
	}
	var files []string
	found := ""
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		files = append(files, f.Name)
		if strings.Contains(f.Name, "/") || !strings.HasSuffix(strings.ToLower(f.Name), ".xml") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return m, nil, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, 4<<20))
		rc.Close()
		if err != nil {
			return m, nil, err
		}
		var x xmlManifest
		if xml.Unmarshal(data, &x) != nil || x.XMLName.Local != "extension" {
			continue
		}
		if found != "" {
			return m, nil, fmt.Errorf("two installation manifests in the top level: %s and %s", found, f.Name)
		}
		found = f.Name
		if m, err = fromXML(x, strings.TrimSuffix(f.Name, f.Name[len(f.Name)-4:])); err != nil {
			return m, nil, fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	if found == "" {
		return m, nil, fmt.Errorf("no installation manifest (<extension>) in the top level of the archive")
	}
	sort.Strings(files)
	return m, files, nil
}

func fromXML(x xmlManifest, fileStem string) (Manifest, error) {
	m := Manifest{Type: x.Type, Client: "site", Version: strings.TrimSpace(x.Version), Name: strings.TrimSpace(x.Name)}
	m.ChangelogURL = strings.TrimSpace(x.Changelog)
	for _, u := range x.Servers {
		m.UpdateServers = append(m.UpdateServers, strings.TrimSpace(u))
	}
	lower := strings.ToLower(strings.ReplaceAll(m.Name, " ", "_"))
	explicit := strings.TrimSpace(x.Element)
	switch x.Type {
	case "plugin":
		m.Folder = x.Group
		if m.Folder == "" {
			return m, fmt.Errorf("plugin without group attribute")
		}
		m.Element = fileStem
		for _, it := range x.Files.Items {
			if it.Plugin != "" {
				m.Element = it.Plugin
			}
		}
	case "module":
		m.Element = fileStem
		for _, it := range x.Files.Items {
			if it.Module != "" {
				m.Element = it.Module
			}
		}
		if x.Client == "administrator" {
			m.Client = x.Client
		}
	case "component":
		m.Client = "administrator" // components are stored with client_id 1
		m.Element = explicit
		if m.Element == "" {
			m.Element = lower
		}
		if !strings.HasPrefix(m.Element, "com_") {
			m.Element = "com_" + m.Element
		}
	case "package":
		if strings.TrimSpace(x.PackageName) == "" {
			return m, fmt.Errorf("package without <packagename>")
		}
		m.Element = "pkg_" + strings.TrimSpace(x.PackageName)
	case "library":
		if strings.TrimSpace(x.LibraryName) == "" {
			return m, fmt.Errorf("library without <libraryname>")
		}
		m.Element = strings.TrimSpace(x.LibraryName)
	case "template":
		m.Element = lower
		if x.Client == "administrator" {
			m.Client = x.Client
		}
	case "file":
		m.Element = fileStem
	default:
		return m, fmt.Errorf("extension type %q is not supported", x.Type)
	}
	if m.Element == "" || m.Version == "" {
		return m, fmt.Errorf("manifest needs an element and a <version>")
	}
	return m, nil
}
