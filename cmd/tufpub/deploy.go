package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"tufpub/internal/tuf"
)

// Names of the attachments and of the settings in the notes of the KeePassXC entry
// for the transfer.
const (
	deployKeyFile   = "ssh_key"     // private SSH key; the password of the entry is its passphrase
	deployHostsFile = "known_hosts" // host key(s) of the update host
	// settings in the notes of the entry, one name=value per line, all optional
	deployDownloadsSetting = "downloads_entry" // name of a second entry: where the ZIP files go
	deployRegionSetting    = "region"          // S3: region of the bucket
	deployEndpointSetting  = "endpoint"        // S3: address of the storage, if not https://<host of the URL>
	deployProviderSetting  = "provider"        // S3: provider as rclone names it
)

// Names of the remotes in the rclone configuration written for a transfer.
const (
	remoteMain      = "tufpub-main"
	remoteDownloads = "tufpub-downloads"
)

// deployTarget is where files go, as read from an entry.
type deployTarget struct {
	Kind             string // sftp or s3
	User, Host, Port string // sftp: the login; s3: User is the access key
	Path             string // sftp: directory on the host; s3: bucket[/folder]
	Endpoint, Region string // s3 only
	Provider         string // s3 only
}

var (
	deployUser   = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*$`)
	deployHost   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)
	deployPath   = regexp.MustCompile(`^/[A-Za-z0-9._/~+-]*$`)
	deployPort   = regexp.MustCompile(`^[0-9]{1,5}$`)
	deployBucket = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9._+-]+)*$`)
	deployWord   = regexp.MustCompile(`^[A-Za-z0-9._-]*$`)
	deployURL    = regexp.MustCompile(`^https?://[A-Za-z0-9][A-Za-z0-9.-]*(:[0-9]{1,5})?$`)
)

// parseDeployTarget reads the URL field of an entry:
//
//	sftp://host[:port]/path, ssh://host[:port]/path or host:/path   a login with SFTP
//	s3://host[:port]/bucket[/folder]                               an S3 storage
//
// user is the user name of the entry: the user of the login (it wins over
// user@ in the URL), or the access key of the storage.
func parseDeployTarget(address, user string) (deployTarget, error) {
	var t deployTarget
	switch {
	case strings.HasPrefix(address, "s3://"):
		u, err := url.Parse(address)
		if err != nil {
			return t, fmt.Errorf("the URL of the entry cannot be read: %w", err)
		}
		t.Kind, t.Host, t.Port, t.User = "s3", u.Hostname(), u.Port(), user
		t.Path = strings.Trim(u.Path, "/")
		t.Endpoint = "https://" + u.Host
		switch {
		case !deployHost.MatchString(t.Host):
			return t, fmt.Errorf("the host %q in the URL of the entry is not a host name", t.Host)
		case t.Port != "" && !deployPort.MatchString(t.Port):
			return t, fmt.Errorf("the port %q in the URL of the entry is not a number", t.Port)
		case !deployBucket.MatchString(t.Path) || strings.Contains(t.Path, ".."):
			return t, fmt.Errorf("the URL of the entry must name the bucket: s3://host/bucket or s3://host/bucket/folder")
		case user == "" || !deployWord.MatchString(user):
			return t, fmt.Errorf("the entry needs the access key of the storage as its user name")
		}
		return t, nil
	case strings.HasPrefix(address, "ssh://"), strings.HasPrefix(address, "sftp://"):
		u, err := url.Parse(address)
		if err != nil {
			return t, fmt.Errorf("the URL of the entry cannot be read: %w", err)
		}
		t.Host, t.Port, t.Path = u.Hostname(), u.Port(), u.Path
		if u.User != nil {
			t.User = u.User.Username()
		}
	default:
		host, dir, ok := strings.Cut(address, ":")
		if !ok || strings.Contains(address, "://") {
			return t, fmt.Errorf("the URL of the entry must be sftp://host/path, host:/path or s3://host/bucket, not %q", address)
		}
		if at := strings.LastIndex(host, "@"); at >= 0 {
			t.User, host = host[:at], host[at+1:]
		}
		t.Host, t.Path = host, dir
	}
	t.Kind = "sftp"
	if user != "" {
		t.User = user
	}
	if t.Path = strings.TrimRight(t.Path, "/"); t.Path == "" {
		return t, fmt.Errorf("the URL of the entry names no directory on the host")
	}
	switch {
	case !deployUser.MatchString(t.User):
		return t, fmt.Errorf("the entry needs the user name of the login (letters, digits, . _ -)")
	case !deployHost.MatchString(t.Host):
		return t, fmt.Errorf("the host %q in the URL of the entry is not a host name", t.Host)
	case !deployPath.MatchString(t.Path) || strings.Contains(t.Path, "..") || strings.Contains(t.Path, "//"):
		return t, fmt.Errorf("the directory %q in the URL of the entry must be an absolute path without spaces", t.Path)
	case t.Port != "" && !deployPort.MatchString(t.Port):
		return t, fmt.Errorf("the port %q in the URL of the entry is not a number", t.Port)
	}
	return t, nil
}

