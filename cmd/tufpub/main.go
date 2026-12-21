// Command tufpub maintains a TUF repository for Joomla extension updates.
//
// Status: proof of concept, not production-ready.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"

	"tufpub/internal/forgejo"
	"tufpub/internal/joomla"
	"tufpub/internal/keepass"
	"tufpub/internal/tuf"
)

// Version is set by scripts/build.sh (git describe).
var Version = "dev"

const usage = `tufpub - TUF metadata for Joomla extension updates (proof of concept)

Usage: tufpub                    menu on the terminal (same as "tufpub ui")
       tufpub <command> [options]

  ui                  menu: state of the repository, and the commands below with their values asked for
  setup               new repository in one step: create all keys in -keys and the root metadata
  publish             release in one step: fetch, check, confirm, sign targets, snapshot and timestamp
  keygen     <name>   write <name>.key (private, encrypted with a passphrase) and <name>.pub (public)
  passwd     <file>   change the passphrase of a private key file
  init                create root metadata for a new repository
  root                write the next root version (replace keys, change threshold, renew)
  root-sign           add one more signature to the newest root version
  join                create the keys of one more signer; a root key holder then adds them with root -add-...
  cosign              add your signature to the newest targets version another signer published
  signers             list the key IDs the newest root trusts for every role
  targets             add or remove targets and sign the next targets version
  fetch               download a published release (ZIP, changelog.xml, package.json) from Forgejo
  release             check an extension archive, show what would be published, and sign it
  withdraw   <path>   take a published archive back
  changelog           replace the published changelog.xml of an extension by an edited one
  renew               sign snapshot and timestamp again in one step
  deploy              transfer the repository to the update host with its scripts/deploy.sh
  snapshot            sign the next snapshot version
  timestamp           sign timestamp.json (also used for the daily refresh)
  list                list the published files: archives, updates.xml and changelog.xml
  verify              check every signature from the first root on, as a client would; exit 1 if one fails
  status              show version and expiry of every role; exit 1 if something needs attention
  version             print the version of this program

Run "tufpub <command> -h" for the options of a command.
With -keys <dir> (or $TUFPUB_KEYS) the keys are taken from <dir>/<role>.key, and
release, withdraw, changelog and targets sign snapshot and timestamp as well.
With -keepass-db and -keepass-entry (or $TUFPUB_KEEPASS_DB, $TUFPUB_KEEPASS_ENTRY)
the passphrase of the keys comes from that KeePassXC entry; without -keys the
keys are read from its attachments too. Only the master password is typed.
With -keepass-token (or $TUFPUB_KEEPASS_TOKEN_ENTRY) the Forgejo API token is the
password of that entry of the same database, unless $FORGEJO_TOKEN is set.
Private keys are read from a file, or from standard input when the path is "-".
The passphrase of an encrypted key is asked on the terminal, never read from
standard input or the environment. "keygen -plain" writes an unencrypted key
for a scheduled job that takes it from a secret store.
Lifetimes default to tufpub.json in the repository (expiry_days), else to
root 365, targets 180, snapshot 14, timestamp 7 days.
"targets" without -add or -remove re-signs the targets and applies the
retention mode, so the mode can be switched at any time.
Every command that signs targets rewrites updates.xml of each extension from
the signed data and stores published files below <repo>/targets.
`

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

// cleanup, if set, runs before the program stops with an error.
var cleanup func()

func fail(err error) {
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		fmt.Fprintln(os.Stderr, "tufpub:", err)
		os.Exit(1)
	}
}

func pubKeys(paths list) []ed25519.PublicKey {
	var keys []ed25519.PublicKey
	for _, p := range paths {
		k, err := tuf.ReadPublicKey(p)
		fail(err)
		keys = append(keys, k)
	}
	return keys
}

// keysDir is the value of -keys: the directory that holds <role>.key.
var keysDir string

// KeePassXC: database and entry that hold the passphrase of the keys and,
// as attachments, the key files (-keepass-db, -keepass-entry).
var (
	kpDB, kpEntry string
	kpToken       string // entry whose password is the Forgejo API token (-keepass-token)
	kpDeploy      string // entry with target and login of the update host (-keepass-deploy)
	kp            *keepass.Client
	kpAsked       bool // the passphrase of the entry was fetched already
)

// inKeePass marks a key that is read from an attachment of the entry.
const inKeePass = "keepass:"

// keepassClient returns the client for the configured entry, or nil.
func keepassClient() *keepass.Client {
	if kpEntry == "" && (kpDB == "" || kpToken != "" || kpDeploy != "") {
		return nil // no KeePassXC, or only the API token comes from it
	}
	if kpDB == "" {
		fail(fmt.Errorf("KeePassXC needs both the database and the entry (-keepass-db, -keepass-entry)"))
	}
	return keepassDB()
}

// keepassDB returns the one client for the database, so that its master
// password is asked once, whatever is read from it.
func keepassDB() *keepass.Client {
	if kp == nil || kp.DB != kpDB || kp.Entry != kpEntry {
		kp, kpAsked = &keepass.Client{DB: kpDB, Entry: kpEntry, Options: strings.Fields(os.Getenv("TUFPUB_KEEPASS_OPTIONS")),
			Master: func() ([]byte, error) {
				tty, err := openTerminal()
				if err != nil {
					return nil, fmt.Errorf("the KeePassXC database needs its master password: %w", err)
				}
				defer tty.Close()
				return readHidden(tty, "Master password of "+kpDB+": ")
			}}, false
	}
	return kp
}

// forgejoToken returns the API token for Forgejo: $FORGEJO_TOKEN if set, else
// the password of the KeePassXC entry named with -keepass-token, else none.
func forgejoToken() string {
	if t := os.Getenv("FORGEJO_TOKEN"); t != "" || kpToken == "" {
		return t
	}
	if kpDB == "" {
		fail(fmt.Errorf("-keepass-token needs the database it is in (-keepass-db)"))
	}
	t, err := keepassDB().Password(kpToken)
	fail(err)
	return string(t)
}

// keyFor returns the key to sign role with: the file named with -key or
// -sign, else <keys>/<role>.key, else the attachment <role>.key of the
// KeePassXC entry, else nothing.
func keyFor(role, explicit string) string {
	switch {
	case explicit != "":
		return explicit
	case keysDir != "":
		return filepath.Join(keysDir, role+".key")
	case keepassClient() != nil:
		return inKeePass + role + ".key"
	}
	return ""
}

// haveKey reports whether the key named by keyFor can be expected to exist.
func haveKey(path string) bool {
	if strings.HasPrefix(path, inKeePass) {
		return true
	}
	_, err := os.Stat(path)
	return path != "" && err == nil
}

// passphrases holds the passphrases used during this run. Keys that share
// a passphrase are opened without asking again.
var passphrases [][]byte

