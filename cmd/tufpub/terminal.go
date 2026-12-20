package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"strings"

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
	tty, err := openTerminal()
	if err != nil {
		fail(fmt.Errorf("%w (use -plain for a key that is stored in a secret store)", err))
	}
	defer tty.Close()
	first, err := readHidden(tty, fmt.Sprintf("New passphrase for %s (at least %d characters): ", label, tuf.MinPassphrase))
	fail(err)
	if len(first) < tuf.MinPassphrase {
		fail(fmt.Errorf("the passphrase needs at least %d characters", tuf.MinPassphrase))
	}
	second, err := readHidden(tty, "Repeat the passphrase: ")
	fail(err)
	if !bytes.Equal(first, second) {
		fail(fmt.Errorf("the passphrases differ, nothing was written"))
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