// String names the target for the user.
func (t deployTarget) String() string {
	if t.Kind == "s3" {
		return "bucket " + t.Path + " on " + t.Endpoint
	}
	return t.User + "@" + t.Host + ":" + t.Path
}

// remoteSecrets is what a remote needs besides the target. Passwords are in
// the form rclone keeps them in ("obscured"), the S3 secret is plain.
type remoteSecrets struct {
	KeyFile, HostsFile      string // sftp: files with the key and the host keys
	KeyPassphrase, Password string // sftp: obscured
	SecretKey               string // s3
}

// rcloneRemote writes one remote of the rclone configuration. Every value
// was checked or made by this program: none can hold a line break.
func rcloneRemote(name string, t deployTarget, s remoteSecrets) string {
	var b strings.Builder
	set := func(key, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%s = %s\n", key, value)
		}
	}
	fmt.Fprintf(&b, "[%s]\n", name)
	if t.Kind == "s3" {
		provider := t.Provider
		if provider == "" {
			provider = "Other"
			if strings.HasSuffix(t.Host, ".amazonaws.com") {
				provider = "AWS"
			}
		}
		region := t.Region
		if region == "" {
			region = "us-east-1"
		}
		set("type", "s3")
		set("provider", provider)
		set("endpoint", t.Endpoint)
		set("region", region)
		set("access_key_id", t.User)
		set("secret_access_key", s.SecretKey)
		// a key that may only write objects cannot look at or create the bucket
		set("no_check_bucket", "true")
		return b.String() + "\n"
	}
	set("type", "sftp")
	set("host", t.Host)
	set("user", t.User)
	set("port", t.Port)
	// never accept a host key that is not known: nobody is asked during a transfer
	set("known_hosts_file", s.HostsFile)
	switch {
	case s.KeyFile != "":
		set("key_file", s.KeyFile)
		set("key_file_pass", s.KeyPassphrase)
	case s.Password != "":
		set("pass", s.Password)
	}
	// no commands on the host: rclone would otherwise look for a shell there
	// and note what it found in this file
	set("shell_type", "none")
	set("md5sum_command", "none")
	set("sha1sum_command", "none")
	return b.String() + "\n"
}

