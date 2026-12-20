package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"

	"tufpub/internal/tuf"
)

// openTerminal opens the controlling terminal. Passphrases and confirmations
// are read from it and not from standard input, so they still work when a key
// is piped in, and a pipe cannot answer them by accident.
func openTerminal() (*os.File, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("no terminal to ask on: %w", err)
	}
	return tty, nil
}

func readHidden(tty *os.File, prompt string) ([]byte, error) {
	fmt.Fprint(tty, prompt)
	p, err := term.ReadPassword(int(tty.Fd()))
	fmt.Fprintln(tty)
	return p, err
}

// askPassphrase returns the function that asks for the passphrase of the
// key file named label.
func askPassphrase(label string) func() ([]byte, error) {
	return func() ([]byte, error) {
		tty, err := openTerminal()
		if err != nil {
			return nil, fmt.Errorf("%s is encrypted: %w", label, err)
		}
		defer tty.Close()
		return readHidden(tty, "Passphrase for "+label+": ")
	}
}

// newPassphrase asks twice for the passphrase of a new key file.
func newPassphrase(label string) []byte {
	return newSecret("passphrase", label, minPassphrase)
}

// The shortest lengths accepted for a new passphrase and for the master
// password of a new database; loadLimits takes them from tufpub.json.
var minPassphrase, minMaster = tuf.MinPassphrase, tuf.FloorPassphrase

// loadLimits reads min_passphrase and min_master_password of the repository.
func loadLimits(dir string) {
	cfg, err := tuf.Repo{Dir: dir}.LoadConfig()
	fail(err)
	minPassphrase, minMaster = cfg.MinPassphrase, cfg.MinMasterPassword
}

// newMasterPassword asks twice for the master password of a new database.
// Its default minimum is lower than for key files, because many people have a
// master password they know by heart; below the length asked for key files a
// note is printed.
func newMasterPassword(db string) []byte {
	p := newSecret("master password", "the new KeePassXC database "+db, minMaster)
	if utf8.RuneCount(p) < tuf.MinPassphrase {
		fmt.Printf("note: this master password is shorter than %d characters; it protects the keys and their passphrase\n", tuf.MinPassphrase)
	}
	return p
}

// newSecret asks twice for a new secret of at least min characters.
func newSecret(kind, label string, min int) []byte {
	tty, err := openTerminal()
	if err != nil {
		fail(fmt.Errorf("%w (use -plain for a key that is stored in a secret store)", err))
	}
	defer tty.Close()
	first, err := readHidden(tty, fmt.Sprintf("New %s for %s (at least %d characters): ", kind, label, min))
	fail(err)
	if utf8.RuneCount(first) < min {
		fail(fmt.Errorf("the %s needs at least %d characters", kind, min))
	}
	second, err := readHidden(tty, fmt.Sprintf("Repeat the %s: ", kind))
	fail(err)
	if !bytes.Equal(first, second) {
		fail(fmt.Errorf("the two entries differ, nothing was written"))
	}
	return first
}

// confirm asks a question on the terminal and returns the trimmed answer.
// Without a terminal it reads standard input, unless that carries the key.
func confirm(prompt string, stdinTaken bool) string {
	in := os.Stdin
	if tty, err := openTerminal(); err == nil {
		defer tty.Close()
		fmt.Fprint(tty, prompt)
		in = tty
	} else if stdinTaken {
		fail(fmt.Errorf("the confirmation cannot be asked: the key comes from standard input and there is no terminal; add -yes after checking with -dry-run"))
	} else {
		fmt.Print(prompt)
	}
	answer, _ := bufio.NewReader(in).ReadString('\n')
	return strings.TrimSpace(answer)
}
