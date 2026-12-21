package joomla

import (
	"archive/zip"
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/SimplySmart-IT/tufpub/internal/tuf"
)

func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(body))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const plugin = `<?xml version="1.0"?><extension type="plugin" group="content" method="upgrade">
<name>plg_content_demo</name><version>VERSION</version>
<files><folder plugin="demo">services</folder><folder>src</folder></files>
<updateservers><server type="extension" name="Demo">https://u.example.org/ext/plg_content_demo/updates.xml</server></updateservers></extension>`

const settings = `{"version":"VERSION","config":{"release":{"name":"Demo","path":"ext/plg_content_demo",
"joomla":["4.4","5","6"],"php_minimum":"8.1"}}}`

func at(s, version string) string { return strings.ReplaceAll(s, "VERSION", version) }

func TestReadManifest(t *testing.T) {
	cases := []struct {
		name, file, xml string
		want            Manifest
	}{
		{"plugin", "demo.xml", at(plugin, "1.2.3"),
			Manifest{"plugin", "demo", "content", "site", "1.2.3", "plg_content_demo", []string{"https://u.example.org/ext/plg_content_demo/updates.xml"}, ""}},
		{"admin module", "mod_x.xml", `<extension type="module" client="administrator"><name>mod_x</name><version>1.0.0</version><files><filename module="mod_x">mod_x.php</filename></files></extension>`,
			Manifest{"module", "mod_x", "", "administrator", "1.0.0", "mod_x", nil, ""}},
		{"component", "demo.xml", `<extension type="component"><name>COM_DEMO</name><version>1.0.0</version></extension>`,
			Manifest{"component", "com_demo", "", "administrator", "1.0.0", "COM_DEMO", nil, ""}},
		{"package", "pkg_demo.xml", `<extension type="package"><name>Demo</name><packagename>demo</packagename><version>1.0.0</version></extension>`,
			Manifest{"package", "pkg_demo", "", "site", "1.0.0", "Demo", nil, ""}},
	}
	for _, c := range cases {
		got, files, err := ReadManifest(archive(t, map[string]string{c.file: c.xml, "src/a.php": "", "other.xml": "<form/>"}))
		if err != nil || !reflect.DeepEqual(got, c.want) || len(files) != 3 {
			t.Errorf("%s: got %+v, %d files, err %v", c.name, got, len(files), err)
		}
	}
	if _, _, err := ReadManifest(archive(t, map[string]string{"sub/demo.xml": at(plugin, "1.0.0")})); err == nil {
		t.Error("manifest below the top level must not be accepted")
	}
	if _, _, err := ReadManifest(archive(t, map[string]string{"a.xml": at(plugin, "1.0.0"), "b.xml": at(plugin, "1.0.0")})); err == nil {
		t.Error("two manifests must not be accepted")
	}
}