// obscure turns a password into the form rclone expects in its
// configuration. That form hides it from a glance and is no encryption; the
// file it goes to lies in memory and is removed after the transfer. The
// password reaches rclone on its standard input, not on a command line.
func obscure(secret []byte) (string, error) {
	cmd := exec.Command("rclone", "obscure", "-")
	cmd.Stdin = bytes.NewReader(secret)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("rclone obscure: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// entrySettings reads the settings an entry keeps in its notes, one
// name=value per line. Other lines of the notes are left alone.
func entrySettings(notes string) map[string]string {
	settings := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(notes, "\r\n", "\n"), "\n") {
		name, value, ok := strings.Cut(line, "=")
		switch name = strings.TrimSpace(name); name {
		case deployDownloadsSetting, deployRegionSetting, deployEndpointSetting, deployProviderSetting:
			if ok {
				settings[name] = strings.TrimSpace(value)
			}
		}
	}
	return settings
}

// deployRemote reads one entry and returns its remote for the rclone
// configuration and the destination to hand to the script. Key and host keys
// are written into dir.
func deployRemote(entry, name, dir string) (config, destination, downloads string, target deployTarget, how string, err error) {
	db := keepassDB()
	fields, err := db.Fields(entry, "UserName", "URL", "Password")
	if err != nil {
		return "", "", "", target, "", err
	}
	wrap := func(err error) error { return fmt.Errorf("KeePassXC entry %s: %w", entry, err) }
	if target, err = parseDeployTarget(fields[1], fields[0]); err != nil {
		return "", "", "", target, "", wrap(err)
	}
	notes, err := db.Notes(entry)
	if err != nil {
		return "", "", "", target, "", err
	}
	settings := entrySettings(notes)
	downloads = settings[deployDownloadsSetting]
	secret := []byte(fields[2])
	var s remoteSecrets
	if target.Kind == "s3" {
		if len(secret) == 0 || strings.ContainsAny(fields[2], " \t") {
			return "", "", "", target, "", wrap(fmt.Errorf("the password of the entry must be the secret key of the storage"))
		}
		s.SecretKey = fields[2]
		target.Region, target.Provider = settings[deployRegionSetting], settings[deployProviderSetting]
		if !deployWord.MatchString(target.Region) || !deployWord.MatchString(target.Provider) {
			return "", "", "", target, "", wrap(fmt.Errorf("region and provider in the notes may consist of letters, digits, . _ -"))
		}
		if endpoint := strings.TrimRight(settings[deployEndpointSetting], "/"); endpoint != "" {
			if !deployURL.MatchString(endpoint) {
				return "", "", "", target, "", wrap(fmt.Errorf("endpoint in the notes must be an address such as https://s3.example.org"))
			}
			target.Endpoint = endpoint
		}
		return rcloneRemote(name, target, s), name + ":" + target.Path, downloads, target, "the access key of the entry", nil
	}

	key, hasKey, err := db.AttachmentOf(entry, deployKeyFile)
	if err != nil {
		return "", "", "", target, "", err
	}
	hosts, hasHosts, err := db.AttachmentOf(entry, deployHostsFile)
	if err != nil {
		return "", "", "", target, "", err
	}
	write := func(file string, data []byte) (string, error) {
		file = filepath.Join(dir, name+"-"+file)
		if len(data) > 0 && data[len(data)-1] != '\n' {
			data = append(data, '\n') // a key without its last line break is refused
		}
		return file, os.WriteFile(file, data, 0o600)
	}
	how = "the keys of your SSH agent"
	switch {
	case hasKey:
		how = "the SSH key attached to the entry"
		if s.KeyFile, err = write("key", key); err != nil {
			return "", "", "", target, "", err
		}
		if len(secret) > 0 {
			if s.KeyPassphrase, err = obscure(secret); err != nil {
				return "", "", "", target, "", err
			}
		}
	case len(secret) > 0:
		how = "user name and password"
		if s.Password, err = obscure(secret); err != nil {
			return "", "", "", target, "", err
		}
	}
	if hasHosts {
		if s.HostsFile, err = write("known_hosts", hosts); err != nil {
			return "", "", "", target, "", err
		}
	} else {
		s.HostsFile = filepath.Join(accountHome(), ".ssh", "known_hosts")
		if _, err := os.Stat(s.HostsFile); err != nil {
			return "", "", "", target, "", wrap(fmt.Errorf("the host key of %s cannot be checked: attach it as %s, or connect once by hand so that it is in %s",
				target.Host, deployHostsFile, s.HostsFile))
		}
	}
	return rcloneRemote(name, target, s), name + ":" + target.Path, downloads, target, how, nil
}

// accountHome is the home directory of the account, where ~/.ssh lies. In
// the container $HOME points somewhere else, so the account is asked first.
func accountHome() string {
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		return u.HomeDir
	}
	home, _ := os.UserHomeDir()
	return home
}

