package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/SimplySmart-IT/tufpub/internal/forgejo"
	"github.com/SimplySmart-IT/tufpub/internal/tuf"
)

// deployEnvNames are the settings a transfer reads from the environment and
// from the file .deploy.env of the repository.
var deployEnvNames = []string{"DEPLOY_TARGET", "DEPLOY_TARGET_DOWNLOADS", "DEPLOY_SSH_KEY_FILE", "DEPLOY_KNOWN_HOSTS_FILE",
	"FORGEJO_HOST", "FORGEJO_TOKEN", "TUFPUB_KEEPASS_DB", "TUFPUB_KEEPASS_TOKEN_ENTRY"}

// readDeployEnv reads <repo>/.deploy.env: one NAME=value per line. The file
// is not in Git and holds settings only; nothing in it is executed.
func readDeployEnv(dir string) (map[string]string, error) {
	values := map[string]string{}
	data, err := os.ReadFile(filepath.Join(dir, ".deploy.env"))
	if errors.Is(err, os.ErrNotExist) {
		return values, nil
	}
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, n := range deployEnvNames {
		known[n] = true
	}
	for i, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		switch {
		case !ok:
			return nil, fmt.Errorf(".deploy.env line %d: expected NAME=value", i+1)
		case name == "DEPLOY_METHOD" || name == "DEPLOY_SSH":
			return nil, fmt.Errorf(".deploy.env: %s is no longer used, the transfer is done with rclone (see the README, \"Transferring to the update host\")", name)
		case !known[name]:
			return nil, fmt.Errorf(".deploy.env: unknown setting %s", name)
		}
		values[name] = value
	}
	return values, nil
}

// deployFromEnv takes the settings from the environment, which wins, and
// from .deploy.env.
func deployFromEnv(dir string) (transferSettings, error) {
	var set transferSettings
	file, err := readDeployEnv(dir)
	if err != nil {
		return set, err
	}
	get := func(name string) string {
		if v := os.Getenv(name); v != "" {
			return v
		}
		return file[name]
	}
	set.Target, set.Downloads = get("DEPLOY_TARGET"), get("DEPLOY_TARGET_DOWNLOADS")
	set.KeyFile, set.HostsFile = get("DEPLOY_SSH_KEY_FILE"), get("DEPLOY_KNOWN_HOSTS_FILE")
	set.ForgejoHost, set.Token = get("FORGEJO_HOST"), get("FORGEJO_TOKEN")
	if kpDB == "" {
		kpDB = file["TUFPUB_KEEPASS_DB"]
	}
	if kpToken == "" {
		kpToken = file["TUFPUB_KEEPASS_TOKEN_ENTRY"]
	}
	if set.Target == "" {
		return set, fmt.Errorf("no destination: set DEPLOY_TARGET (environment or .deploy.env), or name a KeePassXC entry with -keepass-deploy")
	}
	return set, nil
}

var (
	sftpURL   = regexp.MustCompile(`^sftp://([^@/:]+)@([^/:]+)(?::([0-9]{1,5}))?(/.*)$`)
	sftpShort = regexp.MustCompile(`^([^@/:]+)@([^/:]+):(/.*)$`)
)

// destination returns what rclone is given: a remote:path as it is, the short
// form of an SFTP login as a remote made on the spot, with the host key
// checked.
func destination(value string, set transferSettings) (string, error) {
	value = strings.TrimRight(value, "/")
	var user, host, port, dir string
	if m := sftpURL.FindStringSubmatch(value); m != nil {
		user, host, port, dir = m[1], m[2], m[3], m[4]
	} else if m := sftpShort.FindStringSubmatch(value); m != nil {
		user, host, dir = m[1], m[2], m[3]
	} else {
		if !strings.Contains(value, ":") || strings.HasPrefix(value, "-") {
			return "", fmt.Errorf("destination %q is neither remote:path nor user@host:/path", value)
		}
		return value, nil
	}
	hosts := set.HostsFile
	if hosts == "" {
		hosts = filepath.Join(accountHome(), ".ssh", "known_hosts")
	}
	if _, err := os.Stat(hosts); err != nil {
		return "", fmt.Errorf("%s is missing: the host key of %s cannot be checked (DEPLOY_KNOWN_HOSTS_FILE)", hosts, host)
	}
	switch {
	case !deployUser.MatchString(user):
		return "", fmt.Errorf("the user %q of the destination is not a user name", user)
	case !deployHost.MatchString(host):
		return "", fmt.Errorf("the host %q of the destination is not a host name", host)
	case !deployPath.MatchString(dir) || strings.Contains(dir, ".."):
		return "", fmt.Errorf("the directory %q of the destination must be an absolute path without spaces", dir)
	case strings.ContainsAny(hosts+set.KeyFile, ",:\"'"):
		return "", fmt.Errorf("the names of the key and known_hosts files must not contain , : or quotes")
	}
	remote := ":sftp,host=" + host + ",user=" + user + ",known_hosts_file=" + hosts + ",shell_type=none,md5sum_command=none,sha1sum_command=none"
	if port != "" {
		remote += ",port=" + port
	}
	if set.KeyFile != "" {
		remote += ",key_file=" + set.KeyFile
	}
	return remote + ":" + dir, nil
}

