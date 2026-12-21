// Package keepass reads and writes one entry of a KeePassXC database through
// keepassxc-cli: the passphrase of the signing keys as the entry's password,
// the key files as its attachments.
package keepass

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

// Program is the command line client of KeePassXC.
const Program = "keepassxc-cli"

// Client addresses one entry of one database.
type Client struct {
	DB    string // path of the .kdbx file
	Entry string // path of the entry inside the database, e.g. "tufpub/updates"
	// Options are passed to every call, e.g. "--key-file", "/path" or
	// "--no-password" for a database that is opened with a key file alone.
	Options []string
	// Master returns the master password of the database. It is called
	// once; the password is handed to keepassxc-cli on standard input,
	// never as an argument.
	Master func() ([]byte, error)

	master    []byte
	hasMaster bool
	run       func(stdin []byte, args ...string) (stdout, stderr []byte, err error) // nil: execute Program
}

// NeedsMaster reports whether the database is opened with a password.
func (c *Client) NeedsMaster() bool {
	for _, o := range c.Options {
		if o == "--no-password" {
			return false
		}
	}
	return true
}

func execute(stdin []byte, args ...string) ([]byte, []byte, error) {
	cmd := exec.Command(Program, args...)
	var out, errOut bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(stdin), &out, &errOut
	err := cmd.Run()
	if errors.Is(err, exec.ErrNotFound) {
		err = ErrNoProgram
	}
	return out.Bytes(), errOut.Bytes(), err
}

// ErrNoProgram is returned when keepassxc-cli cannot be started.
var ErrNoProgram = errors.New(Program + " is not installed or not in PATH; it comes with KeePassXC (a Flatpak or AppImage of KeePassXC does not put it in PATH)")

// Check reports what is wrong before anything is asked: the program is
// missing, or the database is not a file.
func (c *Client) Check() error {
	if _, err := exec.LookPath(Program); err != nil {
		return ErrNoProgram
	}
	st, err := os.Stat(c.DB)
	switch {
	case err != nil:
		return fmt.Errorf("the KeePassXC database %s cannot be read: %w", c.DB, errors.Unwrap(err))
	case st.IsDir():
		return fmt.Errorf("%s is a directory, not a KeePassXC database (a .kdbx file)", c.DB)
	}
	return nil
}

// Missing reports whether the database file does not exist yet.
func (c *Client) Missing() bool {
	_, err := os.Stat(c.DB)
	return errors.Is(err, os.ErrNotExist)
}

// CreateDatabase creates the database file, protected by a master password
// alone, and uses that password for the calls that follow. The directory is
// created if needed, readable by the owner only.
func (c *Client) CreateDatabase(master []byte) error {
	if !c.Missing() {
		return fmt.Errorf("%s exists already", c.DB)
	}
	if len(c.Options) > 0 {
		return fmt.Errorf("a database that needs more than a master password (TUFPUB_KEEPASS_OPTIONS) has to be created in KeePassXC itself")
	}
	run := c.run
	if run == nil {
		if _, err := exec.LookPath(Program); err != nil {
			return ErrNoProgram
		}
		run = execute
	}
	if err := os.MkdirAll(filepath.Dir(c.DB), 0o700); err != nil {
		return err
	}
	// the new password is asked twice
	stdin := append(append(append([]byte{}, master...), '\n'), append(append([]byte{}, master...), '\n')...)
	if _, errOut, err := run(stdin, "db-create", "--quiet", "--set-password", c.DB); err != nil {
		return fmt.Errorf("%s db-create: %s (%v)", Program, strings.TrimSpace(string(errOut)), err)
	}
	c.master, c.hasMaster = append([]byte{}, master...), true
	return nil
}

