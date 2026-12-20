package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"tufpub/internal/tuf"
)

// Names of the attachments of the KeePassXC entry for the transfer.
const (
	deployKeyFile   = "ssh_key"     // private SSH key; the password of the entry is its passphrase
	deployHostsFile = "known_hosts" // host key(s) of the update host
)

// askpassEnv names the socket a "tufpub" started by ssh as its askpass
// program asks for the answer.
const askpassEnv = "TUFPUB_ASKPASS"

// deployTarget is where the files go, as read from the entry.
type deployTarget struct {
	User, Host, Port, Path string
	Method                 string // rsync, sftp, or empty: the script decides
}

var (
	deployUser = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*$`)
	deployHost = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)
	deployPath = regexp.MustCompile(`^/[A-Za-z0-9._/~+-]*$`)
)

// parseDeployTarget reads the URL field of the entry: ssh://host[:port]/path
// (transfer with rsync), sftp://host[:port]/path, or host:/path. The user
// comes from the user name of the entry, or from user@ in the URL.
func parseDeployTarget(address, user string) (deployTarget, error) {
	var t deployTarget
	switch {
	case strings.HasPrefix(address, "ssh://"), strings.HasPrefix(address, "sftp://"):
		u, err := url.Parse(address)
		if err != nil {
			return t, fmt.Errorf("the URL of the entry cannot be read: %w", err)
		}
		t.Host, t.Port, t.Path, t.Method = u.Hostname(), u.Port(), u.Path, "rsync"
		if u.Scheme == "sftp" {
			t.Method = "sftp"
		}
		if u.User != nil {
			t.User = u.User.Username()
		}
	default:
		host, dir, ok := strings.Cut(address, ":")
		if !ok || strings.Contains(address, "://") {
			return t, fmt.Errorf("the URL of the entry must be ssh://host/path, sftp://host/path or host:/path, not %q", address)
		}
		if at := strings.LastIndex(host, "@"); at >= 0 {
			t.User, host = host[:at], host[at+1:]
		}
		t.Host, t.Path = host, dir
	}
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
	case t.Port != "" && !regexp.MustCompile(`^[0-9]{1,5}$`).MatchString(t.Port):
		return t, fmt.Errorf("the port %q in the URL of the entry is not a number", t.Port)
	}
	return t, nil
}

// sshConfig is the configuration file ssh, rsync and sftp are pointed at. It
// replaces the user's own ~/.ssh/config for this transfer.
func sshConfig(t deployTarget, keyFile, hostsFile string, password bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Host *\n  User %s\n", t.User)
	if t.Port != "" {
		fmt.Fprintf(&b, "  Port %s\n", t.Port)
	}
	// never accept a host key that is not known: nobody is asked during a transfer
	b.WriteString("  StrictHostKeyChecking yes\n  BatchMode no\n  NumberOfPasswordPrompts 1\n")
	if hostsFile != "" {
		fmt.Fprintf(&b, "  UserKnownHostsFile %s\n", hostsFile)
	}
	switch {
	case keyFile != "":
		fmt.Fprintf(&b, "  IdentityFile %s\n  IdentitiesOnly yes\n  PasswordAuthentication no\n  KbdInteractiveAuthentication no\n", keyFile)
	case password:
		b.WriteString("  PubkeyAuthentication no\n  PreferredAuthentications password,keyboard-interactive\n")
	}
	return b.String()
}

// askpassAnswer decides what ssh gets when it asks prompt. secret is the
// password of the entry: the passphrase of the key if there is one, else the
// password of the login. Every connection asks once (NumberOfPasswordPrompts
// 1), so a wrong password is tried once per connection and not guessed at.
func askpassAnswer(prompt string, secret []byte, hasKey bool) ([]byte, string) {
	p := strings.ToLower(prompt)
	switch {
	case len(secret) == 0:
		return nil, "the KeePassXC entry has no password to answer with"
	case hasKey && strings.Contains(p, "passphrase"), !hasKey && strings.Contains(p, "password"):
		return secret, ""
	case strings.Contains(p, "yes/no"):
		return nil, "the host key is not known; store it as attachment " + deployHostsFile + " of the entry, or connect once by hand"
	}
	return nil, "no answer for this question"
}

// askpassMain is tufpub started by ssh as its askpass program: it passes the
// question on to the tufpub that runs the transfer and prints the answer.
func askpassMain(socket string) {
	conn, err := net.Dial("unix", socket)
	if err != nil {
		os.Exit(1)
	}
	defer conn.Close()
	fmt.Fprintln(conn, strings.ReplaceAll(strings.Join(os.Args[1:], " "), "\n", " "))
	reply, _ := io.ReadAll(conn)
	if len(reply) < 2 || reply[0] != '1' {
		os.Exit(1)
	}
	os.Stdout.Write(append(reply[1:], '\n'))
}

// serveAskpass answers the questions of ssh on the socket.
func serveAskpass(l net.Listener, secret []byte, hasKey bool) {
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		prompt, _ := bufio.NewReader(conn).ReadString('\n')
		prompt = strings.TrimSpace(prompt)
		answer, refused := askpassAnswer(prompt, secret, hasKey)
		if refused != "" {
			fmt.Fprintf(os.Stderr, "tufpub: %q: %s\n", prompt, refused)
			conn.Write([]byte("0"))
		} else {
			conn.Write(append([]byte("1"), answer...))
		}
		conn.Close()
	}
}

// deployEnv reads the KeePassXC entry for the transfer and prepares what the
// script needs: the target, and a directory in memory with the SSH
// configuration, the key and the host keys. It returns the additions to the
// environment and a function that removes the directory again.
func deployEnv(entry string) (env []string, done func(), err error) {
	if kpDB == "" {
		return nil, nil, fmt.Errorf("-keepass-deploy needs the database it is in (-keepass-db)")
	}
	db := keepassDB()
	fields, err := db.Fields(entry, "UserName", "URL", "Password")
	if err != nil {
		return nil, nil, err
	}
	target, err := parseDeployTarget(fields[1], fields[0])
	if err != nil {
		return nil, nil, fmt.Errorf("KeePassXC entry %s: %w", entry, err)
	}
	secret := []byte(fields[2])
	key, hasKey, err := db.AttachmentOf(entry, deployKeyFile)
	if err != nil {
		return nil, nil, err
	}
	hosts, hasHosts, err := db.AttachmentOf(entry, deployHostsFile)
	if err != nil {
		return nil, nil, err
	}

	// in memory where the system offers that, so that the key never reaches a disk
	base := ""
	if st, err := os.Stat("/dev/shm"); err == nil && st.IsDir() {
		base = "/dev/shm"
	}
	dir, err := os.MkdirTemp(base, "tufpub-deploy-")
	if err != nil {
		return nil, nil, err
	}
	done = func() { os.RemoveAll(dir) }
	write := func(name string, data []byte) (string, error) {
		file := filepath.Join(dir, name)
		if len(data) > 0 && data[len(data)-1] != '\n' {
			data = append(data, '\n') // ssh refuses a key without its last line break
		}
		return file, os.WriteFile(file, data, 0o600)
	}
	keyFile, hostsFile := "", ""
	if hasKey {
		if keyFile, err = write("key", key); err != nil {
			done()
			return nil, nil, err
		}
	}
	if hasHosts {
		if hostsFile, err = write("known_hosts", hosts); err != nil {
			done()
			return nil, nil, err
		}
	}
	config, err := write("ssh_config", []byte(sshConfig(target, keyFile, hostsFile, len(secret) > 0)))
	if err != nil {
		done()
		return nil, nil, err
	}
	env = []string{"DEPLOY_TARGET=" + target.User + "@" + target.Host + ":" + target.Path, "DEPLOY_SSH_CONFIG=" + config}
	if target.Method != "" {
		env = append(env, "DEPLOY_METHOD="+target.Method)
	}
	how := "the keys of your SSH agent or ~/.ssh"
	switch {
	case hasKey:
		how = "the SSH key attached to the entry"
	case len(secret) > 0:
		how = "user name and password"
	}
	fmt.Printf("deploying to %s@%s:%s with %s\n", target.User, target.Host, target.Path, how)

	if hasKey || len(secret) > 0 {
		// ssh asks this program instead of the terminal; the answer travels over
		// a socket only this user can reach and is in no environment or command line
		self, err := os.Executable()
		if err != nil {
			done()
			return nil, nil, err
		}
		socket := filepath.Join(dir, "askpass")
		l, err := net.Listen("unix", socket)
		if err != nil {
			done()
			return nil, nil, err
		}
		go serveAskpass(l, secret, hasKey)
		env = append(env, "SSH_ASKPASS="+self, "SSH_ASKPASS_REQUIRE=force", askpassEnv+"="+socket)
		remove := done
		done = func() { l.Close(); remove() }
	}
	return env, done, nil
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