func TestSettings(t *testing.T) {
	for name, js := range map[string]string{
		"no release":  `{"config":{}}`,
		"no joomla":   `{"config":{"release":{"name":"x","path":"a","php_minimum":"8.1"}}}`,
		"bad joomla":  `{"config":{"release":{"name":"x","path":"a","php_minimum":"8.1","joomla":["5.*"]}}}`,
		"bad php":     `{"config":{"release":{"name":"x","path":"a","php_minimum":"8","joomla":["5"]}}}`,
		"umlaut name": `{"config":{"release":{"name":"Gr\u00f6\u00dfe","path":"a","php_minimum":"8.1","joomla":["5"]}}}`,
	} {
		if _, _, err := ReadSettings([]byte(js)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	s, v, err := ReadSettings([]byte(at(settings, "1.0.0")))
	if err != nil || v != "1.0.0" || strings.Join(s.Majors(), ",") != "4,5,6" {
		t.Fatalf("got %+v %q %v", s, v, err)
	}
	if got := TargetPlatform(s.Joomla); got != `((4\.4)|(5)|(6))(\.|$)` {
		t.Errorf("targetplatform %s", got)
	}
}

func info(p Plan, archived bool) tuf.TargetInfo {
	a := p.Attributes
	a.Archived = archived
	return tuf.TargetInfo{Path: p.Path, SHA256: "aa", SHA512: "bb", Attributes: a}
}

func TestPlanAndUpdatesXML(t *testing.T) {
	plan := func(version string, existing []tuf.TargetInfo) (Plan, error) {
		return NewPlan(archive(t, map[string]string{"demo.xml": at(plugin, version)}), []byte(at(settings, version)), existing)
	}
	p1, err := plan("1.0.0", nil)
	if err != nil || p1.Path != "ext/plg_content_demo/plg_content_demo-1.0.0.zip" || p1.Previous != nil {
		t.Fatalf("first release: %+v %v", p1, err)
	}
	if w := p1.AddressWarnings("https://u.example.org", false); len(w) != 0 {
		t.Errorf("unexpected warnings: %v", w)
	}
	if w := p1.AddressWarnings("https://other.example.org", true); len(w) != 2 {
		t.Errorf("expected two address warnings, got %v", w)
	}
	published := []tuf.TargetInfo{info(p1, true)}
	if _, err := plan("1.0.0", published); err == nil {
		t.Error("a published version must not be replaced")
	}
	p2, err := plan("1.1.0-rc1", published)
	if err != nil || p2.Previous == nil || len(p2.Warnings) != 1 {
		t.Fatalf("pre-release: %+v %v", p2, err)
	}
	if _, err := NewPlan(archive(t, map[string]string{"demo.xml": at(plugin, "1.1.0")}), []byte(at(settings, "1.2.0")), nil); err == nil {
		t.Error("version mismatch between package.json and manifest must fail")
	}
	other := strings.ReplaceAll(plugin, `plugin="demo"`, `plugin="other"`)
	if _, err := NewPlan(archive(t, map[string]string{"other.xml": at(other, "1.0.0")}), []byte(at(settings, "1.0.0")), published); err == nil {
		t.Error("a second extension in the same directory must fail")
	}

	derived, err := Derive("https://u.example.org")(append(published, info(p2, false),
		tuf.TargetInfo{Path: "ext/plg_content_demo/changelog.xml"}, tuf.TargetInfo{Path: "gone/updates.xml", Attributes: tuf.Attributes{Generated: true}},
		tuf.TargetInfo{Path: "byhand/updates.xml"}))
	if err != nil || len(derived) != 2 {
		t.Fatalf("derive: %d %v", len(derived), err)
	}
	xml := string(derived[0].Data)
	for _, want := range []string{
		"<version>1.1.0-rc1</version>", "<tag>rc</tag>", "<client>site</client>", "<folder>content</folder>",
		`https://u.example.org/ext/plg_content_demo/plg_content_demo-1.1.0-rc1.zip`,
		"<changelogurl>https://u.example.org/ext/plg_content_demo/changelog.xml</changelogurl>",
		`version="((4\.4)|(5)|(6))(\.|$)"`,
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("updates.xml lacks %s\n%s", want, xml)
		}
	}
	if strings.Contains(xml, "<version>1.0.0</version>") {
		t.Error("an archived version must not be offered as update")
	}
	if derived[1].Path != "gone/updates.xml" || strings.Contains(string(derived[1].Data), "<update>") {
		t.Errorf("a directory without versions needs an empty updates.xml, got %s", derived[1].Data)
	}
	if _, err := Derive("https://u.example.org")(append(published, tuf.TargetInfo{Path: "ext/plg_content_demo/updates.xml"})); err == nil {
		t.Error("an updates.xml added by hand must not be overwritten")
	}
	if _, err := Derive("")(published); err == nil {
		t.Error("missing base_url must fail")
	}
}

func TestChangelog(t *testing.T) {
	entry := func(v, item string) string {
		return "<changelog><element>Repo-Name</element><type>extension</type><version>" + v +
			"</version><fix><item><![CDATA[" + item + "]]></item></fix></changelog>"
	}
	m := Manifest{Type: "plugin", Element: "demo", Version: "1.0.0"}
	first, added, err := MergeChangelog(nil, []byte("<changelogs>"+entry("0.9.0", "old")+entry("1.0.0", "a < b")+"</changelogs>"), m)
	if err != nil || strings.Join(added, ",") != "0.9.0,1.0.0" {
		t.Fatalf("first: %v %v", added, err)
	}
	m.Version = "1.1.0"
	if _, _, err := MergeChangelog(first, []byte("<changelogs>"+entry("1.0.0", "x")+"</changelogs>"), m); err == nil {
		t.Error("a changelog without the released version must fail")
	}
	second, added, err := MergeChangelog(first, []byte("<changelogs>"+entry("1.1.0", "new")+entry("1.0.0", "changed")+"</changelogs>"), m)
	if err != nil || strings.Join(added, ",") != "1.1.0" {
		t.Fatalf("second: %v %v", added, err)
	}
	doc := string(second)
	i, j, k := strings.Index(doc, "1.1.0"), strings.Index(doc, "1.0.0"), strings.Index(doc, "0.9.0")
	if i < 0 || !(i < j && j < k) {
		t.Errorf("order wrong:\n%s", doc)
	}
	for _, want := range []string{"<element>demo</element>", "<type>plugin</type>", "<![CDATA[a < b]]>"} {
		if !strings.Contains(doc, want) {
			t.Errorf("lacks %s:\n%s", want, doc)
		}
	}
	if strings.Contains(doc, "Repo-Name") || strings.Contains(doc, "changed") {
		t.Errorf("published entries must stay, element must be corrected:\n%s", doc)
	}
	if _, err := parseChangelog(second); err != nil {
		t.Fatal(err)
	}
	third, err := RemoveChangelogVersion(second, "1.1.0")
	if err != nil || strings.Contains(string(third), "1.1.0") || !strings.Contains(string(third), "0.9.0") {
		t.Errorf("remove: %v\n%s", err, third)
	}
}

func TestReviseChangelog(t *testing.T) {
	entry := func(v, item string) string {
		return "<changelog><element>x</element><type>y</type><version>" + v +
			"</version><fix><item><![CDATA[" + item + "]]></item></fix></changelog>"
	}
	doc := func(entries ...string) []byte {
		return []byte("<changelogs>" + strings.Join(entries, "") + "</changelogs>")
	}
	kinds := func(cs []ChangelogChange) string {
		var out []string
		for _, c := range cs {
			out = append(out, c.Kind+" "+c.Version)
		}
		return strings.Join(out, ", ")
	}
	published, _, err := ReviseChangelog(nil, doc(entry("1.0.0", "one"), entry("1.1.0", "two")), "plg_demo", "plugin", false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Index(string(published), "1.1.0") > strings.Index(string(published), "1.0.0") {
		t.Error("newest version must come first")
	}
	if !strings.Contains(string(published), "<element>plg_demo</element>") || strings.Contains(string(published), "<element>x</element>") {
		t.Error("element must come from the published extension")
	}

	// the same content again changes nothing
	if _, cs, _ := ReviseChangelog(published, doc(entry("1.0.0", "one"), entry("1.1.0", "two")), "plg_demo", "plugin", false); len(cs) != 0 {
		t.Errorf("unchanged file: %s", kinds(cs))
	}
	// edit one entry, add an older one, drop one
	out, cs, err := ReviseChangelog(published, doc(entry("1.1.0", "two, corrected"), entry("0.9.0", "zero")), "plg_demo", "plugin", false)
	if err != nil || kinds(cs) != "changes 1.1.0, removes 1.0.0, adds 0.9.0" {
		t.Fatalf("edit: %s %v", kinds(cs), err)
	}
	if !strings.Contains(string(out), "two, corrected") || strings.Contains(string(out), "one") {
		t.Errorf("edit not applied:\n%s", out)
	}
	// keepPublished: only the missing version is taken, the rest stays as published
	out, cs, err = ReviseChangelog(published, doc(entry("1.1.0", "other text"), entry("0.9.0", "zero")), "plg_demo", "plugin", true)
	if err != nil || kinds(cs) != "adds 0.9.0" {
		t.Fatalf("keepPublished: %s %v", kinds(cs), err)
	}
	for _, want := range []string{"zero", "one", "two"} {
		if !strings.Contains(string(out), "[CDATA["+want+"]]") {
			t.Errorf("keepPublished lost %q:\n%s", want, out)
		}
	}
	if _, _, err := ReviseChangelog(published, doc(entry("1.0.0", "a"), entry("1.0.0", "b")), "plg_demo", "plugin", false); err == nil {
		t.Error("two entries for one version must fail")
	}
	if _, _, err := ReviseChangelog(published, []byte("<updates/>"), "plg_demo", "plugin", false); err == nil {
		t.Error("a file that is no changelog must fail")
	}
}