// privKey loads a private key: from a file, from standard input ("-") or
// from KeePassXC. The passphrase of an encrypted key is taken from KeePassXC
// if that is configured, else asked on the terminal.
func privKey(path string) ed25519.PrivateKey {
	if path == "" {
		fail(fmt.Errorf("option -key or -keys is required, or a KeePassXC entry that holds the keys"))
	}
	var raw []byte
	var err error
	label := path
	switch {
	case strings.HasPrefix(path, inKeePass):
		name := strings.TrimPrefix(path, inKeePass)
		label = name + " in KeePassXC"
		raw, err = keepassClient().Attachment(name)
	case path == "-":
		label = "the key on standard input"
		raw, err = io.ReadAll(io.LimitReader(os.Stdin, 4096))
	default:
		raw, err = os.ReadFile(path)
	}
	fail(err)
	if !tuf.IsEncryptedKey(raw) {
		k, err := tuf.ReadPrivateKey("-", bytes.NewReader(raw), nil)
		fail(err)
		return k
	}
	if c := keepassClient(); c != nil && !kpAsked {
		p, err := c.Passphrase()
		fail(err)
		passphrases, kpAsked = append(passphrases, p), true
	}
	for _, known := range passphrases {
		k, err := tuf.DecryptKey(raw, known)
		if err == nil {
			return k
		} else if !errors.Is(err, tuf.ErrPassphrase) {
			fail(err)
		}
	}
	typed, err := askPassphrase(label)()
	fail(err)
	k, err := tuf.DecryptKey(raw, typed)
	fail(err)
	passphrases = append(passphrases, typed)
	return k
}

// finish signs snapshot and timestamp after the targets were signed, if
// -keys names where their keys are, and prints what was signed and written.
// extra are further rows of the "Signed" block, files the changes below
// <repo>/targets as pairs of what happened and the path.
func finish(r tuf.Repo, extra, files [][2]string) {
	roles := []string{tuf.Targets}
	snapshot, timestamp := keyFor(tuf.Snapshot, ""), keyFor(tuf.Timestamp, "")
	next := "Run tufpub snapshot, then tufpub timestamp: their keys are not at hand."
	if haveKey(snapshot) && haveKey(timestamp) {
		_, err := r.WriteSnapshot(privKey(snapshot), lifetime(r, tuf.Snapshot, 0))
		fail(err)
		_, err = r.WriteTimestamp(privKey(timestamp), lifetime(r, tuf.Timestamp, 0))
		fail(err)
		roles = append(roles, tuf.Snapshot, tuf.Timestamp)
		next = "All roles are signed. Commit and push, or transfer to the update host."
	}
	printSigned(r, roles, extra, files, next)
}

// printSigned prints the overview after signing: the roles with version and
// end of validity, the changed files, and what to do next.
func printSigned(r tuf.Repo, roles []string, extra, files [][2]string, next string) {
	status, err := r.Status()
	fail(err)
	fmt.Println("\nSigned")
	for _, role := range roles {
		for _, st := range status {
			if st.Role != role {
				continue
			}
			file := fmt.Sprintf("%d.%s.json", st.Version, role)
			if role == tuf.Timestamp {
				file = "timestamp.json"
			}
			fmt.Printf("  %-11s version %-4d valid until %s   metadata/%s\n",
				strings.ToUpper(role[:1])+role[1:], st.Version, st.Expires.Format("2006-01-02"), file)
		}
	}
	for _, row := range extra {
		fmt.Printf("  %-11s %s\n", row[0], row[1])
	}
	if len(files) > 0 {
		fmt.Println("\nFiles in targets/")
		for _, f := range files {
			fmt.Printf("  %-11s %s\n", f[0], f[1])
		}
	}
	// everything the new targets version changes, also outside the extension that was worked on
	if ch, err := r.TargetsChange(); err == nil && len(roles) > 0 && roles[0] == tuf.Targets && ch.Version > 0 {
		fmt.Printf("\nSigned list of files, version %d compared with version %d\n", ch.Version, ch.Version-1)
		if len(ch.Added)+len(ch.Changed)+len(ch.Removed) == 0 {
			fmt.Println("  no file added, changed or removed")
		}
		for _, group := range []struct {
			label string
			paths []string
		}{{"Added", ch.Added}, {"Changed", ch.Changed}, {"Removed", ch.Removed}} {
			for _, p := range group.paths {
				fmt.Printf("  %-11s %s\n", group.label, p)
			}
		}
	}
	fmt.Println("\nNext")
	fmt.Println("  " + next)
}

// roleKeyID finds the key of role that which names: a public key file, or
// the beginning of a key ID.
func roleKeyID(r tuf.Repo, role, which string) string {
	ids, err := r.RoleKeys(role)
	fail(err)
	if _, err := os.Stat(which); err == nil {
		pub, err := tuf.ReadPublicKey(which)
		fail(err)
		_, id, err := tuf.LegacyKey(pub)
		fail(err)
		return id
	}
	var found []string
	for _, id := range ids {
		if len(which) >= 6 && strings.HasPrefix(id, strings.ToLower(which)) {
			found = append(found, id)
		}
	}
	if len(found) != 1 {
		fail(fmt.Errorf("%q is neither a public key file nor the beginning (6 characters or more) of one key ID of role %s; its keys are:\n  %s",
			which, role, strings.Join(ids, "\n  ")))
	}
	return found[0]
}

// shortIDs shows key IDs the way status and keygen print them, shortened.
func shortIDs(ids []string) string {
	short := make([]string, len(ids))
	for i, id := range ids {
		short[i] = id[:min(12, len(id))]
	}
	return fmt.Sprintf("%d key(s): %s", len(ids), strings.Join(short, ", "))
}

// doFetch downloads a release into out and prints what it got.
func doFetch(r tuf.Repo, server, source, tag, asset, out string, pre bool) {
	cfg, err := r.LoadConfig()
	fail(err)
	if server == "" {
		server = cfg.Server
	}
	if server == "" {
		fail(fmt.Errorf("option -server is required, or server in tufpub.json"))
	}
	got, err := forgejo.Fetch(forgejo.Options{Server: server, Repo: source, Tag: tag,
		Token: forgejoToken(), Asset: asset, PreRelease: pre, Out: out, TagSigners: cfg.TagSigners})
	fail(err)
	fmt.Printf("Downloaded from %s, tag %s\n", source, tag)
	if got.Commit != "" {
		fmt.Printf("  %-11s signed by %s\n  %-11s %s\n", "Tag", got.Signer, "Commit", got.Commit)
	} else {
		fmt.Printf("  %-11s signature NOT checked\n  %-11s (tufpub.json of the repository lists no tag_signers)\n", "Tag", "")
	}
	width := 0
	for _, f := range got.Files {
		width = max(width, len(f.Name))
	}
	for i, f := range got.Files {
		label := ""
		if i == 0 {
			label = "Files"
		}
		fmt.Printf("  %-11s %-*s  %9s\n  %-11s   sha256 %s\n", label, width, f.Name, byteSize(f.Size), "", f.SHA256)
	}
}

// byteSize writes a number of bytes the way a file manager does.
func byteSize(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d B", n)
	case n < 1000*1000:
		return fmt.Sprintf("%.1f kB", float64(n)/1000)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/1000/1000)
}

// lifetime returns the -days value, or the configured default for role.
func lifetime(r tuf.Repo, role string, flagDays int) int {
	if flagDays > 0 {
		return flagDays
	}
	cfg, err := r.LoadConfig()
	fail(err)
	return cfg.ExpiryDays[role]
}

