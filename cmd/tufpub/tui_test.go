package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SimplySmart-IT/tufpub/internal/tuf"
)

func TestExpiryNote(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		left  time.Duration
		days  int
		level int
	}{
		{7 * 24 * time.Hour, 7, 0},    // freshly signed: fine
		{36 * time.Hour, 7, 0},        // more than a fifth of a week left
		{30 * time.Hour, 7, 1},        // less than a fifth
		{40 * 24 * time.Hour, 180, 0}, // 36 days is the fifth of 180
		{30 * 24 * time.Hour, 180, 1},
		{-time.Minute, 7, 2},
	} {
		_, level := expiryNote(tuf.RoleStatus{Role: tuf.Timestamp, Expires: now.Add(c.left)}, c.days, now)
		if level != c.level {
			t.Errorf("left %v of %d days: level %d, want %d", c.left, c.days, level, c.level)
		}
	}
}

func TestStateLists(t *testing.T) {
	s := uiState{paths: []string{"a/x/changelog.xml", "a/x/x-1.0.0.zip", "a/x/x-1.0.1.zip", "b/y/y-2.0.0.zip", "b/y/updates.xml"}}
	if got := s.archives(); len(got) != 3 {
		t.Errorf("archives: %v", got)
	}
	if got := s.extensions(); len(got) != 2 || got[0] != "a/x" || got[1] != "b/y" {
		t.Errorf("extensions: %v", got)
	}
}

func TestRememberAndOptions(t *testing.T) {
	list := []uiSettings{{Dir: "/a", Keys: "/ka"}, {Dir: "/b", KeepassDB: "/db", KeepassEntry: "e"}}
	list = remember(list, uiSettings{Dir: "/b", Keys: "/kb"})
	if len(list) != 2 || list[0].Dir != "/b" || list[0].Keys != "/kb" || list[0].KeepassDB != "" || list[1].Dir != "/a" {
		t.Errorf("remember: %+v", list)
	}
	// empty settings are passed on as empty options, so the environment cannot fill them in
	got := uiSettings{Dir: "/a"}.options()
	want := []string{"-repo", "/a", "-keys", "", "-keepass-db", "", "-keepass-entry", "", "-keepass-token", "", "-keepass-deploy", ""}
	if len(got) != len(want) {
		t.Fatalf("options: %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("options: %q, want %q", got, want)
		}
	}
}