// call runs one keepassxc-cli command on the database. extra follows the
// database path on the command line.
func (c *Client) call(command string, flags []string, extra ...string) ([]byte, error) {
	// what can be checked without the master password comes first, so that it
	// is not typed for nothing
	if c.run == nil {
		if err := c.Check(); err != nil {
			return nil, err
		}
	}
	if c.NeedsMaster() && !c.hasMaster {
		if c.Master == nil {
			return nil, fmt.Errorf("the KeePassXC database needs its master password")
		}
		m, err := c.Master()
		if err != nil {
			return nil, err
		}
		c.master, c.hasMaster = m, true
	}
	args := append([]string{command, "--quiet"}, c.Options...)
	args = append(args, flags...)
	args = append(args, c.DB)
	args = append(args, extra...)
	var stdin []byte
	if c.NeedsMaster() {
		stdin = append(append([]byte{}, c.master...), '\n')
	}
	run := c.run
	if run == nil {
		run = execute
	}
	out, errOut, err := run(stdin, args...)
	if errors.Is(err, ErrNoProgram) {
		return nil, err
	}
	if err != nil {
		msg := strings.TrimSpace(string(errOut))
		if msg == "" {
			msg = "wrong master password or key file? (" + err.Error() + ")"
		}
		return nil, fmt.Errorf("%s %s: %s", Program, command, msg)
	}
	return out, nil
}

// Passphrase returns the password of the entry.
func (c *Client) Passphrase() ([]byte, error) {
	return c.Password(c.Entry)
}

// Password returns the password of any entry of the database, for example
// an API token kept next to the keys. The master password is asked once for
// all calls of one Client.
func (c *Client) Password(entry string) ([]byte, error) {
	out, err := c.call("show", []string{"--show-protected", "--attributes", "Password"}, entry)
	if err != nil {
		return nil, err
	}
	p := bytes.TrimRight(out, "\r\n")
	if len(p) == 0 {
		return nil, fmt.Errorf("the KeePassXC entry %s has no password", entry)
	}
	return p, nil
}

// Fields returns the named fields of an entry (UserName, URL, Password, ...),
// in the order asked for; a field without a value is the empty string.
func (c *Client) Fields(entry string, names ...string) ([]string, error) {
	flags := []string{"--show-protected"}
	for _, n := range names {
		flags = append(flags, "--attributes", n)
	}
	out, err := c.call("show", flags, entry)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n"), "\n")
	if len(lines) != len(names) {
		return nil, fmt.Errorf("the KeePassXC entry %s gave %d values for %d fields (a field with a line break?)", entry, len(lines), len(names))
	}
	return lines, nil
}

// Notes returns the notes of an entry, with their line breaks.
func (c *Client) Notes(entry string) (string, error) {
	out, err := c.call("show", []string{"--attributes", "Notes"}, entry)
	return strings.TrimRight(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n"), err
}

// AttachmentOf returns one attachment of any entry, and whether it exists.
func (c *Client) AttachmentOf(entry, name string) ([]byte, bool, error) {
	out, err := c.call("attachment-export", []string{"--stdout"}, entry, name)
	if err != nil && strings.Contains(err.Error(), "Could not find attachment") {
		return nil, false, nil
	}
	return out, err == nil, err
}

// Attachment returns the content of one attachment of the entry.
func (c *Client) Attachment(name string) ([]byte, error) {
	return c.call("attachment-export", []string{"--stdout"}, c.Entry, name)
}

// Exists reports whether the entry is in the database. Any failure other
// than a missing entry, such as a wrong master password, is returned.
func (c *Client) Exists() (bool, error) {
	_, err := c.call("show", nil, c.Entry)
	if err != nil && strings.Contains(err.Error(), "Could not find entry") {
		return false, nil
	}
	return err == nil, err
}

// Create adds the entry with a generated password of length characters,
// creating its groups as needed.
func (c *Client) Create(length int) error {
	group := ""
	for _, part := range strings.Split(path.Dir(c.Entry), "/") {
		if part == "." || part == "" {
			continue
		}
		group = path.Join(group, part)
		if _, err := c.call("mkdir", nil, group); err != nil && !strings.Contains(err.Error(), "already exists") {
			return err
		}
	}
	_, err := c.call("add", []string{"--generate", "--length", fmt.Sprint(length)}, c.Entry)
	return err
}

// Attach stores file as the attachment name of the entry.
func (c *Client) Attach(name, file string) error {
	_, err := c.call("attachment-import", nil, c.Entry, name, file)
	return err
}