// signTargets signs the next targets version. It regenerates every
// updates.xml and stores the added and regenerated files below <repo>/targets.
func signTargets(r tuf.Repo, u tuf.TargetsUpdate, retention, key string, days int) {
	cfg, err := r.LoadConfig()
	fail(err)
	if u.Retention = retention; u.Retention == "" {
		u.Retention = cfg.Retention
	}
	u.Days = lifetime(r, tuf.Targets, days)
	derive := joomla.Derive(cfg.BaseURL)
	var derived []tuf.Target
	u.Derive = func(infos []tuf.TargetInfo) ([]tuf.Target, error) {
		var err error
		derived, err = derive(infos)
		return derived, err
	}
	_, res, err := r.UpdateTargets(u, privKey(keyFor(tuf.Targets, key)))
	fail(err)
	for _, t := range append(u.Add, derived...) {
		file := filepath.Join(r.Dir, "targets", filepath.FromSlash(t.Path))
		fail(os.MkdirAll(filepath.Dir(file), 0o755))
		fail(os.WriteFile(file, t.Data, 0o644))
	}
	var files [][2]string
	for _, t := range u.Add {
		files = append(files, [2]string{"Written", t.Path})
	}
	for _, t := range derived {
		files = append(files, [2]string{"Rewritten", t.Path})
	}
	for _, p := range res.Removed {
		files = append(files, [2]string{"Removed", p})
	}
	for _, p := range res.Archived {
		files = append(files, [2]string{"Archived", p})
	}
	for _, p := range res.Unarchived {
		files = append(files, [2]string{"Unarchived", p})
	}
	finish(r, [][2]string{{"Retention", u.Retention}}, files)
}

// updateSources changes <repo>/sources.json, the unsigned note of where each
// archive came from. A deployment uses it to download archives that are not
// stored in the repository; what it downloads is checked against the signed
// hash, so the file needs no signature of its own.
func updateSources(r tuf.Repo, change func(map[string]forgejo.Source)) {
	file := filepath.Join(r.Dir, "sources.json")
	m := map[string]forgejo.Source{}
	data, err := os.ReadFile(file)
	if err == nil {
		fail(json.Unmarshal(data, &m))
	} else if !os.IsNotExist(err) {
		fail(err)
	}
	before := len(m)
	change(m)
	if len(m) == 0 && before == 0 && err != nil {
		return // nothing recorded and no file yet
	}
	out, err := json.MarshalIndent(m, "", "  ")
	fail(err)
	fail(os.WriteFile(file, append(out, '\n'), 0o644))
}

// publishedFile returns the content of a published target from <repo>/targets,
// or nil if path is not a target. The local copy must match the signed hash.
func publishedFile(r tuf.Repo, infos []tuf.TargetInfo, path string) []byte {
	for _, in := range infos {
		if in.Path != path {
			continue
		}
		data, err := os.ReadFile(filepath.Join(r.Dir, "targets", filepath.FromSlash(path)))
		if err != nil {
			fail(fmt.Errorf("%s is published, but its file is not in <repo>/targets: %w", path, err))
		}
		if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != in.SHA256 {
			fail(fmt.Errorf("targets/%s differs from the signed version; restore the published file first", path))
		}
		return data
	}
	return nil
}

func printPlan(r tuf.Repo, p joomla.Plan, baseURL string, add []tuf.Target, changelog []string) {
	m, s := p.Manifest, p.Settings
	row := func(label, format string, a ...any) {
		fmt.Printf("  %-11s "+format+"\n", append([]any{label}, a...)...)
	}
	fmt.Println("Release")
	kind := fmt.Sprintf("%s, element %s", m.Type, m.Element)
	if m.Folder != "" {
		kind += ", folder " + m.Folder
	}
	row("Extension", "%s", s.Name)
	row("", "%s, client %s", kind, m.Client)
	if p.Previous != nil {
		row("Version", "%s  (newest published: %s)", m.Version, p.Previous.Attributes.Version)
	} else {
		row("Version", "%s  (first release of this extension)", m.Version)
	}
	row("Joomla", "%s  (targetplatform %s)", strings.Join(s.Joomla, ", "), joomla.TargetPlatform(s.Joomla))
	row("PHP", "%s or newer", s.PHPMinimum)
	row("Archive", "%s", count(len(p.Files), "file"))
	if p.Previous != nil {
		old, err := os.ReadFile(filepath.Join(r.Dir, "targets", filepath.FromSlash(p.Previous.Path)))
		if err != nil {
			row("", "(no file comparison: %s is not in <repo>/targets)", p.Previous.Path)
		} else if _, before, err := joomla.ReadManifest(old); err == nil {
			added, removed := joomla.DiffFiles(before, p.Files)
			row("", "compared with %s: %d added, %d removed", p.Previous.Attributes.Version, len(added), len(removed))
			for _, f := range added {
				row("", "+ %s", f)
			}
			for _, f := range removed {
				row("", "- %s", f)
			}
		}
	}
	if len(changelog) > 0 {
		row("Changelog", "adds %s", strings.Join(changelog, ", "))
	}

	fmt.Printf("\nWill be published under %s/%s/\n", strings.TrimSuffix(baseURL, "/"), s.Path)
	withChangelog := false
	short := func(path string) string { return strings.TrimPrefix(path, s.Path+"/") }
	width := len("updates.xml")
	for _, t := range add {
		width = max(width, len(short(t.Path)))
	}
	for _, t := range add {
		label := "New"
		if strings.HasSuffix(t.Path, "/changelog.xml") {
			withChangelog = true
			if publishedBefore(r, t.Path) {
				label = "Rewritten"
			}
		}
		row(label, "%-*s  %9s", width, short(t.Path), byteSize(int64(len(t.Data))))
	}
	label := "New"
	if publishedBefore(r, s.Path+"/updates.xml") {
		label = "Rewritten"
	}
	row(label, "updates.xml")
	warnings := append(p.Warnings, p.AddressWarnings(baseURL, withChangelog)...)
	if len(warnings) > 0 {
		fmt.Println()
	}
	for _, w := range warnings {
		fmt.Println("WARNING: " + w)
	}
}

// publishedBefore reports whether path is already in <repo>/targets.
func publishedBefore(r tuf.Repo, path string) bool {
	_, err := os.Stat(filepath.Join(r.Dir, "targets", filepath.FromSlash(path)))
	return err == nil
}

func printRoot(st tuf.RootStatus) {
	fmt.Printf("root version %d: %d of %d signatures by its own keys", st.Version, st.Have, st.Need)
	if st.Version > 1 {
		fmt.Printf(", %d of %d by the keys of version %d", st.PreviousHave, st.Previous, st.Version-1)
	}
	if st.Complete() {
		fmt.Println(" - complete")
	} else {
		fmt.Println(" - INCOMPLETE, do not publish yet")
	}
}

func main() {
	if len(os.Args) < 2 {
		// without a command: the menu, if there is a terminal to show it on
		if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		run("ui", nil)
		return
	}
	run(os.Args[1], os.Args[2:])
}

