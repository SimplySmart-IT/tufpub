package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"tufpub/internal/tuf"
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
	want := []string{"-repo", "/a", "-keys", "", "-keepass-db", "", "-keepass-entry", "", "-keepass-token", ""}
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
