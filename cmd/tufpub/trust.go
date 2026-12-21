package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"tufpub/internal/tuf"
)

// rootEnv names the variable that gives the sha256 of the first root version
// a repository has to start from. A workflow sets it, because it has no
// memory of earlier runs.
const rootEnv = "TUFPUB_ROOT_SHA256"

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// quietTrust keeps the note about a newly remembered root off the screen,
// for the menu, which shows the root in its panel instead.
var quietTrust bool

// rootsFile is where the trusted first root of every repository this machine
// has worked with is remembered: <user config>/tufpub/roots.json, a list of
// directory and sha256. It lies outside the repositories on purpose: who can
// write to a repository cannot change what it is checked against.
func rootsFile() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "tufpub", "roots.json"), nil
}

func loadRoots() (map[string]string, error) {
	roots := map[string]string{}
	file, err := rootsFile()
	if err != nil {
		return roots, err
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return roots, nil
	}
	if err != nil {
		return roots, err
	}
	if err := json.Unmarshal(data, &roots); err != nil {
		return roots, fmt.Errorf("%s cannot be read: %w", file, err)
	}
	return roots, nil
}

func saveRoots(roots map[string]string) error {
	file, err := rootsFile()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(roots, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	// written next to the file and moved over it, so that a crash leaves the old list
	tmp := file + ".new"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// repoKey is the name a repository is remembered under: its directory,
// absolute and without symbolic links.
func repoKey(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

// strictTrust reports a run that must not decide by itself which root to
// trust: a workflow. There the hash has to be given.
func strictTrust() bool {
	return os.Getenv("CI") != "" || os.Getenv("TUFPUB_STRICT") != ""
}

// checkRoot is tuf.CheckRoot: it compares the first root of a repository
// with the one given in $TUFPUB_ROOT_SHA256, else with the one remembered for
// its directory. A repository seen for the first time is remembered.
func checkRoot(dir, sum string) error {
	key := repoKey(dir)
	differs := func(want, from string) error {
		return fmt.Errorf("metadata/1.root.json of %s is not the root %s (sha256 %s, expected %s). "+
			"Everything in this repository is checked against that file, so nothing is signed or transferred. "+
			"If you did not replace the root yourself, go back to the last state you trust (git log, git diff). "+
			"If you did: tufpub verify -repo %s -trust-root", key, from, sum, want, dir)
	}
	if want := strings.ToLower(strings.TrimSpace(os.Getenv(rootEnv))); want != "" {
		if !sha256Hex.MatchString(want) {
			return fmt.Errorf("$%s must be the sha256 of metadata/1.root.json: 64 hexadecimal digits", rootEnv)
		}
		if want != sum {
			return differs(want, "given in $"+rootEnv)
		}
		return nil
	}
	roots, err := loadRoots()
	if err != nil {
		return err
	}
	if want := roots[key]; want != "" {
		if want != sum {
			return differs(want, "this machine remembers for it")
		}
		return nil
	}
	if strictTrust() {
		return fmt.Errorf("no trusted root is known for %s: set $%s to the sha256 of its metadata/1.root.json (tufpub verify prints it on the machine that signs)", key, rootEnv)
	}
	roots[key] = sum
	if err := saveRoots(roots); err != nil {
		return fmt.Errorf("the root of %s cannot be remembered: %w", key, err)
	}
	if !quietTrust {
		fmt.Fprintf(os.Stderr, "tufpub: first contact with %s. Its root is remembered (sha256 %s);\n"+
			"        from now on this machine refuses the repository if metadata/1.root.json is another file.\n", key, sum)
	}
	return nil
}

// trustRoot replaces the root remembered for a repository by the one it has
// now, after the user typed the start of its hash.
func trustRoot(r tuf.Repo) {
	hook := tuf.CheckRoot
	tuf.CheckRoot = nil
	chain, err := r.Verify()
	tuf.CheckRoot = hook
	fail(err)
	key := repoKey(r.Dir)
	roots, err := loadRoots()
	fail(err)
	switch old := roots[key]; old {
	case chain.RootSHA256:
		fmt.Println("This root is the remembered one already.")
		return
	case "":
		fmt.Println("No root is remembered for " + key + " yet.")
	default:
		fmt.Println("Remembered so far: sha256 " + old)
	}
	fmt.Println("In the repository: sha256 " + chain.RootSHA256)
	fmt.Println("Do this only if you replaced the root yourself, or compared the hash with the person who did.")
	if confirm("Type the first 8 characters of the new hash to trust it: ", false) != chain.RootSHA256[:8] {
		fail(errors.New("not confirmed, nothing was changed"))
	}
	roots[key] = chain.RootSHA256
	fail(saveRoots(roots))
	fmt.Println("Remembered.")
}

// runVerify is the command "verify".
func runVerify(r tuf.Repo, publishable bool) {
	chain, err := r.Verify()
	fail(err)
	fmt.Println("Verified")
	fmt.Printf("  %-11s sha256 %s (metadata/1.root.json)\n", "Trusted root", chain.RootSHA256)
	fmt.Printf("  %-11s version %d, every version signed by the keys of the one before\n", "Root", chain.Root)
	row := func(role string, version int64) {
		if version > 0 {
			fmt.Printf("  %-11s version %d, signed by keys of the root\n", role, version)
		} else {
			fmt.Printf("  %-11s none yet\n", role)
		}
	}
	row("Targets", chain.Targets)
	row("Snapshot", chain.Snapshot)
	row("Timestamp", chain.Timestamp)
	if why := chain.Incomplete(); why != "" {
		fmt.Println("\nNot ready to be published: " + why + ".")
		if publishable {
			if cleanup != nil {
				cleanup()
			}
			os.Exit(1)
		}
		return
	}
	fmt.Println("\nComplete: every role is signed and describes the newest version of the one below it.")
}