// run executes one command; "publish" calls it again for "release".
func run(cmd string, args []string) {
	fs := flag.NewFlagSet("tufpub "+cmd, flag.ExitOnError)
	dir := fs.String("repo", ".", "repository directory (contains metadata/)")
	fs.StringVar(&keysDir, "keys", os.Getenv("TUFPUB_KEYS"),
		"directory with root.key, targets.key, snapshot.key and timestamp.key (default: $TUFPUB_KEYS); replaces -key, and commands that sign targets then sign snapshot and timestamp too")
	if kpDB == "" {
		kpDB = os.Getenv("TUFPUB_KEEPASS_DB")
	}
	if kpEntry == "" {
		kpEntry = os.Getenv("TUFPUB_KEEPASS_ENTRY")
	}
	if kpToken == "" {
		kpToken = os.Getenv("TUFPUB_KEEPASS_TOKEN_ENTRY")
	}
	if kpDeploy == "" {
		kpDeploy = os.Getenv("TUFPUB_KEEPASS_DEPLOY_ENTRY")
	}
	fs.StringVar(&kpDeploy, "keepass-deploy", kpDeploy,
		"entry in the KeePassXC database with target and login of the update host, used by deploy (default: $TUFPUB_KEEPASS_DEPLOY_ENTRY)")
	fs.StringVar(&kpToken, "keepass-token", kpToken,
		"entry in the KeePassXC database whose password is the Forgejo API token, used when $FORGEJO_TOKEN is not set (default: $TUFPUB_KEEPASS_TOKEN_ENTRY)")
	fs.StringVar(&kpDB, "keepass-db", kpDB, "KeePassXC database with the passphrase of the keys (default: $TUFPUB_KEEPASS_DB)")
	fs.StringVar(&kpEntry, "keepass-entry", kpEntry,
		"entry in that database: its password is the passphrase; without -keys the keys are read from its attachments <role>.key (default: $TUFPUB_KEEPASS_ENTRY)")

	tuf.CheckRoot = checkRoot
	switch cmd {
	case "version", "-version", "--version":
		fmt.Println("tufpub", Version)

	case "keygen":
		plain := fs.Bool("plain", false, "store the private key unencrypted (for a key kept in a secret store)")
		fail(fs.Parse(args))
		loadLimits(*dir)
		if fs.NArg() != 1 {
			fail(fmt.Errorf("keygen needs exactly one name"))
		}
		for _, ext := range []string{".key", ".pub"} {
			if _, err := os.Stat(fs.Arg(0) + ext); err == nil {
				fail(fmt.Errorf("%s%s exists already", fs.Arg(0), ext))
			}
		}
		var passphrase []byte
		if !*plain {
			passphrase = newPassphrase(fs.Arg(0) + ".key")
		}
		id, err := tuf.GenerateKey(fs.Arg(0), passphrase)
		fail(err)
		fmt.Printf("wrote %s.key and %s.pub, key ID %s\n", fs.Arg(0), fs.Arg(0), id)
		if *plain {
			fmt.Printf("%s.key is NOT encrypted: move it into a secret store and delete the file\n", fs.Arg(0))
		}

	case "passwd":
		plain := fs.Bool("plain", false, "remove the passphrase and store the key unencrypted")
		fail(fs.Parse(args))
		loadLimits(*dir)
		if fs.NArg() != 1 || fs.Arg(0) == "-" {
			fail(fmt.Errorf("passwd needs exactly one key file"))
		}
		k := privKey(fs.Arg(0))
		var passphrase []byte
		if c := keepassClient(); c != nil && !*plain {
			// the passphrase kept in KeePassXC, so the key opens like the others
			var err error
			passphrase, err = c.Passphrase()
			fail(err)
		} else if !*plain {
			passphrase = newPassphrase(fs.Arg(0))
		}
		fail(tuf.RewriteKey(fs.Arg(0), k, passphrase))
		if *plain {
			fmt.Printf("%s is now NOT encrypted\n", fs.Arg(0))
		} else {
			fmt.Printf("%s is encrypted with the new passphrase\n", fs.Arg(0))
		}

	case "init":
		var root, targets, snapshot, timestamp, signers list
		fs.Var(&root, "root", "public key file for the root role (repeatable)")
		fs.Var(&targets, "targets", "public key file for the targets role (repeatable)")
		fs.Var(&snapshot, "snapshot", "public key file for the snapshot role (repeatable)")
		fs.Var(&timestamp, "timestamp", "public key file for the timestamp role (repeatable)")
		fs.Var(&signers, "sign", "private root key file (repeatable, at least the threshold)")
		threshold := fs.Int("root-threshold", 1, "number of root signatures required")
		days := fs.Int("days", 0, "lifetime of the root metadata in days")
		fail(fs.Parse(args))
		if len(signers) == 0 && keyFor(tuf.Root, "") != "" {
			signers = list{keyFor(tuf.Root, "")}
		}
		if keysDir != "" { // public keys that are not named come from the keys directory
			for role, l := range map[string]*list{tuf.Root: &root, tuf.Targets: &targets, tuf.Snapshot: &snapshot, tuf.Timestamp: &timestamp} {
				if len(*l) == 0 {
					*l = list{filepath.Join(keysDir, role+".pub")}
				}
			}
		}
		var privs []ed25519.PrivateKey
		for _, s := range signers {
			privs = append(privs, privKey(s))
		}
		fail(tuf.Repo{Dir: *dir}.Init(tuf.InitOptions{
			Keys: map[string][]ed25519.PublicKey{
				tuf.Root: pubKeys(root), tuf.Targets: pubKeys(targets),
				tuf.Snapshot: pubKeys(snapshot), tuf.Timestamp: pubKeys(timestamp),
			},
			RootThreshold: *threshold,
			Expiry:        tuf.Expiry{tuf.Root: lifetime(tuf.Repo{Dir: *dir}, tuf.Root, *days)},
		}, privs))
		fmt.Println("wrote metadata/1.root.json")

	case "targets":
		var add, custom, remove list
		fs.Var(&add, "add", "target to add as <path>=<file> (repeatable)")
		fs.Var(&custom, "custom", "signed attributes as <path>=<json object> (repeatable)")
		fs.Var(&remove, "remove", "target path to remove (repeatable)")
		key := fs.String("key", "", "private targets key file, or - for standard input")
		days := fs.Int("days", 0, "lifetime in days")
		retention := fs.String("retention", "", "what to do with superseded versions: all, archive or prune (default: tufpub.json, else all)")
		fail(fs.Parse(args))
		attrs := map[string]map[string]any{}
		for _, c := range custom {
			path, raw, ok := strings.Cut(c, "=")
			if !ok {
				fail(fmt.Errorf("-custom %q: expected <path>=<json object>", c))
			}
			var obj map[string]any
			fail(json.Unmarshal([]byte(raw), &obj))
			attrs[path] = obj
		}
		var list []tuf.Target
		for _, a := range add {
			path, file, ok := strings.Cut(a, "=")
			if !ok {
				fail(fmt.Errorf("-add %q: expected <path>=<file>", a))
			}
			data, err := os.ReadFile(file)
			fail(err)
			list = append(list, tuf.Target{Path: path, Data: data, Custom: attrs[path]})
			delete(attrs, path)
		}
		for path := range attrs {
			fail(fmt.Errorf("-custom given for %q, which is not added", path))
		}
		signTargets(tuf.Repo{Dir: *dir}, tuf.TargetsUpdate{Add: list, Remove: remove}, *retention, *key, *days)

	case "fetch":
		server := fs.String("server", "", "address of the Forgejo server, https://... (default: server in tufpub.json)")
		source := fs.String("source", "", "repository of the extension as owner/name")
		tag := fs.String("tag", "", "tag of the published release")
		out := fs.String("out", "", "directory for the downloaded files")
		asset := fs.String("asset", "", "name of the ZIP asset, if the release has several and no single pkg_ archive")
		pre := fs.Bool("prerelease", false, "accept a release marked as pre-release")
		fail(fs.Parse(args))
		if *source == "" || *tag == "" || *out == "" {
			fail(fmt.Errorf("fetch needs -source, -tag and -out; the API token is read from the environment variable FORGEJO_TOKEN or the KeePassXC entry -keepass-token"))
		}
		doFetch(tuf.Repo{Dir: *dir}, *server, *source, *tag, *asset, *out, *pre)

	case "publish":
		server := fs.String("server", "", "address of the Forgejo server (default: server in tufpub.json)")
		source := fs.String("source", "", "repository of the extension as owner/name")
		tag := fs.String("tag", "", "tag of the published release")
		asset := fs.String("asset", "", "name of the ZIP asset, if the release has several and no single pkg_ archive")
		pre := fs.Bool("prerelease", false, "accept a release marked as pre-release")
		key := fs.String("key", "", "private targets key file (default: targets.key in -keys)")
		yes := fs.Bool("yes", false, "do not ask for confirmation")
		dry := fs.Bool("dry-run", false, "show what would be published and stop")
		fail(fs.Parse(args))
		if *source == "" || *tag == "" {
			fail(fmt.Errorf("publish needs -source and -tag; the API token is read from the environment variable FORGEJO_TOKEN or the KeePassXC entry -keepass-token"))
		}
		tmp, err := os.MkdirTemp("", "tufpub-")
		fail(err)
		cleanup = func() { os.RemoveAll(tmp) }
		doFetch(tuf.Repo{Dir: *dir}, *server, *source, *tag, *asset, tmp, *pre)
		fmt.Println()
		next := []string{"-repo", *dir, "-keys", keysDir, "-from", tmp, "-key", *key}
		if *yes {
			next = append(next, "-yes")
		}
		if *dry {
			next = append(next, "-dry-run")
		}
		run("release", next)
		cleanup()

	case "setup", "join":
		// join: the keys of one more signer, for a repository that exists
		joining := cmd == "join"
		pubOut := fs.String("out", ".", "join: directory the public keys are written to, to hand them to a root key holder")
		fail(fs.Parse(args))
		loadLimits(*dir)
		r := tuf.Repo{Dir: *dir}
		store := keepassClient()
		if keysDir == "" && store == nil {
			fail(fmt.Errorf("%s needs -keys <directory> (outside of the repository), or a KeePassXC entry to keep the keys in (-keepass-db, -keepass-entry), or both", cmd))
		}
		if _, err := r.LoadRoot(); err == nil && !joining {
			fail(fmt.Errorf("%s already has root metadata; \"tufpub join\" creates the keys of one more signer", r.Dir))
		} else if err != nil && joining {
			fail(fmt.Errorf("%s has no root metadata yet: the first signer runs \"tufpub setup\"", r.Dir))
		}
		// a database that is not there yet is created first, before any key exists
		if store != nil && store.Missing() {
			if confirm(fmt.Sprintf("The KeePassXC database %s does not exist. Type yes to create it: ", kpDB), false) != "yes" {
				fail(fmt.Errorf("nothing was created"))
			}
			fail(store.CreateDatabase(newMasterPassword(kpDB)))
			fmt.Printf("created the KeePassXC database %s\n", kpDB)
		}
		// where the key files are written: the keys directory, or a
		// temporary one if they are kept in KeePassXC alone
		out, temporary := keysDir, false
		if out == "" {
			base := ""
			if st, err := os.Stat("/dev/shm"); err == nil && st.IsDir() {
				base = "/dev/shm" // memory, not disk
			}
			tmp, err := os.MkdirTemp(base, "tufpub-keys-")
			fail(err)
			out, temporary = tmp, true
		}
		repoAbs, err := filepath.Abs(r.Dir)
		fail(err)
		keysAbs, err := filepath.Abs(out)
		fail(err)
		if rel, err := filepath.Rel(repoAbs, keysAbs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			fail(fmt.Errorf("the keys directory is inside the repository; private keys must stay outside of it"))
		}
		roles := []string{tuf.Root, tuf.Targets, tuf.Snapshot, tuf.Timestamp}
		if joining {
			roles = roles[1:] // the root keys stay with those who have them
		}
		var files []string
		for _, role := range roles {
			for _, ext := range []string{".key", ".pub"} {
				files = append(files, role+ext)
				if _, err := os.Stat(filepath.Join(out, role+ext)); err == nil {
					fail(fmt.Errorf("%s exists already; setup only writes new keys", filepath.Join(out, role+ext)))
				}
			}
		}
		var passphrase []byte
		if store != nil {
			exists, err := store.Exists()
			fail(err)
			if exists {
				fail(fmt.Errorf("the KeePassXC entry %s exists already; setup only creates a new one", kpEntry))
			}
			fail(store.Create(40))
			passphrase, err = store.Passphrase()
			fail(err)
			kpAsked = true
			fmt.Printf("created the KeePassXC entry %s with a generated passphrase\n", kpEntry)
		} else {
			passphrase = newPassphrase("your keys")
		}
		passphrases = append(passphrases, passphrase)
		fail(os.MkdirAll(out, 0o700))
		for _, role := range roles {
			p := passphrase
			if role == tuf.Timestamp && !joining {
				p = nil // goes into a secret store for the scheduled refresh
			}
			id, err := tuf.GenerateKey(filepath.Join(out, role), p)
			fail(err)
			fmt.Printf("%-9s key ID %s\n", role, id)
		}
		if store != nil {
			for _, f := range files {
				if err := store.Attach(f, filepath.Join(out, f)); err != nil {
					fail(fmt.Errorf("%w\nthe new keys are in %s; nothing was written to the repository", err, out))
				}
			}
			fmt.Printf("attached the %d key files to the KeePassXC entry\n", len(files))
		}
		if joining {
			fail(os.MkdirAll(*pubOut, 0o755))
			var add []string
			for _, role := range roles {
				pub, err := os.ReadFile(filepath.Join(out, role+".pub"))
				fail(err)
				name := filepath.Join(*pubOut, "signer-"+role+".pub")
				fail(os.WriteFile(name, pub, 0o644))
				add = append(add, "-add-"+role+" "+name)
			}
			if temporary {
				keysDir = ""
				fail(os.RemoveAll(out))
			}
			fmt.Printf(`
Your keys are created. They sign nothing yet: a holder of a root key has to add
the public keys to the repository first. Hand over the three signer-*.pub files
(they are not secret); the root key holder checks the key IDs above with you
over another channel and then runs:
  tufpub root %s
and commits the new root version. After that you can publish, and add your
signature to what others published with: tufpub cosign
`, strings.Join(add, " "))
			return
		}
		run("init", []string{"-repo", r.Dir, "-keys", out})
		if temporary {
			keysDir = ""
			fail(os.RemoveAll(out))
		}
		switch {
		case temporary:
			fmt.Printf(`
The keys exist only in the KeePassXC entry %s. Back up the database.
timestamp.key is NOT encrypted: store its content as the secret of the job that
refreshes the timestamp:
  keepassxc-cli attachment-export --stdout <database> %s timestamp.key
`, kpEntry, kpEntry)
		case store != nil:
			fmt.Printf(`
The keys are in %s, with a copy in the KeePassXC entry %s.
timestamp.key is NOT encrypted: store its content as the secret of the job that
refreshes the timestamp, then encrypt the local file: tufpub passwd %s
`, keysDir, kpEntry, filepath.Join(keysDir, "timestamp.key"))
		default:
			fmt.Printf(`
The keys are in %s. root, targets and snapshot share the passphrase you
typed; "tufpub passwd" gives one of them its own. timestamp.key is NOT encrypted:
store its content as the secret of the job that refreshes the timestamp, then
encrypt the local file: tufpub passwd %s
Back up the directory and the passphrase in different places.
`, keysDir, filepath.Join(keysDir, "timestamp.key"))
		}

	case "release":
		from := fs.String("from", "", "directory written by fetch; replaces -zip, -package and -changelog")
		zipFile := fs.String("zip", "", "extension archive to publish")
		pkgFile := fs.String("package", "package.json", "package.json of the extension, with config.release")
		changelog := fs.String("changelog", "", "changelog.xml to publish next to updates.xml (optional)")
		key := fs.String("key", "", "private targets key file, or - for standard input")
		days := fs.Int("days", 0, "lifetime in days")
		retention := fs.String("retention", "", "all, archive or prune (default: tufpub.json, else all)")
		yes := fs.Bool("yes", false, "do not ask for confirmation")
		dry := fs.Bool("dry-run", false, "show what would be published and stop")
		fail(fs.Parse(args))
		var source *forgejo.Source
		if *from != "" {
			zips, _ := filepath.Glob(filepath.Join(*from, "*.zip"))
			if len(zips) != 1 {
				fail(fmt.Errorf("%s holds %d ZIP files, expected exactly one", *from, len(zips)))
			}
			*zipFile, *pkgFile = zips[0], filepath.Join(*from, "package.json")
			if _, err := os.Stat(filepath.Join(*from, "changelog.xml")); err == nil {
				*changelog = filepath.Join(*from, "changelog.xml")
			}
			if data, err := os.ReadFile(filepath.Join(*from, "source.json")); err == nil {
				source = new(forgejo.Source)
				fail(json.Unmarshal(data, source))
			}
		}
		if *zipFile == "" {
			fail(fmt.Errorf("option -from or -zip is required"))
		}
		archive, err := os.ReadFile(*zipFile)
		fail(err)
		pkg, err := os.ReadFile(*pkgFile)
		fail(err)
		r := tuf.Repo{Dir: *dir}
		cfg, err := r.LoadConfig()
		fail(err)
		if cfg.BaseURL == "" {
			fail(fmt.Errorf("tufpub.json needs base_url"))
		}
		existing, err := r.TargetInfos()
		fail(err)
		plan, err := joomla.NewPlan(archive, pkg, existing)
		fail(err)
		add := []tuf.Target{{Path: plan.Path, Data: archive, Custom: plan.Attributes.Map()}}
		var logAdds []string
		if *changelog != "" {
			incoming, err := os.ReadFile(*changelog)
			fail(err)
			path := plan.Settings.Path + "/changelog.xml"
			merged, added, err := joomla.MergeChangelog(publishedFile(r, existing, path), incoming, plan.Manifest)
			fail(err)
			add = append(add, tuf.Target{Path: path, Data: merged})
			logAdds = added
		}
		printPlan(r, plan, cfg.BaseURL, add, logAdds)
		if *dry {
			return
		}
		if keyFor(tuf.Targets, *key) == "" {
			fail(fmt.Errorf("option -key or -keys is required"))
		}
		if !*yes {
			answer := confirm(fmt.Sprintf("\nType the version (%s) to publish it: ", plan.Manifest.Version), *key == "-")
			if answer != plan.Manifest.Version {
				fail(fmt.Errorf("not confirmed, nothing was signed"))
			}
		}
		signTargets(r, tuf.TargetsUpdate{Add: add}, *retention, *key, *days)
		if source != nil {
			updateSources(r, func(m map[string]forgejo.Source) { m[plan.Path] = *source })
		}

	case "withdraw":
		key := fs.String("key", "", "private targets key file, or - for standard input")
		days := fs.Int("days", 0, "lifetime in days")
		retention := fs.String("retention", "", "all, archive or prune (default: tufpub.json, else all)")
		fail(fs.Parse(args))
		if fs.NArg() == 0 {
			fail(fmt.Errorf("withdraw needs at least one target path (see tufpub list); options come first"))
		}
		r := tuf.Repo{Dir: *dir}
		existing, err := r.TargetInfos()
		fail(err)
		logs := map[string][]byte{} // changelog path -> new content
		for _, in := range existing {
			for _, p := range fs.Args() {
				path := filepath.ToSlash(filepath.Dir(p)) + "/changelog.xml"
				if in.Path != p || in.Attributes.Version == "" {
					continue
				}
				data := logs[path]
				if data == nil {
					data = publishedFile(r, existing, path)
				}
				if data != nil {
					logs[path], err = joomla.RemoveChangelogVersion(data, in.Attributes.Version)
					fail(err)
				}
			}
		}
		var add []tuf.Target
		for path, data := range logs {
			add = append(add, tuf.Target{Path: path, Data: data})
			fmt.Println("rewrote    " + path)
		}
		signTargets(r, tuf.TargetsUpdate{Remove: fs.Args(), Add: add}, *retention, *key, *days)
		updateSources(r, func(m map[string]forgejo.Source) {
			for _, p := range fs.Args() {
				delete(m, p)
			}
		})
		for _, p := range fs.Args() {
			file := filepath.Join(r.Dir, "targets", filepath.FromSlash(p))
			if err := os.Remove(file); err == nil {
				fmt.Println("deleted    targets/" + p)
			} else if !os.IsNotExist(err) {
				fail(err)
			}
		}

	case "changelog":
		key := fs.String("key", "", "private targets key file, or - for standard input")
		days := fs.Int("days", 0, "lifetime in days")
		retention := fs.String("retention", "", "all, archive or prune (default: tufpub.json, else all)")
		extDir := fs.String("path", "", "directory of the extension, as in the target paths (see tufpub list)")
		file := fs.String("file", "", "the edited changelog.xml")
		keep := fs.Bool("keep-published", false, "leave published entries as they are and take only missing versions from the file")
		yes := fs.Bool("yes", false, "do not ask for confirmation")
		dry := fs.Bool("dry-run", false, "show what would change and stop")
		fail(fs.Parse(args))
		if *extDir == "" || *file == "" {
			fail(fmt.Errorf("changelog needs -path and -file"))
		}
		r := tuf.Repo{Dir: *dir}
		existing, err := r.TargetInfos()
		fail(err)
		where := strings.Trim(filepath.ToSlash(*extDir), "/")
		// what is published in that directory tells which extension it is
		var newest *tuf.TargetInfo
		var top tuf.Version
		var archives []tuf.Version
		for i, in := range existing {
			v, ok := tuf.ParseVersion(in.Attributes.Version)
			if filepath.ToSlash(filepath.Dir(in.Path)) != where || !ok {
				continue
			}
			archives = append(archives, v)
			if newest == nil || v.Compare(top) > 0 {
				newest, top = &existing[i], v
			}
		}
		published := func(v tuf.Version) bool {
			for _, a := range archives {
				if a.Compare(v) == 0 {
					return true
				}
			}
			return false
		}
		if newest == nil {
			fail(fmt.Errorf("no archive is published below %s; the first changelog comes with the first release", where))
		}
		edited, err := os.ReadFile(*file)
		fail(err)
		path := where + "/changelog.xml"
		out, changes, err := joomla.ReviseChangelog(publishedFile(r, existing, path), edited,
			newest.Attributes.Element, newest.Attributes.Type, *keep)
		fail(err)
		if len(changes) == 0 {
			fmt.Println("the published changelog already has this content, nothing to sign")
			return
		}
		for _, c := range changes {
			v, ok := tuf.ParseVersion(c.Version)
			switch {
			case c.Kind == "removes" && ok && published(v):
				fail(fmt.Errorf("the file has no entry for version %s, which is still published; use withdraw to take a version back", c.Version))
			case c.Kind == "adds" && (!ok || v.Compare(top) > 0):
				fail(fmt.Errorf("the file adds an entry for version %s, which is not a version up to the newest published one (%s)", c.Version, newest.Attributes.Version))
			}
		}
		fmt.Printf("changelog  %s (%s %s)\n", path, newest.Attributes.Type, newest.Attributes.Element)
		for _, c := range changes {
			fmt.Printf("\n%s %s\n", c.Kind, c.Version)
			for _, side := range []struct{ mark, text string }{{"- ", c.Old}, {"+ ", c.New}} {
				for _, line := range strings.Split(strings.TrimRight(side.text, "\n"), "\n") {
					if side.text != "" {
						fmt.Println(side.mark + strings.ReplaceAll(line, "\t", "  "))
					}
				}
			}
		}
		if *dry {
			return
		}
		if keyFor(tuf.Targets, *key) == "" {
			fail(fmt.Errorf("option -key or -keys is required"))
		}
		if !*yes && confirm("\nType yes to publish this changelog: ", *key == "-") != "yes" {
			fail(fmt.Errorf("not confirmed, nothing was signed"))
		}
		signTargets(r, tuf.TargetsUpdate{Add: []tuf.Target{{Path: path, Data: out}}}, *retention, *key, *days)

	case "root":
		var signers list
		sets := map[string]*list{}
		for _, role := range tuf.Roles {
			sets[role] = new(list)
			fs.Var(sets[role], role, "public key file; replaces all keys of the "+role+" role (repeatable)")
		}
		adds := map[string]*list{}
		for _, role := range []string{tuf.Targets, tuf.Snapshot, tuf.Timestamp} {
			adds[role] = new(list)
			fs.Var(adds[role], "add-"+role, "public key file; added to the keys of the "+role+" role, e.g. of one more signer (repeatable)")
		}
		removes := map[string]*list{}
		for _, role := range []string{tuf.Targets, tuf.Snapshot, tuf.Timestamp} {
			removes[role] = new(list)
			fs.Var(removes[role], "remove-"+role, "public key file or key ID (the first characters are enough); removed from the keys of the "+role+" role, e.g. of a signer who left (repeatable)")
		}
		addYes := fs.Bool("yes", false, "do not ask before keys are added or removed")
		fs.Var(&signers, "sign", "private root key file (repeatable); old and new root keys must sign")
		threshold := fs.Int("root-threshold", 0, "new number of root signatures required (0 keeps it)")
		days := fs.Int("days", 0, "lifetime in days")
		fail(fs.Parse(args))
		change := tuf.RootChange{Keys: map[string][]ed25519.PublicKey{}, Add: map[string][]ed25519.PublicKey{}, RootThreshold: *threshold}
		for _, role := range []string{tuf.Targets, tuf.Snapshot, tuf.Timestamp} {
			if paths := adds[role]; len(*paths) > 0 {
				change.Add[role] = pubKeys(*paths)
				for _, pub := range change.Add[role] {
					_, id, err := tuf.LegacyKey(pub)
					fail(err)
					fmt.Printf("adding %-9s key ID %s\n", role, id)
				}
			}
		}
		change.Remove = map[string][]string{}
		for _, role := range []string{tuf.Targets, tuf.Snapshot, tuf.Timestamp} {
			for _, which := range *removes[role] {
				id := roleKeyID(tuf.Repo{Dir: *dir}, role, which)
				change.Remove[role] = append(change.Remove[role], id)
				fmt.Printf("removing %-9s key ID %s\n", role, id)
			}
		}
		// the IDs are what the new signer saw when the keys were created
		if len(change.Add) > 0 && !*addYes && confirm("Compare these key IDs with the signer. Type yes if they match: ", false) != "yes" {
			fail(fmt.Errorf("nothing was changed"))
		}
		if len(change.Remove) > 0 && !*addYes && confirm("Sites stop trusting the removed keys with this root version. Type yes to remove them: ", false) != "yes" {
			fail(fmt.Errorf("nothing was changed"))
		}
		if len(signers) == 0 {
			if k := keyFor(tuf.Root, ""); haveKey(k) {
				signers = append(signers, k) // the root key of -keys or of the KeePassXC entry
			}
		}
		for role, paths := range sets {
			if len(*paths) > 0 {
				change.Keys[role] = pubKeys(*paths)
			}
		}
		var privs []ed25519.PrivateKey
		for _, s := range signers {
			privs = append(privs, privKey(s))
		}
		r := tuf.Repo{Dir: *dir}
		change.Days = lifetime(r, tuf.Root, *days)
		st, err := r.RotateRoot(change, privs)
		fail(err)
		printRoot(st)

	case "signers":
		fail(fs.Parse(args))
		r := tuf.Repo{Dir: *dir}
		who, err := r.TargetsSigners()
		fail(err)
		signed := map[string]bool{}
		for _, id := range who.Signed {
			signed[id] = true
		}
		for _, role := range tuf.Roles {
			ids, err := r.RoleKeys(role)
			fail(err)
			for _, id := range ids {
				note := ""
				if role == tuf.Targets && who.Version > 0 && signed[id] {
					note = fmt.Sprintf("  signed targets version %d", who.Version)
				}
				fmt.Printf("%-9s %s%s\n", role, id, note)
			}
		}

	case "cosign":
		key := fs.String("key", "", "private targets key file, or - for standard input")
		yes := fs.Bool("yes", false, "do not ask before signing")
		fail(fs.Parse(args))
		r := tuf.Repo{Dir: *dir}
		who, err := r.TargetsSigners()
		fail(err)
		if who.Version == 0 {
			fail(fmt.Errorf("there is no targets metadata to sign yet"))
		}
		change, err := r.TargetsChange()
		fail(err)
		fmt.Printf("targets version %d, signed by %s\n", who.Version, shortIDs(who.Signed))
		if who.Version > 1 {
			fmt.Printf("compared with version %d:\n", who.Version-1)
		} else {
			fmt.Println("the first version:")
		}
		for _, p := range change.Added {
			fmt.Println("  added   ", p)
		}
		for _, p := range change.Changed {
			fmt.Println("  changed ", p)
		}
		for _, p := range change.Removed {
			fmt.Println("  removed ", p)
		}
		if len(change.Added)+len(change.Changed)+len(change.Removed) == 0 {
			fmt.Println("  nothing but the expiry date")
		}
		// what is here is compared with what the version says; an archive that is not here cannot be
		infos, err := r.TargetInfos()
		fail(err)
		missing := 0
		for _, in := range infos {
			data, err := os.ReadFile(filepath.Join(r.Dir, "targets", filepath.FromSlash(in.Path)))
			if err != nil {
				missing++
				continue
			}
			if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != in.SHA256 {
				fail(fmt.Errorf("targets/%s differs from what version %d says; do not sign", in.Path, who.Version))
			}
		}
		fmt.Printf("%d of %d files are here and match", len(infos)-missing, len(infos))
		if missing > 0 {
			fmt.Printf("; %d are not in <repo>/targets and were not compared", missing)
		}
		fmt.Println()
		if !*yes && confirm("Type yes to add your signature: ", *key == "-") != "yes" {
			fail(fmt.Errorf("nothing was signed"))
		}
		who, err = r.SignTargets(privKey(keyFor(tuf.Targets, *key)))
		fail(err)
		finish(r, [][2]string{{"Signers", shortIDs(who.Signed)}}, nil)

	case "root-sign":
		key := fs.String("key", "", "private root key file, or - for standard input")
		fail(fs.Parse(args))
		st, err := tuf.Repo{Dir: *dir}.SignRoot(privKey(keyFor(tuf.Root, *key)))
		fail(err)
		printRoot(st)

	case "verify":
		publishable := fs.Bool("publishable", false, "also fail when the repository is not complete: a role is missing, lacks signatures or is a step behind")
		trust := fs.Bool("trust-root", false, "replace the root this machine remembers for the repository by the one it has now; asks for a confirmation")
		sum := fs.String("root-sha256", "", "sha256 of metadata/1.root.json the repository has to start from (default: $"+rootEnv+", else what this machine remembers)")
		fail(fs.Parse(args))
		if *sum != "" {
			fail(os.Setenv(rootEnv, *sum))
		}
		if *trust {
			trustRoot(tuf.Repo{Dir: *dir})
			return
		}
		runVerify(tuf.Repo{Dir: *dir}, *publishable)

	case "status":
		warn := fs.Int("warn-days", 0, "also fail when a role expires within this many days")
		fail(fs.Parse(args))
		r := tuf.Repo{Dir: *dir}
		chain, verr := r.Verify()
		if verr != nil {
			// what the files say is still shown below, but none of it can be relied on
			fmt.Println("SIGNATURES DO NOT VERIFY: " + verr.Error())
			tuf.CheckRoot = nil
		}
		rootSt, err := r.RootStatus()
		fail(err)
		printRoot(rootSt)
		roles, err := r.Status()
		fail(err)
		ok := verr == nil && rootSt.Complete() && len(roles) == len(tuf.Roles)
		now := time.Now()
		for _, s := range roles {
			left := s.Expires.Sub(now)
			note := ""
			if left <= 0 {
				note, ok = "  EXPIRED", false
			} else if left < time.Duration(*warn)*24*time.Hour {
				note, ok = "  expires soon", false
			}
			extra := ""
			if s.Role == tuf.Targets {
				extra = fmt.Sprintf(", %d targets", s.Targets)
				if who, err := r.TargetsSigners(); err == nil && len(who.Trusted) > 1 {
					extra += fmt.Sprintf(", signed by %d of %d signers", len(who.Signed), len(who.Trusted))
				}
			}
			fmt.Printf("%-9s version %-4d expires %s (%.1f days)%s%s\n", s.Role, s.Version,
				s.Expires.Format(time.RFC3339), left.Hours()/24, extra, note)
		}
		if len(roles) != len(tuf.Roles) {
			fmt.Println("metadata is missing for at least one role")
		}
		if verr == nil {
			fmt.Printf("signatures verify from the trusted root on (sha256 %s)\n", chain.RootSHA256)
			if why := chain.Incomplete(); why != "" && len(roles) == len(tuf.Roles) {
				fmt.Println("not ready to be published: " + why)
				ok = false
			}
		}
		if !ok {
			os.Exit(1)
		}

	case "ui":
		quietTrust = true
		fail(fs.Parse(args))
		if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
			fail(fmt.Errorf("the menu needs a terminal; use a command instead (tufpub -h)"))
		}
		fail(runUI(*dir))

	case "renew":
		fail(fs.Parse(args))
		r := tuf.Repo{Dir: *dir}
		snapshot, timestamp := keyFor(tuf.Snapshot, ""), keyFor(tuf.Timestamp, "")
		if !haveKey(snapshot) || !haveKey(timestamp) {
			fail(fmt.Errorf("renew needs the snapshot and the timestamp key: give -keys or a KeePassXC entry, or run tufpub snapshot and tufpub timestamp with -key"))
		}
		_, err := r.WriteSnapshot(privKey(snapshot), lifetime(r, tuf.Snapshot, 0))
		fail(err)
		_, err = r.WriteTimestamp(privKey(timestamp), lifetime(r, tuf.Timestamp, 0))
		fail(err)
		printSigned(r, []string{tuf.Snapshot, tuf.Timestamp}, nil, nil, "Commit and push, or transfer to the update host.")

	case "deploy":
		dry := fs.Bool("dry-run", false, "show what would be transferred")
		metadataOnly := fs.Bool("metadata-only", false, "transfer metadata/ alone")
		fail(fs.Parse(args))
		var pass []string
		if *dry {
			pass = append(pass, "--dry-run")
		}
		if *metadataOnly {
			pass = append(pass, "--metadata-only")
		}
		runDeploy(tuf.Repo{Dir: *dir}, kpDeploy, pass)

	case "snapshot":
		key := fs.String("key", "", "private snapshot key file, or - for standard input")
		days := fs.Int("days", 0, "lifetime in days")
		fail(fs.Parse(args))
		v, err := tuf.Repo{Dir: *dir}.WriteSnapshot(privKey(keyFor(tuf.Snapshot, *key)), lifetime(tuf.Repo{Dir: *dir}, tuf.Snapshot, *days))
		fail(err)
		fmt.Printf("wrote metadata/%d.snapshot.json\n", v)

	case "timestamp":
		key := fs.String("key", "", "private timestamp key file, or - for standard input")
		days := fs.Int("days", 0, "lifetime in days")
		fail(fs.Parse(args))
		v, err := tuf.Repo{Dir: *dir}.WriteTimestamp(privKey(keyFor(tuf.Timestamp, *key)), lifetime(tuf.Repo{Dir: *dir}, tuf.Timestamp, *days))
		fail(err)
		fmt.Printf("wrote metadata/timestamp.json, version %d\n", v)

	case "list":
		fail(fs.Parse(args))
		paths, err := tuf.Repo{Dir: *dir}.TargetPaths()
		fail(err)
		for _, p := range paths {
			fmt.Println(p)
		}

	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}