// deployEnv reads the KeePassXC entry for the transfer, and the entry for
// the ZIP files if it names one, and prepares what the script needs: a
// directory in memory with the rclone configuration, the keys and the host
// keys. It returns the additions to the environment and a function that
// removes the directory again.
func deployEnv(entry string) (env []string, done func(), err error) {
	if kpDB == "" {
		return nil, nil, fmt.Errorf("-keepass-deploy needs the database it is in (-keepass-db)")
	}
	if _, err := exec.LookPath("rclone"); err != nil {
		return nil, nil, fmt.Errorf("rclone is not installed: the transfer is done with it")
	}
	// in memory where the system offers that, so that no key reaches a disk
	base := ""
	if st, err := os.Stat("/dev/shm"); err == nil && st.IsDir() {
		base = "/dev/shm"
	}
	dir, err := os.MkdirTemp(base, "tufpub-deploy-")
	if err != nil {
		return nil, nil, err
	}
	remove := func() { os.RemoveAll(dir) }
	defer func() {
		if err != nil {
			remove()
		}
	}()

	config, destination, downloads, target, how, err := deployRemote(entry, remoteMain, dir)
	if err != nil {
		return nil, nil, err
	}
	fmt.Printf("deploying to %s with %s\n", target, how)
	env = []string{"DEPLOY_TARGET=" + destination}
	if downloads != "" {
		more, destination, _, target, how, err2 := deployRemote(downloads, remoteDownloads, dir)
		if err = err2; err != nil {
			return nil, nil, err
		}
		fmt.Printf("ZIP files go to %s with %s\n", target, how)
		config += more
		env = append(env, "DEPLOY_TARGET_DOWNLOADS="+destination)
	} else {
		env = append(env, "DEPLOY_TARGET_DOWNLOADS=")
	}
	file := filepath.Join(dir, "rclone.conf")
	if err = os.WriteFile(file, []byte(config), 0o600); err != nil {
		return nil, nil, err
	}
	return append(env, "RCLONE_CONFIG="+file), remove, nil
}

// runDeploy transfers the repository to the update host with its own
// scripts/deploy.sh. With entry, target and login come from KeePassXC;
// without, from the environment and .deploy.env as the script reads them.
func runDeploy(r tuf.Repo, entry string, args []string) {
	script := filepath.Join(r.Dir, "scripts", "deploy.sh")
	if _, err := os.Stat(script); err != nil {
		fail(fmt.Errorf("%s is missing: the transfer is done by that script of the repository", script))
	}
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = os.Environ()
	if entry != "" {
		env, done, err := deployEnv(entry)
		fail(err)
		cleanup = done
		defer done()
		cmd.Env = append(cmd.Env, env...)
		if kpToken != "" && os.Getenv("FORGEJO_TOKEN") == "" {
			// the database is open anyway: spare the script its own question for the read token
			if t, err := keepassDB().Password(kpToken); err == nil {
				cmd.Env = append(cmd.Env, "FORGEJO_TOKEN="+string(t))
			}
		}
	}
	// Ctrl+C reaches the script as well; wait for it, so that the key is removed afterwards
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	fail(cmd.Start())
	go func() {
		for s := range signals {
			if s == syscall.SIGTERM {
				_ = cmd.Process.Signal(s)
			}
		}
	}()
	err := cmd.Wait()
	signal.Stop(signals)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if cleanup != nil {
			cleanup()
		}
		os.Exit(max(exit.ExitCode(), 1))
	}
	fail(err)
}
