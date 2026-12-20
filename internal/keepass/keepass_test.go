package keepass

import (
	"errors"
	"strings"
	"testing"
)

func TestCalls(t *testing.T) {
	var calls []string
	asked := 0
	c := &Client{DB: "db.kdbx", Entry: "a/b/entry", Options: []string{"--key-file", "k"},
		Master: func() ([]byte, error) { asked++; return []byte("master"), nil }}
	c.run = func(stdin []byte, args ...string) ([]byte, []byte, error) {
		if string(stdin) != "master\n" {
			t.Errorf("stdin %q", stdin)
		}
		line := strings.Join(args, " ")
		calls = append(calls, line)
		switch {
		case strings.HasPrefix(line, "mkdir") && strings.HasSuffix(line, " a"):
			return nil, []byte("Group a already exists!\n"), errors.New("exit status 1")
		case strings.HasPrefix(line, "show --quiet --key-file k --show-protected"):
			return []byte("secret phrase\n"), nil, nil
		case strings.HasPrefix(line, "show") && strings.HasSuffix(line, "missing"):
			return nil, []byte("Could not find entry with path missing.\n"), errors.New("exit status 1")
		}
		return []byte("data"), nil, nil
	}
	p, err := c.Passphrase()
	if err != nil || string(p) != "secret phrase" {
		t.Fatalf("passphrase %q %v", p, err)
	}
	if d, err := c.Attachment("root.key"); err != nil || string(d) != "data" {
		t.Fatalf("attachment %q %v", d, err)
	}
	if err := c.Create(40); err != nil {
		t.Fatal(err)
	}
	if err := c.Attach("root.key", "/tmp/root.key"); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Errorf("master password asked %d times", asked)
	}
	want := []string{
		"show --quiet --key-file k --show-protected --attributes Password db.kdbx a/b/entry",
		"attachment-export --quiet --key-file k --stdout db.kdbx a/b/entry root.key",
		"mkdir --quiet --key-file k db.kdbx a",
		"mkdir --quiet --key-file k db.kdbx a/b",
		"add --quiet --key-file k --generate --length 40 db.kdbx a/b/entry",
		"attachment-import --quiet --key-file k db.kdbx a/b/entry root.key /tmp/root.key",
	}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s", strings.Join(calls, "\n"))
	}
	for _, line := range calls {
		if strings.Contains(line, "master") || strings.Contains(line, "secret") {
			t.Errorf("a secret is on the command line: %s", line)
		}
	}
	c.Entry = "missing"
	if ok, err := c.Exists(); ok || err != nil {
		t.Errorf("missing entry: %v %v", ok, err)
	}
}

func TestNoPassword(t *testing.T) {
	c := &Client{DB: "db.kdbx", Entry: "e", Options: []string{"--no-password", "--key-file", "k"}}
	c.run = func(stdin []byte, args ...string) ([]byte, []byte, error) {
		if len(stdin) != 0 {
			t.Errorf("stdin %q", stdin)
		}
		return []byte("pw\n"), nil, nil
	}
	if _, err := c.Passphrase(); err != nil {
		t.Fatal(err)
	}
	c = &Client{DB: "db.kdbx", Entry: "e"}
	if _, err := c.Passphrase(); err == nil {
		t.Error("a database with a password and no way to ask must fail")
	}
}

func TestPasswordOfAnotherEntry(t *testing.T) {
	asked, last := 0, ""
	c := &Client{DB: "db.kdbx", Entry: "keys", Master: func() ([]byte, error) { asked++; return []byte("m"), nil }}
	c.run = func(stdin []byte, args ...string) ([]byte, []byte, error) {
		last = strings.Join(args, " ")
		return []byte("value\n"), nil, nil
	}
	if _, err := c.Passphrase(); err != nil || !strings.HasSuffix(last, "db.kdbx keys") {
		t.Fatalf("passphrase: %v, call %q", err, last)
	}
	tok, err := c.Password("forgejo/token")
	if err != nil || string(tok) != "value" || !strings.HasSuffix(last, "db.kdbx forgejo/token") {
		t.Fatalf("token %q %v, call %q", tok, err, last)
	}
	if asked != 1 {
		t.Errorf("master password asked %d times", asked)
	}
}

func TestCreateDatabase(t *testing.T) {
	db := t.TempDir() + "/new/keys.kdbx"
	var stdin, line string
	c := &Client{DB: db, Entry: "e", Master: func() ([]byte, error) { t.Error("master asked after creating"); return nil, nil }}
	c.run = func(in []byte, args ...string) ([]byte, []byte, error) {
		stdin, line = string(in), strings.Join(args, " ")
		return []byte("value\n"), nil, nil
	}
	if !c.Missing() {
		t.Fatal("a file that is not there should be missing")
	}
	if err := c.CreateDatabase([]byte("new master pw")); err != nil {
		t.Fatal(err)
	}
	if stdin != "new master pw\nnew master pw\n" || line != "db-create --quiet --set-password "+db {
		t.Errorf("stdin %q, call %q", stdin, line)
	}
	// the calls that follow use the new password without asking
	if _, err := c.Passphrase(); err != nil || stdin != "new master pw\n" {
		t.Errorf("passphrase after creating: %v, stdin %q", err, stdin)
	}
	c.Options = []string{"--key-file", "k"}
	if err := (&Client{DB: db, Options: c.Options}).CreateDatabase([]byte("x")); err == nil {
		t.Error("a database with extra options must not be created here")
	}
}