// rclone runs the transfer program and shows its messages without time and
// level; out, if given, receives its standard output.
type rclone struct {
	config string
	dry    bool
}

var rcloneNoise = regexp.MustCompile(`^(<[0-9]>)?([0-9/]+ [0-9:]+ )?(INFO|NOTICE) *: +`)

func (rc rclone) run(out io.Writer, args ...string) error {
	cmd := exec.Command("rclone", args...)
	cmd.Env = os.Environ()
	if rc.config != "" {
		cmd.Env = append(cmd.Env, "RCLONE_CONFIG="+rc.config)
	}
	pipe, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if out != nil {
		cmd.Stdout = out
	} else {
		cmd.Stdout = os.Stdout
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	lines := bufio.NewScanner(pipe)
	for lines.Scan() {
		line := rcloneNoise.ReplaceAllString(lines.Text(), "")
		if line == "" || line == "There was nothing to transfer" || strings.Contains(line, " / ") && strings.Contains(line, "ETA") {
			continue
		}
		fmt.Println("  " + line)
	}
	return cmd.Wait()
}

// copy transfers the listed files below from, or all of from if list is nil.
func (rc rclone) copy(from, to string, list []string, more ...string) error {
	args := []string{"copy", "--stats-one-line", "-v"}
	if rc.dry {
		args = append(args, "--dry-run")
	}
	if list != nil {
		if len(list) == 0 {
			return nil
		}
		file, err := os.CreateTemp("", "tufpub-files-")
		if err != nil {
			return err
		}
		defer os.Remove(file.Name())
		if _, err := file.WriteString(strings.Join(list, "\n") + "\n"); err != nil {
			return err
		}
		file.Close()
		args = append(args, "--files-from", file.Name())
	}
	return rc.run(nil, append(append(args, more...), from, to)...)
}

// list returns the names of the files directly in a directory of the
// destination; none if the directory does not exist there.
func (rc rclone) list(dir string) ([]string, error) {
	cmd := exec.Command("rclone", "lsf", "--files-only", "--max-depth", "1", dir)
	cmd.Env = os.Environ()
	if rc.config != "" {
		cmd.Env = append(cmd.Env, "RCLONE_CONFIG="+rc.config)
	}
	var out, problems bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &problems
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 3 {
		return nil, nil // directory not found
	}
	if err != nil {
		return nil, fmt.Errorf("the destination cannot be listed: %s", strings.TrimSpace(problems.String()))
	}
	return strings.Split(strings.TrimSpace(strings.ReplaceAll(out.String(), "\r", "")), "\n"), nil
}

func (rc rclone) version() error {
	var out bytes.Buffer
	if err := rc.run(&out, "version"); err != nil {
		return fmt.Errorf("rclone is not installed: the transfer is done with it")
	}
	m := regexp.MustCompile(`^rclone v([0-9]+)\.([0-9]+)`).FindStringSubmatch(out.String())
	if m == nil {
		return fmt.Errorf("the version of rclone cannot be read")
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < 1 || major == 1 && minor < 55 {
		return fmt.Errorf("rclone 1.55 or newer is needed, this is %s.%s", m[1], m[2])
	}
	return nil
}

// fetchMissing downloads a target that is not below targets/ from the place
// sources.json names for it, and keeps it only if it is the signed file.
func fetchMissing(r tuf.Repo, in tuf.TargetInfo, sources map[string]forgejo.Source, set *transferSettings) error {
	src, ok := sources[in.Path]
	if !ok || src.URL == "" {
		return fmt.Errorf("no entry in sources.json")
	}
	if set.ForgejoHost == "" {
		return fmt.Errorf("FORGEJO_HOST is not set")
	}
	if !strings.HasPrefix(src.URL, "https://"+set.ForgejoHost+"/") {
		return fmt.Errorf("its source %s is not on %s", src.URL, set.ForgejoHost)
	}
	if set.Token == "" {
		set.Token = forgejoToken()
	}
	req, err := http.NewRequest(http.MethodGet, src.URL, nil)
	if err != nil {
		return err
	}
	if set.Token != "" {
		req.Header.Set("Authorization", "token "+set.Token)
	}
	// the token goes to this address only: a redirection is not followed
	client := &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed with status %d", res.StatusCode)
	}
	file := filepath.Join(r.Dir, "targets", filepath.FromSlash(in.Path))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	part, err := os.CreateTemp(filepath.Dir(file), ".part-")
	if err != nil {
		return err
	}
	defer os.Remove(part.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(part, h), io.LimitReader(res.Body, in.Length+1))
	if cerr := part.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	// checked before it gets its name, so a wrong file never lies below targets/
	if n != in.Length || hex.EncodeToString(h.Sum(nil)) != in.SHA256 {
		return fmt.Errorf("the downloaded file is not the signed one")
	}
	if err := os.Chmod(part.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(part.Name(), file)
}

// matches tells whether the file below targets/ is the signed one.
func matches(r tuf.Repo, in tuf.TargetInfo) bool {
	f, err := os.Open(filepath.Join(r.Dir, "targets", filepath.FromSlash(in.Path)))
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return err == nil && n == in.Length && hex.EncodeToString(h.Sum(nil)) == in.SHA256
}

// runDeploy checks every signature and every file, then hands the files to
// rclone: ZIP files first, timestamp.json last, so the destination never
// points at something that is not there yet. With entry, destination and login
// come from KeePassXC, else from the environment and .deploy.env.
func runDeploy(r tuf.Repo, entry string, dry, metadataOnly bool) {
	chain, err := r.Verify()
	fail(err)
	if why := chain.Incomplete(); why != "" {
		fail(fmt.Errorf("nothing was transferred: %s", why))
	}
	roles, err := r.Status()
	fail(err)
	var expires time.Time
	for _, st := range roles {
		if st.Role == tuf.Timestamp {
			expires = st.Expires
		}
		if !st.Expires.After(time.Now()) {
			fail(fmt.Errorf("nothing was transferred: %s has expired (%s)", st.Role, st.Expires.Format(time.RFC3339)))
		}
	}
	infos, err := r.TargetInfos()
	fail(err)

	var set transferSettings
	if entry != "" {
		var done func()
		set, done, err = deployFromKeepass(entry)
		fail(err)
		cleanup = done
		defer done()
		if file, err := readDeployEnv(r.Dir); err == nil {
			set.ForgejoHost = file["FORGEJO_HOST"]
		}
		if v := os.Getenv("FORGEJO_HOST"); v != "" {
			set.ForgejoHost = v
		}
	} else {
		set, err = deployFromEnv(r.Dir)
		fail(err)
	}
	// Ctrl+C: stop, and remove the keys first
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-signals
		if cleanup != nil {
			cleanup()
		}
		os.Exit(130)
	}()
	defer signal.Stop(signals)

	rc := rclone{config: set.RcloneConfig, dry: dry}
	fail(rc.version())
	main, err := destination(set.Target, set)
	fail(err)
	downloads := main
	if set.Downloads != "" {
		downloads, err = destination(set.Downloads, set)
		fail(err)
	}

	fmt.Println("\nChecked")
	fmt.Printf("  %-11s every signature, from the trusted root on (sha256 %s)\n", "Metadata", chain.RootSHA256)
	fmt.Printf("  %-11s targets %d, snapshot %d, timestamp valid until %s\n", "Versions", chain.Targets, chain.Snapshot, expires.Format("2006-01-02 15:04 MST"))
	var zips, rest []string
	dirs := map[string]bool{} // directories with an updates.xml written by tufpub
	if !metadataOnly {
		sources := map[string]forgejo.Source{}
		if data, err := os.ReadFile(filepath.Join(r.Dir, "sources.json")); err == nil {
			fail(json.Unmarshal(data, &sources))
		}
		bad := 0
		for _, in := range infos {
			file := filepath.Join(r.Dir, "targets", filepath.FromSlash(in.Path))
			if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
				if err := fetchMissing(r, in, sources, &set); err != nil {
					fmt.Printf("  %-11s %s (%v)\n", "MISSING", in.Path, err)
					bad++
					continue
				}
				fmt.Printf("  %-11s %s\n", "Downloaded", in.Path)
			}
			if !matches(r, in) {
				fmt.Printf("  %-11s %s (differs from the signed list)\n", "MISMATCH", in.Path)
				bad++
				continue
			}
			if strings.HasSuffix(in.Path, ".zip") {
				zips = append(zips, in.Path)
			} else {
				rest = append(rest, in.Path)
			}
			if in.Attributes.Generated {
				dirs[path.Dir(in.Path)] = true
			}
		}
		if bad > 0 {
			fail(fmt.Errorf("nothing was transferred: %d of %d files are missing or are not the signed ones", bad, len(infos)))
		}
		fmt.Printf("  %-11s %d files are the signed ones\n", "Files", len(infos))
	} else {
		fmt.Printf("  %-11s not transferred (metadata only)\n", "Files")
	}

	from := filepath.Join(r.Dir, "targets")
	if !metadataOnly {
		fmt.Println("\nTransferred" + map[bool]string{true: " (dry run: nothing is written)"}[dry])
		// ZIP files carry their version in the name and never change: size and time decide
		fail(rc.copy(from, downloads, zips))
		// the small files are always written again: not every storage can tell a changed file of the same size
		fail(rc.copy(from, main, rest, "--ignore-times"))
		// What was withdrawn is deleted: only in the directories of the extensions, not in their
		// subdirectories, and never dot files such as .htaccess.
		keep := func(list []string) map[string]bool {
			names := map[string]bool{}
			for _, p := range list {
				names[p] = true
			}
			return names
		}
		places := []struct {
			to   string
			keep map[string]bool
		}{{main, keep(append(append([]string{}, rest...), zips...))}}
		if downloads != main {
			places = []struct {
				to   string
				keep map[string]bool
			}{{downloads, keep(zips)}, {main, keep(rest)}}
		}
		sorted := make([]string, 0, len(dirs))
		for d := range dirs {
			sorted = append(sorted, d)
		}
		sort.Strings(sorted)
		for _, place := range places {
			for _, dir := range sorted {
				names, err := rc.list(place.to + "/" + dir)
				fail(err)
				for _, name := range names {
					if strings.HasPrefix(name, ".") || place.keep[dir+"/"+name] {
						continue
					}
					if dry {
						fmt.Printf("  %s/%s: would be deleted (withdrawn)\n", dir, name)
						continue
					}
					fail(rc.run(nil, "deletefile", place.to+"/"+dir+"/"+name))
					fmt.Printf("  %s/%s: Deleted (withdrawn)\n", dir, name)
				}
			}
		}
	} else {
		fmt.Println("\nTransferred" + map[bool]string{true: " (dry run: nothing is written)"}[dry])
	}
	meta := filepath.Join(r.Dir, "metadata")
	args := []string{"--ignore-times", "--filter", "- /timestamp.json", "--filter", "+ /*.json", "--filter", "- *"}
	fail(rc.copy(meta, main+"/metadata", nil, args...))
	copyto := []string{"copyto", "--stats-one-line", "-v", "--ignore-times"}
	if dry {
		copyto = append(copyto, "--dry-run")
	}
	fail(rc.run(nil, append(copyto, filepath.Join(meta, "timestamp.json"), main+"/metadata/timestamp.json")...))
	if dry {
		fmt.Println("\nDry run: nothing was transferred.")
		return
	}
	fmt.Println("\nDone: the destination offers targets version " + strconv.FormatInt(chain.Targets, 10) + ".")
}