func TestCompletePath(t *testing.T) {
	d := t.TempDir()
	for _, dir := range []string{"updates.one", "updates.two", "other", ".hidden"} {
		if err := os.Mkdir(filepath.Join(d, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(d, "upload.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		in       string
		dirsOnly bool
		want     string
		shown    int
	}{
		{d + "/o", true, d + "/other/", 0},        // the only match, with the slash of a directory
		{d + "/up", true, d + "/updates.", 2},     // as far as both agree; the file does not count
		{d + "/up", false, d + "/up", 3},          // with files: nothing more in common
		{d + "/upl", false, d + "/upload.txt", 0}, // a file gets no slash
		{d + "/", true, d + "/", 3},               // hidden entries only when asked for
		{d + "/.h", true, d + "/.hidden/", 0},
		{d + "/nothing", true, d + "/nothing", 0}, // no match: unchanged
		{d + "/missing/x", true, d + "/missing/x", 0},
	} {
		got, shown := completePath(c.in, c.dirsOnly)
		if got != c.want || len(shown) != c.shown {
			t.Errorf("%q (dirs only %v): %q with %d shown, want %q with %d", c.in, c.dirsOnly, got, len(shown), c.want, c.shown)
		}
	}
}

func TestTermText(t *testing.T) {
	x := newTermText()
	x.Write([]byte("wrote a\r\nMaster password: "))
	x.Write([]byte("abc\b \bX\r\n\x1b[31mred\x1b[0m\r\nprogress 1\rprogress 2\r\n"))
	x.Write([]byte("split \xc3")) // a character cut in two chunks
	x.Write([]byte("\xa4 end"))
	got := x.Tail(10, 0, false, 0)
	want := []string{"wrote a", "Master password: abX", "red", "progress 2", "split ä end"}
	if len(got) != len(want) {
		t.Fatalf("got %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: %q, want %q", i, got[i], want[i])
		}
	}
	// wrapped at the width, cursor at the end, and scrolled back by one row
	if tail := x.Tail(2, 8, true, 0); len(tail) != 2 || tail[0] != "split ä" || tail[1] != "end▏" {
		t.Errorf("tail with cursor and width: %q", tail)
	}
	if tail := x.Tail(2, 8, false, 1); len(tail) != 2 || tail[0] != "2" || tail[1] != "split ä" {
		t.Errorf("scrolled back: %q", tail)
	}
	if tail := x.Tail(3, 8, false, 99); tail[0] != "wrote a" {
		t.Errorf("scrolled past the start: %q", tail)
	}
}

func TestEditText(t *testing.T) {
	v, back := "owner/repo", 0
	step := func(key, text string) { v, back, _ = editText(v, back, key, text) }
	for i := 0; i < 4; i++ {
		step("left", "")
	}
	step("", "my") // insert before "repo"
	if v != "owner/myrepo" || back != 4 {
		t.Fatalf("insert: %q, %d right of the cursor", v, back)
	}
	step("backspace", "")
	step("delete", "")
	if v != "owner/mepo" || back != 3 {
		t.Fatalf("backspace and delete: %q, %d", v, back)
	}
	step("home", "")
	step("", "x")
	step("end", "")
	step("ctrl+w", "")
	if v != "xowner/" || back != 0 {
		t.Fatalf("home, end, word: %q, %d", v, back)
	}
	step("left", "")
	step("ctrl+k", "")
	step("space", "")
	if v != "xowner " {
		t.Fatalf("kill to the end, space: %q", v)
	}
}

func TestSourceRepos(t *testing.T) {
	dir := t.TempDir()
	if got := sourceRepos(dir); got != nil {
		t.Errorf("without the file: %q", got)
	}
	note := `{"a/x-1.zip":{"repo":"me/x","tag":"1"},"a/x-2.zip":{"repo":"me/x","tag":"2"},"b/a-1.zip":{"repo":"me/a","tag":"1"}}`
	if err := os.WriteFile(filepath.Join(dir, "sources.json"), []byte(note), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := sourceRepos(dir); len(got) != 2 || got[0] != "me/a" || got[1] != "me/x" {
		t.Errorf("got %q", got)
	}
}

func TestSwitchPick(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, b := t.TempDir(), t.TempDir()
	m := uiModel{known: []uiSettings{{Dir: a, Keys: "/ka"}, {Dir: b, Keys: "/kb"}, {Dir: filepath.Join(a, "gone")}}, token: "typed"}
	m.set, m.action = m.known[0], uiSwitch
	m.switchList()
	// the settings of the open repository come first, then the others, then a new one
	if len(m.list) != 4 || m.list[0] != switchEdit || m.list[1] != b || m.list[3] != switchOther {
		t.Fatalf("list: %q", m.list)
	}
	for line, want := range []string{"Open now", "Switch to", "Switch to", "New"} {
		if got, _ := m.switchGroup(line); got != want {
			t.Errorf("line %d stands under %q, want %q", line, got, want)
		}
	}

	// the first line leads to the form with the current values
	m.line = 0
	got, _ := m.switchPick()
	next := got.(uiModel)
	if next.screen != uiForm || next.fields[0].Value != a || next.fields[6].Value != "typed" {
		t.Errorf("settings of the open one: screen %d, fields %+v", next.screen, next.fields)
	}
	// another known repository opens at once, with its settings and without the typed token
	m.line = 1
	got, _ = m.switchPick()
	if next = got.(uiModel); next.set.Dir != b || next.set.Keys != "/kb" || next.token != "" || next.screen != uiMenu || next.known[0].Dir != b {
		t.Errorf("known repository: %+v, screen %d", next.set, next.screen)
	}
	// one that was deleted stays in the list with a message
	m.line = 2
	got, _ = m.switchPick()
	if next = got.(uiModel); next.set.Dir != a || next.flashOK || next.flash == "" {
		t.Errorf("missing directory: %+v, %q", next.set, next.flash)
	}
	// "another directory" is an empty form
	m.line = 3
	got, _ = m.switchPick()
	if next = got.(uiModel); next.screen != uiForm || next.fields[0].Value != "" || next.fields[6].Value != "" {
		t.Errorf("another directory: %+v", next.fields)
	}
	// x forgets a remembered repository; the lines of the open one and of a new one stay
	for _, line := range []int{0, 3} {
		m.line = line
		kept, _ := m.pickKey("x")
		if len(kept.(uiModel).known) != 3 {
			t.Errorf("x on line %d must forget nothing", line)
		}
	}
	m.line = 2
	kept, _ := m.pickKey("x")
	if next = kept.(uiModel); len(next.known) != 2 || len(next.list) != 3 || next.known[1].Dir != b {
		t.Errorf("after forgetting: %+v, list %q", next.known, next.list)
	}
}

func TestParseDeployTarget(t *testing.T) {
	good := []struct{ url, user, want string }{
		{"ssh://host.example.org/var/www/updates/", "deploy", "sftp deploy@host.example.org:/var/www/updates port "},
		{"sftp://host.example.org:2222/htdocs", "u123", "sftp u123@host.example.org:/htdocs port 2222"},
		{"host.example.org:/srv/up", "me", "sftp me@host.example.org:/srv/up port "},
		{"other@host.example.org:/srv/up", "", "sftp other@host.example.org:/srv/up port "},
		{"ssh://other@host.example.org/srv/up", "me", "sftp me@host.example.org:/srv/up port "},
		{"s3://s3.example.org/bucket/updates/", "AKIDEXAMPLE", "s3 AKIDEXAMPLE@s3.example.org:bucket/updates port "},
		{"s3://storage.example.org:9000/bucket", "key", "s3 key@storage.example.org:bucket port 9000"},
	}
	for _, g := range good {
		got, err := parseDeployTarget(g.url, g.user)
		if err != nil {
			t.Errorf("%s: %v", g.url, err)
			continue
		}
		if s := got.Kind + " " + got.User + "@" + got.Host + ":" + got.Path + " port " + got.Port; s != g.want {
			t.Errorf("%s: %s", g.url, s)
		}
	}
	for _, bad := range [][2]string{
		{"https://host.example.org/x", "me"}, {"host.example.org", "me"}, {"ssh://host.example.org", "me"},
		{"ssh://host.example.org/a b", "me"}, {"ssh://host.example.org/a/../b", "me"}, {"ssh://host.example.org/x", ""},
		{"ssh://host.example.org/x", "-oProxyCommand=x"}, {"ssh://-oProxyCommand=x/x", "me"}, {"host.example.org:relative", "me"},
		{"ssh://host.example.org/x;rm", "me"},
		{"s3://s3.example.org", "key"}, {"s3://s3.example.org/", "key"}, {"s3://s3.example.org/bucket", ""},
		{"s3://s3.example.org/bucket/a b", "key"}, {"s3://s3.example.org/bucket/../x", "key"}, {"s3://s3.example.org/bucket", "key\nx = y"},
	} {
		if got, err := parseDeployTarget(bad[0], bad[1]); err == nil {
			t.Errorf("%s with user %q was accepted: %+v", bad[0], bad[1], got)
		}
	}
}

func TestRcloneRemote(t *testing.T) {
	sftp := deployTarget{Kind: "sftp", User: "me", Host: "h", Port: "2222", Path: "/x"}
	key := rcloneRemote("main", sftp, remoteSecrets{KeyFile: "/dev/shm/d/key", HostsFile: "/dev/shm/d/known_hosts", KeyPassphrase: "OBSCURED", Password: "NEVER"})
	for _, want := range []string{"[main]\n", "type = sftp\n", "host = h\n", "user = me\n", "port = 2222\n", "key_file = /dev/shm/d/key\n",
		"key_file_pass = OBSCURED\n", "known_hosts_file = /dev/shm/d/known_hosts\n", "shell_type = none\n"} {
		if !strings.Contains(key, want) {
			t.Errorf("with a key: %q is missing in\n%s", want, key)
		}
	}
	if strings.Contains(key, "pass = NEVER") {
		t.Errorf("with a key the password login must stay off:\n%s", key)
	}
	password := rcloneRemote("main", deployTarget{Kind: "sftp", User: "me", Host: "h", Path: "/x"}, remoteSecrets{HostsFile: "/k", Password: "OBSCURED"})
	if !strings.Contains(password, "\npass = OBSCURED\n") || strings.Contains(password, "port") || strings.Contains(password, "key_file") {
		t.Errorf("with a password:\n%s", password)
	}
	s3 := rcloneRemote("dl", deployTarget{Kind: "s3", User: "AKID", Host: "s3.example.org", Endpoint: "https://s3.example.org", Path: "b"}, remoteSecrets{SecretKey: "sk"})
	for _, want := range []string{"[dl]\n", "type = s3\n", "provider = Other\n", "endpoint = https://s3.example.org\n", "region = us-east-1\n",
		"access_key_id = AKID\n", "secret_access_key = sk\n", "no_check_bucket = true\n"} {
		if !strings.Contains(s3, want) {
			t.Errorf("s3: %q is missing in\n%s", want, s3)
		}
	}
	aws := rcloneRemote("dl", deployTarget{Kind: "s3", User: "AKID", Host: "s3.eu-central-1.amazonaws.com", Endpoint: "https://s3.eu-central-1.amazonaws.com", Region: "eu-central-1", Path: "b"}, remoteSecrets{SecretKey: "sk"})
	if !strings.Contains(aws, "provider = AWS\n") || !strings.Contains(aws, "region = eu-central-1\n") {
		t.Errorf("aws:\n%s", aws)
	}
}

func TestMenuGroups(t *testing.T) {
	keys := func(s uiState) string {
		var out []string
		for _, a := range uiActions(s) {
			out = append(out, a.Group+":"+a.Key)
		}
		return strings.Join(out, " ")
	}
	if got := keys(uiState{}); got != "Setup:switch Setup:setup Setup:config" {
		t.Errorf("empty directory: %s", got)
	}
	one := uiState{initialised: true}
	if got := keys(one); got != "Release:publish Release:cosign Release:deploy Maintenance:renew Maintenance:changelog Maintenance:withdraw Maintenance:verify Maintenance:list Setup:switch Setup:config" {
		t.Errorf("one signer: %s", got)
	}
	two := uiState{initialised: true, signers: tuf.TargetsSigners{Version: 4, Signed: []string{"a"}, Trusted: []string{"a", "b"}}}
	// after something was signed the transfer is next; after the transfer nothing
	if i := nextStep(two, "publish"); i != 2 || uiActions(two)[i].Key != "deploy" {
		t.Errorf("after publish: %d", i)
	}
	if nextStep(two, "deploy") != -1 || nextStep(two, "list") != -1 {
		t.Error("the transfer and the list have no next step")
	}

	now := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	two.config.ExpiryDays = map[string]int{tuf.Snapshot: 14, tuf.Timestamp: 7}
	two.roles = []tuf.RoleStatus{
		{Role: tuf.Snapshot, Expires: now.Add(24 * time.Hour)},
		{Role: tuf.Timestamp, Expires: now.Add(6 * 24 * time.Hour)},
	}
	todo := two.todo(now)
	if len(todo) != 2 || !strings.HasPrefix(todo[0], "snapshot: ") || !strings.Contains(todo[1], "1 of 2 signers signed") {
		t.Errorf("todo: %q", todo)
	}
	if got := one.todo(now); len(got) != 0 {
		t.Errorf("nothing to do: %q", got)
	}
}

func TestConfigAsksOutsideARepository(t *testing.T) {
	dir := t.TempDir()
	m := uiModel{repo: tuf.Repo{Dir: dir}}
	fields := []uiField{{Value: "https://updates.example.org"}, {Value: ""}}
	if err := uiConfig.Apply(&m, fields); err == nil || fileExists(filepath.Join(dir, "tufpub.json")) {
		t.Fatalf("the first Enter must ask and write nothing: %v", err)
	}
	if err := uiConfig.Apply(&m, fields); err != nil || !fileExists(filepath.Join(dir, "tufpub.json")) {
		t.Fatalf("the second Enter writes the file: %v", err)
	}
	// once the file is there, changes are saved without a question
	fields[0].Value = "https://other.example.org"
	if err := uiConfig.Apply(&m, fields); err != nil {
		t.Fatal(err)
	}
}

func TestInputWindow(t *testing.T) {
	for _, c := range []struct {
		value string
		back  int
		width int
		want  string
	}{
		{"abc", 0, 8, "abc▏    "},
		{"abc", 2, 8, "a▏bc    "},
		{"", 0, 4, "▏   "},
		{"0123456789", 0, 6, "…6789▏"},         // typing at the end: the end is shown
		{"0123456789", 10, 6, "▏01234"},        // at the start: the start
		{"0123456789abcdef", 8, 8, "…67▏89ab"}, // in the middle: both sides of the cursor
	} {
		if got := inputWindow([]rune(c.value), c.back, c.width); got != c.want || len([]rune(got)) != c.width {
			t.Errorf("%q, %d back, width %d: %q, want %q", c.value, c.back, c.width, got, c.want)
		}
	}
}

func TestThemeIsRemembered(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tufpub", "menu.json")
	if got := newStyles(startTheme("", file)).name; got != "classic" {
		t.Errorf("without a choice: %s", got)
	}
	saveTheme(file, "purple")
	if got := startTheme("", file); got != "purple" {
		t.Errorf("after choosing purple: %q", got)
	}
	if got := startTheme("classic", file); got != "classic" {
		t.Errorf("the environment wins: %q", got)
	}
	if got := newStyles("nonsense").name; got != "classic" {
		t.Errorf("an unknown name: %s", got)
	}
}

func TestEntrySettings(t *testing.T) {
	got := entrySettings("bought 2026\r\nregion = eu-central-1\ndownloads_entry=tufpub/bucket\nendpoint=\nother=x\nprovider")
	if len(got) != 3 || got["region"] != "eu-central-1" || got["downloads_entry"] != "tufpub/bucket" || got["endpoint"] != "" {
		t.Errorf("settings: %v", got)
	}
}
