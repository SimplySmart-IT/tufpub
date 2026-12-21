package main

// Terminal menu, started by "tufpub" without a command (or "tufpub ui").
//
// The menu shows the state of the repository and collects the few values a
// command needs. It signs nothing itself: every action hands the terminal to
// the same command a script would call, so passphrases, summaries and
// confirmations are exactly those of the command line.

import (
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/creack/pty"

	"tufpub/internal/tuf"
)

// uiTheme holds the colors of the menu; they work on dark and light terminals.
type uiTheme struct {
	Accent, Highlight, OK, Bad, Warn, Dim, Field color.Color
}

var uiThemes = map[string]uiTheme{
	"purple": {
		Accent: lipgloss.Color("#9d6bff"), Highlight: lipgloss.Color("#f07cd8"), OK: lipgloss.Color("#6fdcb0"),
		Bad: lipgloss.Color("#ff6b8b"), Warn: lipgloss.Color("#ffc56b"), Dim: lipgloss.Color("#9a8cb3"),
		Field: lipgloss.Color("#3a2d5c"),
	},
	"classic": {
		Accent: lipgloss.Color("#3fb0b8"), Highlight: lipgloss.Color("#3fb0b8"), OK: lipgloss.Color("#2f9e6a"),
		Bad: lipgloss.Color("#d4544a"), Warn: lipgloss.Color("#c98a1c"), Dim: lipgloss.Color("#7f95a3"),
		Field: lipgloss.Color("#1f4a50"),
	},
}

// uiStyles are the styles of one theme.
type uiStyles struct {
	name                                            string
	frame, box, title, selected, dim, ok, bad, warn lipgloss.Style
	input                                           lipgloss.Style // the field that is typed into
}

func newStyles(name string) uiStyles {
	t, known := uiThemes[name]
	if !known {
		name, t = "classic", uiThemes["classic"]
	}
	return uiStyles{
		name:     name,
		frame:    lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(t.Accent).Padding(0, 1),
		box:      lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(t.Accent).Padding(1, 2),
		title:    lipgloss.NewStyle().Bold(true).Foreground(t.Accent),
		selected: lipgloss.NewStyle().Bold(true).Foreground(t.Highlight),
		dim:      lipgloss.NewStyle().Foreground(t.Dim),
		ok:       lipgloss.NewStyle().Foreground(t.OK),
		bad:      lipgloss.NewStyle().Foreground(t.Bad),
		warn:     lipgloss.NewStyle().Foreground(t.Warn),
		input:    lipgloss.NewStyle().Background(t.Field).Foreground(lipgloss.Color("#ffffff")),
	}
}

// uiState is what the menu shows about the repository; loaded at start and
// after every action.
type uiState struct {
	initialised bool // root metadata exists
	rootOK      bool
	roles       []tuf.RoleStatus
	config      tuf.Config
	paths       []string // all target paths
	sources     []string // Forgejo repositories releases were published from
	signers     tuf.TargetsSigners
	chain       tuf.Chain
	chainErr    error // a signature does not hold, or the root is not the trusted one
	err         error
}

func loadState(r tuf.Repo) uiState {
	var s uiState
	if s.config, s.err = r.LoadConfig(); s.err != nil {
		return s
	}
	if _, err := os.Stat(r.Dir + "/metadata"); err != nil {
		return s
	}
	s.sources = sourceRepos(r.Dir)
	s.chain, s.chainErr = r.Verify()
	root, err := r.RootStatus()
	if err != nil {
		s.err = err
		return s
	}
	s.initialised, s.rootOK = true, root.Complete()
	if s.roles, s.err = r.Status(); s.err != nil {
		return s
	}
	if len(s.roles) > 1 {
		s.paths, s.err = r.TargetPaths()
		s.signers, _ = r.TargetsSigners()
	}
	return s
}

// sourceRepos lists the Forgejo repositories named in sources.json, the note
// of where each published archive came from.
func sourceRepos(dir string) []string {
	var notes map[string]struct {
		Repo string `json:"repo"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "sources.json"))
	if err != nil || json.Unmarshal(data, &notes) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, n := range notes {
		if n.Repo != "" && !seen[n.Repo] {
			seen[n.Repo] = true
			out = append(out, n.Repo)
		}
	}
	sort.Strings(out)
	return out
}

// archives are the published ZIP files; extensions the directories that hold them.
func (s uiState) archives() []string {
	var out []string
	for _, p := range s.paths {
		if strings.HasSuffix(p, ".zip") {
			out = append(out, p)
		}
	}
	return out
}

func (s uiState) extensions() []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range s.archives() {
		if d := path.Dir(p); !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}

// expiryNote describes how long a role is still valid and how urgent that is:
// 0 fine, 1 soon, 2 expired. "Soon" is the last fifth of the role's lifetime of
// days days, so a role signed for a week warns earlier than one signed for a year
// would in proportion, and a freshly signed role never warns.
func expiryNote(s tuf.RoleStatus, days int, now time.Time) (string, int) {
	left := s.Expires.Sub(now)
	soon := time.Duration(days) * 24 * time.Hour / 5
	switch {
	case left <= 0:
		return "EXPIRED " + s.Expires.Format("2006-01-02"), 2
	case left < soon:
		return fmt.Sprintf("%.1f days left", left.Hours()/24), 1
	}
	return fmt.Sprintf("%.0f days left", left.Hours()/24), 0
}

// uiField is one line of a form: a text, or a switch when Toggle is set.
type uiField struct {
	Label, Value, Hint string
	Suggest            []string // Tab cycles through these
	Toggle             bool
	On                 bool
	Optional           bool
	Section            string // heading shown above the field: starts a group
	Secret             bool   // shown as dots
	Back               int    // characters right of the cursor
	Path               int    // Tab completes a path as a shell does: pathAny, or pathDir for directories only
}

const (
	pathAny = iota + 1
	pathDir
)

// completePath completes the last part of a path the way a shell does on Tab:
// to the only match, or as far as all matches agree. It returns the new value
// and, if several entries match, their names to show. "~/" stays as typed.
func completePath(value string, dirsOnly bool) (string, []string) {
	cut := strings.LastIndex(value, "/") + 1
	dir, base := value[:cut], value[cut:]
	look := expandHome(dir)
	if dir == "" {
		look = "."
	}
	if value == "~" {
		return "~/", nil
	}
	entries, err := os.ReadDir(look)
	if err != nil {
		return value, nil
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, base) || (strings.HasPrefix(name, ".") && !strings.HasPrefix(base, ".")) {
			continue
		}
		// a link to a directory counts as one
		st, err := os.Stat(filepath.Join(look, name))
		isDir := err == nil && st.IsDir()
		if dirsOnly && !isDir {
			continue
		}
		if isDir {
			name += "/"
		}
		names = append(names, name)
	}
	switch len(names) {
	case 0:
		return value, nil
	case 1:
		return dir + names[0], nil
	}
	common := names[0]
	for _, n := range names[1:] {
		for !strings.HasPrefix(n, common) {
			common = common[:len(common)-1]
		}
	}
	common = strings.ToValidUTF8(common, "") // never stop inside a character
	if len(common) < len(base) {
		common = base
	}
	return dir + common, names
}

// uiAction is one entry of the menu.
type uiAction struct {
	Key, Label, Hint string
	Group            string                                    // heading it is listed under, set by uiActions
	Fields           func(s uiState) []uiField                 // form to fill in first, if any
	Pick             func(s uiState) []string                  // or: a list to choose one line from
	Args             func(f []uiField, picked string) []string // arguments of the command to run
	Show             bool                                      // show Pick as a plain list, run nothing
	Confirm          string                                    // question asked before the command runs, about the picked line
	Apply            func(m *uiModel, f []uiField) error       // or: change the menu itself, run nothing
	Muted            bool                                      // listed, but not a step here: drawn dimmed and not numbered
}

// cosignHint says what "Add my signature" is for, or why there is nothing to
// add in a repository with one signer.
func cosignHint(s uiState) string {
	if len(s.signers.Trusted) < 2 {
		return "not needed here: one signer signs releases; a second one joins with tufpub join"
	}
	return "sign the newest targets version another signer published, after comparing it"
}

// The menu is grouped by what one does when: the steps of a release in their
// order, what is needed now and then, and the settings.
const (
	groupRelease = "Release"
	groupUpkeep  = "Maintenance"
	groupSetup   = "Setup"
)

var uiGroups = []struct {
	Name string
	Keys []string
}{
	{groupRelease, []string{"publish", "cosign", "deploy"}},
	{groupUpkeep, []string{"renew", "changelog", "withdraw", "verify", "list"}},
	{groupSetup, []string{"switch", "setup", "config"}},
}

// uiActions is the menu, in the order shown.
func uiActions(s uiState) []uiAction {
	all := append(uiCommands(s), uiConfig, uiSwitch)
	var out []uiAction
	for _, g := range uiGroups {
		for _, key := range g.Keys {
			for _, a := range all {
				if a.Key != key {
					continue
				}
				a.Group = g.Name
				out = append(out, a)
			}
		}
	}
	return out
}

// nextStep is the menu entry that follows a command that signed something:
// the transfer. It returns -1 if there is none.
func nextStep(s uiState, done string) int {
	switch done {
	case "publish", "cosign", "renew", "changelog", "withdraw":
		for i, a := range uiActions(s) {
			if a.Key == "deploy" {
				return i
			}
		}
	}
	return -1
}

// todo lists what needs attention, derived from the metadata alone.
func (s uiState) todo(now time.Time) []string {
	var out []string
	if !s.initialised || s.err != nil {
		return nil
	}
	for _, r := range s.roles {
		note, level := expiryNote(r, s.config.ExpiryDays[r.Role], now)
		if level == 0 {
			continue
		}
		what := "run \"Renew snapshot and timestamp\""
		switch r.Role {
		case tuf.Root:
			what = "write the next root version with \"tufpub root\""
		case tuf.Targets:
			what = "the next release renews it, or \"tufpub targets\" without changes"
		}
		out = append(out, fmt.Sprintf("%s: %s. To do: %s.", r.Role, note, what))
	}
	if n, all := len(s.signers.Signed), len(s.signers.Trusted); all > 1 && n < all {
		out = append(out, fmt.Sprintf("targets version %d: %d of %d signers signed. That is enough; the others can add theirs.", s.signers.Version, n, all))
	}
	return out
}

// uiConfig edits the settings of the open repository that live in its
// tufpub.json and are therefore shared with everybody who works on it.
var uiConfig = uiAction{
	Key: "config", Label: "Settings of this repository",
	Hint: "update address and Forgejo server, stored in tufpub.json",
	Fields: func(s uiState) []uiField {
		return []uiField{
			{Section: "Stored in tufpub.json of the repository", Label: "Update address", Value: s.config.BaseURL,
				Hint: "address of the update host that Joomla sites ask for updates, e.g. https://updates.example.org"},
			{Label: "Forgejo server", Value: s.config.Server, Optional: true,
				Hint: "where releases are downloaded from, e.g. https://git.example.org"},
		}
	},
	Apply: func(m *uiModel, f []uiField) error {
		for _, field := range f {
			if field.Value != "" && !strings.HasPrefix(field.Value, "https://") {
				return fmt.Errorf("%s must start with https://", field.Label)
			}
		}
		// a directory that is no repository yet: ask once, so that the file is not
		// left behind where the menu was merely started in the wrong place
		if !m.state.initialised && !fileExists(filepath.Join(m.repo.Dir, "tufpub.json")) && m.asked != "config" {
			m.asked = "config"
			return fmt.Errorf("%s holds no repository yet (no metadata/). Enter again creates tufpub.json here; Esc cancels", m.repo.Dir)
		}
		m.asked = ""
		if err := m.repo.SetConfigStrings(map[string]string{"base_url": strings.TrimRight(f[0].Value, "/"), "server": strings.TrimRight(f[1].Value, "/")}); err != nil {
			return err
		}
		m.state = loadState(m.repo)
		m.flash, m.flashOK = "Saved to tufpub.json; commit the file with the next change.", true
		return nil
	},
}

// uiSwitch opens another repository in the menu, with its own key settings.
var uiSwitch = uiAction{
	Key: "switch", Label: "Repository and keys",
	Hint: "open another repository, or change where keys and API token come from",
	Apply: func(m *uiModel, f []uiField) error {
		// the fields in the order of the dialog
		next := uiSettings{Dir: expandHome(f[0].Value), KeepassDB: expandHome(f[1].Value), KeepassEntry: f[2].Value,
			KeepassToken: f[3].Value, KeepassDeploy: f[4].Value, Keys: expandHome(f[5].Value)}
		token := strings.TrimSpace(f[6].Value)
		note := ""
		abs, err := filepath.Abs(next.Dir)
		if err != nil {
			return err
		}
		if st, err := os.Stat(abs); err != nil || !st.IsDir() {
			return fmt.Errorf("%s is not a directory", abs)
		}
		if (next.KeepassEntry != "" || next.KeepassToken != "" || next.KeepassDeploy != "") && next.KeepassDB == "" {
			return fmt.Errorf("a KeePassXC entry needs the database it is in")
		}
		if next.KeepassDB != "" && next.KeepassEntry == "" && next.KeepassToken == "" && next.KeepassDeploy == "" {
			return fmt.Errorf("the KeePassXC database needs an entry: for the keys, the token or the transfer")
		}
		if next.KeepassDB != "" {
			st, err := os.Stat(next.KeepassDB)
			switch {
			case err == nil && st.IsDir():
				return fmt.Errorf("%s is a directory; give the database file, e.g. %s", next.KeepassDB, filepath.Join(next.KeepassDB, "keys.kdbx"))
			case errors.Is(err, os.ErrNotExist):
				note = " The KeePassXC database does not exist yet: \"Set up this repository\" offers to create it."
			case err != nil:
				return err
			}
		}
		next.Dir = abs
		m.token = token
		m.open(next)
		m.flash, m.flashOK = "Now in "+abs+"."+note, true
		return nil
	},
}

const (
	switchEdit  = "Keys, KeePassXC and API token …"
	switchOther = "Open another directory …"
)

// What a line of the list stands for, besides an index into the remembered repositories.
const (
	refEdit  = -1 // the settings of the open repository
	refOther = -2 // a directory that is not in the list
)

// switchList fills the list of the dialog: the settings of the open
// repository, the other remembered repositories, and a line for a new one.
func (m *uiModel) switchList() {
	m.list, m.refs = []string{switchEdit}, []int{refEdit}
	for i, k := range m.known {
		if k.Dir != m.set.Dir {
			m.list, m.refs = append(m.list, k.Dir), append(m.refs, i)
		}
	}
	m.list, m.refs = append(m.list, switchOther), append(m.refs, refOther)
	m.line = min(m.line, len(m.list)-1)
}

// switchGroup is the heading a line of that list stands under, and what
// Enter does there.
func (m uiModel) switchGroup(line int) (heading, hint string) {
	switch m.refs[line] {
	case refEdit:
		return "Open now", "Enter: change where keys, KeePassXC entries and API token come from"
	case refOther:
		return "New", "Enter: type the directory of a repository that is not listed"
	}
	return "Switch to", "Enter: open it with its remembered settings · x: forget it"
}

// switchForm is the dialog for the directory and the key settings of u.
func (m *uiModel) switchForm(u uiSettings, token string) {
	var dirs []string
	for _, k := range m.known {
		dirs = append(dirs, k.Dir)
	}
	m.fields = []uiField{
		{Section: "Repository", Label: "Directory", Value: u.Dir,
			Hint: "Tab completes a typed path", Suggest: dirs, Path: pathDir},
		{Section: "Keys, token and login in KeePassXC (recommended)", Label: "Database", Value: u.KeepassDB,
			Hint: "the .kdbx file; setup offers to create a missing one; empty: no KeePassXC", Optional: true, Path: pathAny},
		{Label: "Entry for the keys", Value: u.KeepassEntry,
			Hint: "its password is the passphrase of the keys, e.g. tufpub/updates", Optional: true},
		{Label: "Entry for the API token", Value: u.KeepassToken,
			Hint: "its password is the Forgejo API token, e.g. tufpub/forgejo", Optional: true},
		{Label: "Entry for the transfer", Value: u.KeepassDeploy,
			Hint: "where the files go: URL sftp://host/path or s3://host/bucket, with user name and password or key", Optional: true},
		{Section: "Keys in a directory, if not in KeePassXC", Label: "Keys directory", Value: u.Keys,
			Hint: "directory with the key files; empty if they are in KeePassXC only", Optional: true, Path: pathDir},
		{Section: "Forgejo API token, if not from KeePassXC", Label: "API token", Value: token, Secret: true,
			Hint: "kept for this session only, never written; empty: $FORGEJO_TOKEN", Optional: true},
	}
	m.suggest = -1
	for i, d := range dirs {
		if d == u.Dir {
			m.suggest = i
		}
	}
	m.focus, m.screen = 0, uiForm
}

// switchPick acts on the chosen line of the list of repositories.
func (m uiModel) switchPick() (tea.Model, tea.Cmd) {
	switch ref := m.refs[m.line]; ref {
	case refOther: // another directory: an empty form
		m.switchForm(uiSettings{}, "")
	case refEdit: // the open one: its settings
		m.switchForm(m.set, m.token)
	default:
		next := m.known[ref]
		if st, err := os.Stat(next.Dir); err != nil || !st.IsDir() {
			m.flash, m.flashOK = next.Dir+" is not there any more.", false
			return m, nil
		}
		m.token = "" // a typed token belongs to one server: not carried over
		m.open(next)
		m.screen, m.flash, m.flashOK = uiMenu, "Now in "+next.Dir+".", true
	}
	return m, nil
}

func uiCommands(s uiState) []uiAction {
	if !s.initialised {
		return []uiAction{{
			Key: "setup", Label: "Set up this repository",
			Hint: "create the keys and the first root metadata",
			Args: func([]uiField, string) []string { return []string{"setup"} },
		}}
	}
	dry := uiField{Label: "Dry run", Toggle: true, Hint: "show what would happen and stop"}
	return []uiAction{
		{
			Key: "publish", Label: "Publish a release",
			Hint: "download a published release, check it, confirm, sign",
			Fields: func(s uiState) []uiField {
				hint := "owner/name on the Forgejo server"
				if len(s.sources) > 0 {
					hint += "; Tab: those published from before"
				}
				return []uiField{
					{Label: "Repository", Hint: hint, Suggest: s.sources},
					{Label: "Tag", Hint: "tag of the published release, e.g. 1.2.0"},
					{Label: "Pre-release", Toggle: true, Hint: "accept a release marked as pre-release"},
					dry,
				}
			},
			Args: func(f []uiField, _ string) []string {
				a := []string{"publish", "-source", f[0].Value, "-tag", f[1].Value}
				if f[2].On {
					a = append(a, "-prerelease")
				}
				if f[3].On {
					a = append(a, "-dry-run")
				}
				return a
			},
		},
		{
			Key: "changelog", Label: "Correct a changelog",
			Hint: "replace the published changelog.xml of an extension by an edited file",
			Fields: func(s uiState) []uiField {
				return []uiField{
					{Label: "Extension", Hint: "directory of the extension; Tab: the published ones", Suggest: s.extensions()},
					{Label: "File", Hint: "path of the edited changelog.xml; Tab completes the path", Path: pathAny},
					{Label: "Keep published", Toggle: true, Hint: "take only versions that are missing so far"},
					dry,
				}
			},
			Args: func(f []uiField, _ string) []string {
				a := []string{"changelog", "-path", f[0].Value, "-file", f[1].Value}
				if f[2].On {
					a = append(a, "-keep-published")
				}
				if f[3].On {
					a = append(a, "-dry-run")
				}
				return a
			},
		},
		{
			Key: "withdraw", Label: "Withdraw an archive",
			Hint:    "take a published archive back",
			Pick:    func(s uiState) []string { return s.archives() },
			Confirm: "Withdraw this archive? Joomla sites that use it will no longer be offered this version.",
			Args:    func(_ []uiField, picked string) []string { return []string{"withdraw", picked} },
		},
		{
			Key: "renew", Label: "Renew snapshot and timestamp",
			Hint: "sign both again, for example before the snapshot expires",
			Args: func([]uiField, string) []string { return []string{"renew"} },
		},
		{
			Key: "cosign", Label: "Add my signature",
			Hint: cosignHint(s), Muted: len(s.signers.Trusted) < 2,
			Args: func([]uiField, string) []string { return []string{"cosign"} },
		},
		{
			Key: "deploy", Label: "Transfer to the update host",
			Hint: "check every file against the signed metadata, then transfer it",
			Fields: func(uiState) []uiField {
				return []uiField{
					{Label: "Metadata only", Toggle: true, Hint: "transfer metadata/ alone, as after renewing"},
					{Label: "Dry run", Toggle: true, Hint: "show what would be transferred"},
				}
			},
			Args: func(f []uiField, _ string) []string {
				a := []string{"deploy"}
				if f[0].On {
					a = append(a, "-metadata-only")
				}
				if f[1].On {
					a = append(a, "-dry-run")
				}
				return a
			},
		},
		{
			Key: "verify", Label: "Check the signatures",
			Hint: "every signature from the first root on, the way a Joomla site checks them",
			Args: func([]uiField, string) []string { return []string{"verify"} },
		},
		{
			Key: "list", Label: "Published files",
			Hint: "what the update host offers to Joomla sites: archives, updates.xml and changelog.xml",
			Pick: func(s uiState) []string { return s.paths }, Show: true,
		},
	}
}

const (
	uiMenu = iota
	uiForm
	uiPick
	uiConfirm
	uiOutput
)

type uiModel struct {
	repo       tuf.Repo
	set        uiSettings // the repository and where its keys come from
	known      []uiSettings
	run        *uiRun // the command in the output pane
	token      string // Forgejo API token typed in the dialog: for this session, never stored
	asked      string // a question asked in a form that the next Enter answers with yes
	styles     uiStyles
	state      uiState
	screen     int
	cursor     int // menu
	action     uiAction
	fields     []uiField
	focus      int
	suggest    int
	candidates []string // matches of the last path completion, shown below the field
	list       []string
	refs       []int // for the list of repositories: what each line stands for
	line       int
	flash      string
	flashOK    bool
	width      int
	height     int
}

func (m uiModel) Init() tea.Cmd { return nil }

func (m uiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.run != nil && !m.run.done {
			rows, cols := m.paneSize()
			_ = pty.Setsize(m.run.tty, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)})
		}
	case uiOutMsg:
		if m.run != nil {
			m.run.text.Write(msg)
			return m, m.run.next()
		}
	case uiExitMsg:
		if m.run != nil {
			m.run.done, m.run.err = true, msg.err
		}
	case tea.PasteMsg:
		switch {
		case m.screen == uiOutput && !m.run.done:
			_, _ = io.WriteString(m.run.tty, msg.Content)
		case m.screen == uiForm && !m.fields[m.focus].Toggle:
			f := &m.fields[m.focus]
			f.Value, f.Back, _ = editText(f.Value, f.Back, "", strings.TrimSpace(strings.ReplaceAll(msg.Content, "\n", " ")))
		}
	case tea.KeyPressMsg:
		key := msg.String()
		if m.screen == uiOutput {
			return m.outputKey(msg)
		}
		if key == "ctrl+c" {
			return m, tea.Quit
		}
		switch m.screen {
		case uiMenu:
			return m.menuKey(key)
		case uiForm:
			return m.formKey(key, msg.Text)
		case uiPick:
			return m.pickKey(key)
		case uiConfirm:
			switch key {
			case "y":
				return m.start(m.action.Args(nil, m.list[m.line]))
			case "n", "esc", "q":
				m.screen = uiPick
			}
		}
	}
	return m, nil
}

func (m uiModel) menuKey(key string) (tea.Model, tea.Cmd) {
	actions := uiActions(m.state)
	switch key {
	case "q", "esc":
		return m, tea.Quit
	case "up", "k":
		m.cursor = (m.cursor + len(actions) - 1) % len(actions)
	case "down", "j":
		m.cursor = (m.cursor + 1) % len(actions)
	case "r":
		m.state, m.flash = loadState(m.repo), ""
	case "s", "e":
		want := map[string]string{"s": "switch", "e": "config"}[key]
		for i, a := range actions {
			if a.Key == want {
				m.cursor = i
			}
		}
		return m.menuKey("enter")
	case "T":
		next := "classic"
		if m.styles.name == "classic" {
			next = "purple"
		}
		m.styles = newStyles(next)
		saveTheme(themeFile(), next)
	case "enter":
		m.action = actions[m.cursor]
		m.flash = ""
		switch {
		case m.action.Key == "switch":
			// the repositories opened before, to choose from; the form only for a new one or for changes
			m.line = 0
			m.switchList()
			m.screen = uiPick
			return m, nil
		case m.action.Fields != nil:
			m.fields, m.focus, m.suggest, m.screen = m.action.Fields(m.state), 0, -1, uiForm
		case m.action.Pick != nil:
			m.list, m.line, m.screen = m.action.Pick(m.state), 0, uiPick
			if len(m.list) == 0 {
				m.screen, m.flash, m.flashOK = uiMenu, "Nothing is published yet.", false
			}
		default:
			return m.start(m.action.Args(nil, ""))
		}
	}
	return m, nil
}

func (m uiModel) formKey(key, text string) (tea.Model, tea.Cmd) {
	f := &m.fields[m.focus]
	if key != "enter" {
		m.asked = "" // anything but a second Enter withdraws the yes
	}
	if key != "tab" {
		m.candidates = nil
	}
	switch key {
	case "esc":
		m.screen = uiMenu
	case "up", "shift+tab":
		m.focus, m.suggest = (m.focus+len(m.fields)-1)%len(m.fields), -1
	case "down":
		m.focus, m.suggest = (m.focus+1)%len(m.fields), -1
	case "tab":
		// known values are gone through while the field is empty or still shows one of them;
		// once something else is typed, Tab completes it as a path
		cycling := len(f.Suggest) > 0 && (f.Value == "" || (m.suggest >= 0 && f.Value == f.Suggest[m.suggest]))
		if f.Path > 0 && !cycling {
			f.Value, m.candidates = completePath(f.Value, f.Path == pathDir)
			f.Back = 0
			return m, nil
		}
		if cycling {
			m.suggest = (m.suggest + 1) % len(f.Suggest)
			f.Value, f.Back = f.Suggest[m.suggest], 0
			if m.action.Key == "switch" {
				// a repository opened before brings its key settings along
				known := m.known[m.suggest]
				m.fields[1].Value, m.fields[2].Value, m.fields[3].Value, m.fields[4].Value, m.fields[5].Value = known.KeepassDB, known.KeepassEntry, known.KeepassToken, known.KeepassDeploy, known.Keys
				m.fields[6].Value = "" // a token belongs to one server: not carried over
			}
		} else {
			m.focus, m.suggest = (m.focus+1)%len(m.fields), -1
		}
	case "enter":
		for i, field := range m.fields {
			if !field.Toggle && !field.Optional && strings.TrimSpace(field.Value) == "" {
				m.focus, m.flash, m.flashOK = i, field.Label+" is needed.", false
				return m, nil
			}
		}
		for i := range m.fields {
			m.fields[i].Value = strings.TrimSpace(m.fields[i].Value)
		}
		if m.action.Apply != nil {
			if err := m.action.Apply(&m, m.fields); err != nil {
				m.flash, m.flashOK = err.Error(), false
				return m, nil
			}
			m.screen = uiMenu
			return m, nil
		}
		return m.start(m.action.Args(m.fields, ""))
	default:
		if f.Toggle {
			if key == "left" || key == "right" || key == "space" {
				f.On = !f.On
			}
			return m, nil
		}
		f.Value, f.Back, _ = editText(f.Value, f.Back, key, text)
	}
	return m, nil
}

func (m uiModel) pickKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc", "q":
		m.screen = uiMenu
	case "up", "k":
		m.line = max(m.line-1, 0)
	case "down", "j":
		m.line = min(m.line+1, len(m.list)-1)
	case "pgup":
		m.line = max(m.line-m.rows(), 0)
	case "pgdown":
		m.line = min(m.line+m.rows(), len(m.list)-1)
	case "x":
		// forget a remembered repository; the open one stays
		if m.action.Key == "switch" && m.refs[m.line] >= 0 {
			at := m.refs[m.line]
			gone := m.known[at].Dir
			m.known = append(append([]uiSettings{}, m.known[:at]...), m.known[at+1:]...)
			saveSettings(settingsFile(), m.known)
			m.switchList()
			m.flash, m.flashOK = "Forgot "+gone+". Nothing was deleted there.", true
		}
	case "enter":
		if m.action.Key == "switch" {
			return m.switchPick()
		}
		if m.action.Show {
			m.screen = uiMenu
			return m, nil
		}
		if m.action.Confirm != "" {
			m.screen = uiConfirm
			return m, nil
		}
		return m.start(m.action.Args(nil, m.list[m.line]))
	}
	return m, nil
}

// rows is how many list lines fit below the heading.
func (m uiModel) rows() int {
	if m.height <= 0 {
		return 15
	}
	return max(m.height-16, 3)
}

func (m uiModel) View() tea.View {
	st := m.styles
	var b strings.Builder
	b.WriteString(st.title.Render("tufpub") + st.dim.Render("  "+Version+"  ·  signed updates for Joomla extensions") + "\n")
	if !(m.screen == uiMenu && m.compact()) {
		b.WriteString("\n")
	}

	switch m.screen {
	case uiMenu:
		b.WriteString(m.viewState())
		for _, line := range m.state.todo(time.Now()) {
			b.WriteString(st.warn.Render("! "+line) + "\n")
		}
		b.WriteString("\n")
		group, step := "", 0
		roomy := m.height == 0 || m.height >= 34 // blank lines between the groups only where they fit
		for i, a := range uiActions(m.state) {
			// the heading stands in front of the first entry of its group
			column := strings.Repeat(" ", uiColumn)
			if a.Group != group {
				if group != "" && roomy {
					b.WriteString("\n")
				}
				group, step = a.Group, 0
				column = st.title.Render(fmt.Sprintf("%-*s", uiColumn, group))
			}
			// the steps of a release are numbered: that is their order
			number := "   "
			// and so are the first steps in a directory that is no repository yet
			if a.Muted {
				number = "·  "
			} else if step++; group == groupRelease || !m.state.initialised {
				number = fmt.Sprintf("%d  ", step)
			}
			label := a.Label
			if a.Muted {
				label += "  (single signer)"
			}
			if i == m.cursor {
				hint := []rune("  " + a.Hint)
				if room := m.width - 4 - uiColumn - len([]rune("› "+number+label)); m.width > 0 && len(hint) > room {
					hint = append(hint[:max(room-1, 0)], '…') // one line, whatever the width
				}
				b.WriteString(column + st.selected.Render("› "+number+label) + st.dim.Render(string(hint)) + "\n")
			} else if a.Muted {
				b.WriteString(column + "  " + st.dim.Render(number+label) + "\n")
			} else {
				b.WriteString(column + "  " + st.dim.Render(number) + label + "\n")
			}
		}
		b.WriteString("\n" + m.viewFlash())
		b.WriteString(st.dim.Render("↑/↓ choose · Enter run · e settings · s repository and keys · r reload · T theme · q quit"))
	case uiOutput:
		b.WriteString(m.viewOutput())
	default:
		// everything but the menu is a dialog: a box in the middle of the screen
		box := st.box.Width(max(40, min(m.width-8, 78))).Render(m.viewDialog())
		if m.width > 8 && m.height > 6 {
			box = lipgloss.Place(m.width-4, m.height-4, lipgloss.Center, lipgloss.Center, box)
		}
		b.WriteString(box)
	}

	// the whole terminal, like a full-screen program
	frame := st.frame
	if m.width > 4 && m.height > 2 {
		frame = frame.Width(m.width).Height(m.height)
	}
	v := tea.NewView(frame.Render(b.String()))
	v.AltScreen = true
	v.WindowTitle = "tufpub"
	return v
}

// inputWindow is the part of value that fits a field of the given width, with
// the cursor back characters before the end, and padded to that width. A
// longer value scrolls sideways so that the cursor stays in view.
func inputWindow(value []rune, back, width int) string {
	back = max(0, min(back, len(value)))
	at := len(value) - back
	text := append(append(append([]rune{}, value[:at]...), '▏'), value[at:]...)
	if width < 4 {
		return string(text)
	}
	first := 0
	if len(text) > width {
		// the cursor near the right edge, with a little of what follows it
		first = max(0, min(at+min(back, width/2)-width+1, len(text)-width))
	}
	text = text[first:min(len(text), first+width)]
	if first > 0 {
		text[0] = '…'
	}
	return string(text) + strings.Repeat(" ", width-len(text))
}

// viewDialog is the content of the open dialog: a form, a list or a question.
// Each field takes a line for its label and one for its value; the focused
// one shows its hint below.
func (m uiModel) viewDialog() string {
	st := m.styles
	var b strings.Builder
	b.WriteString(st.title.Render(m.action.Label))
	if m.screen == uiForm {
		b.WriteString(st.dim.Render(fmt.Sprintf("  field %d of %d", m.focus+1, len(m.fields))))
	}
	b.WriteString("\n")

	switch m.screen {
	case uiForm:
		// Every field has the same shape, active or not: its label, and below it its
		// value. Only the highlight moves, so nothing jumps when the field changes.
		width := max(40, min(m.width-8, 78)) - 6 // the room inside the box
		var lines []string
		from, to := 0, 0 // the lines of the active field
		for i, f := range m.fields {
			if f.Section != "" {
				if len(lines) > 0 && !m.compact() {
					lines = append(lines, "")
				}
				lines = append(lines, st.title.Render(f.Section))
			}
			active := i == m.focus
			if active {
				from = len(lines)
			}
			note := ""
			switch {
			case f.Toggle:
			case f.Optional:
				note = st.dim.Render("  optional")
			case strings.TrimSpace(f.Value) == "":
				note = st.warn.Render("  needed")
			}
			if active {
				lines = append(lines, st.selected.Render("❯ "+f.Label)+note)
			} else {
				lines = append(lines, "  "+f.Label+note)
			}
			value := []rune(f.Value)
			if f.Secret {
				value = []rune(strings.Repeat("•", len(value)))
			}
			switch {
			case f.Toggle && f.On:
				lines = append(lines, "  ‹ "+st.ok.Render("yes")+" ›")
			case f.Toggle:
				lines = append(lines, "  ‹ "+st.dim.Render("no")+" ›")
			case active:
				lines = append(lines, "  "+st.input.Render(inputWindow(value, f.Back, width-2)))
			case len(value) == 0:
				lines = append(lines, "  "+st.dim.Render("–"))
			default:
				// a value that is too long shows its end, where paths and addresses differ
				if room := width - 2; len(value) > room {
					value = append([]rune("…"), value[len(value)-room+1:]...)
				}
				lines = append(lines, "  "+st.dim.Render(string(value)))
			}
			if active {
				to = len(lines)
			}
		}
		// a form longer than the terminal scrolls, keeping the active field in view
		if room := m.height - 14; m.height > 0 && len(lines) > max(room, 4) {
			room = max(room, 4)
			first := max(0, min(from-(room-(to-from))/2, len(lines)-room))
			if from > 0 && m.fields[m.focus].Section != "" && first == from {
				first-- // with the heading of its section
			}
			shown := append([]string{}, lines[first:first+room]...)
			if first > 0 {
				shown[0] = st.dim.Render("  ↑ more")
			}
			if first+room < len(lines) {
				shown[room-1] = st.dim.Render("  ↓ more")
			}
			lines = shown
		}
		b.WriteString("\n" + strings.Join(lines, "\n") + "\n\n")

		// what belongs into the active field, always at the same place
		f := m.fields[m.focus]
		b.WriteString(st.dim.Render(f.Hint) + "\n")
		if len(m.candidates) > 0 {
			shown, more := m.candidates, ""
			if len(shown) > 8 {
				shown, more = shown[:8], fmt.Sprintf("  … %d more", len(m.candidates)-8)
			}
			b.WriteString(strings.Join(shown, "  ") + st.dim.Render(more) + "\n")
		}
		b.WriteString("\n" + m.viewFlash())
		help := "←/→ cursor · "
		switch {
		case f.Toggle:
			help = "Space switch · "
		case f.Path > 0 || len(f.Suggest) > 0:
			help += "Tab complete · "
		}
		b.WriteString(st.dim.Render("↑/↓ field · " + help + "Enter confirm · Esc cancel"))
	case uiPick:
		if m.action.Key == "switch" {
			// grouped like the menu: the heading in front of the first line of its group
			b.WriteString("\n")
			if m.flash != "" {
				b.WriteString(m.viewFlash() + "\n")
			}
			width := max(40, min(m.width-8, 78)) - 6 - 12
			cut := func(line string) string {
				if r := []rune(line); len(r) > width {
					return "…" + string(r[len(r)-width+1:])
				}
				return line
			}
			group := ""
			for i, line := range m.list {
				heading, _ := m.switchGroup(i)
				column := strings.Repeat(" ", 10)
				if heading != group {
					if group != "" && !m.compact() {
						b.WriteString("\n")
					}
					group, column = heading, st.title.Render(fmt.Sprintf("%-10s", heading))
					if m.refs[i] == refEdit {
						// which repository that is, then what can be changed about it
						b.WriteString(column + "  " + st.dim.Render(cut(m.set.Dir)) + "\n")
						column = strings.Repeat(" ", 10)
					}
				}
				line = cut(line)
				if i == m.line {
					b.WriteString(column + st.selected.Render("❯ "+line) + "\n")
				} else {
					b.WriteString(column + "  " + line + "\n")
				}
			}
			_, hint := m.switchGroup(m.line)
			b.WriteString("\n" + st.dim.Render(hint) + "\n")
			b.WriteString("\n" + st.dim.Render("↑/↓ choose · Enter select · Esc cancel"))
			break
		}
		b.WriteString(st.dim.Render(fmt.Sprintf("%d entries", len(m.list))) + "\n\n")
		b.WriteString(m.viewFlash())
		rows := m.rows()
		first := max(0, min(m.line-rows/2, len(m.list)-rows))
		for i := first; i < min(first+rows, len(m.list)); i++ {
			if i == m.line {
				b.WriteString(st.selected.Render("❯ "+m.list[i]) + "\n")
			} else {
				b.WriteString("  " + m.list[i] + "\n")
			}
		}
		help := "↑/↓ choose · Enter select · Esc cancel"
		if m.action.Show {
			help = "↑/↓ scroll · Esc close"
		}
		b.WriteString("\n" + st.dim.Render(help))
	case uiConfirm:
		b.WriteString("\n" + st.selected.Render(m.list[m.line]) + "\n\n")
		b.WriteString(st.warn.Render(m.action.Confirm) + "\n\n")
		b.WriteString(st.dim.Render("y yes · n no"))
	}
	return b.String()
}

func (m uiModel) viewFlash() string {
	if m.flash == "" {
		return ""
	}
	if m.flashOK {
		return m.styles.ok.Render(m.flash) + "\n"
	}
	return m.styles.bad.Render(m.flash) + "\n"
}

// viewState is the panel above the menu: where we are and what expires when.
// compact reports a terminal too short for the whole menu: settings that are
// fine are then left out of the panel, and so are the blank lines.
// uiColumn is the width of the column with the headings.
const uiColumn = 13

func (m uiModel) compact() bool {
	return m.height > 0 && m.height < 32
}

func (m uiModel) viewState() string {
	st, s := m.styles, m.state
	var b strings.Builder
	// grouped like the menu: the heading stands in front of the first line of its group
	group := ""
	line := func(heading, label, value string) {
		if m.compact() && label != "Directory" && !strings.Contains(value, "not set") {
			return // what is fine is not shown where room is short
		}
		column := strings.Repeat(" ", uiColumn)
		if heading != group {
			group, column = heading, st.title.Render(fmt.Sprintf("%-*s", uiColumn, heading))
		}
		b.WriteString(column + st.dim.Render(fmt.Sprintf("%-11s", label)) + value + "\n")
	}
	line("Update host", "Directory", m.repo.Dir)
	if s.config.BaseURL != "" {
		line("Update host", "Address", s.config.BaseURL)
	}
	switch {
	case m.set.KeepassDeploy != "" && m.set.KeepassDB != "":
		line("Update host", "Transfer", "KeePassXC entry "+m.set.KeepassDeploy)
	case fileExists(filepath.Join(m.repo.Dir, ".deploy.env")) || os.Getenv("DEPLOY_TARGET") != "":
		line("Update host", "Transfer", ".deploy.env or the environment")
	}
	line("Signing", "Keys", m.set.keysLabel())
	server := s.config.Server
	if server == "" {
		server = m.styles.warn.Render("not set (e sets it)")
	}
	line("Forgejo", "Server", server)
	switch {
	case m.token != "":
		line("Forgejo", "API token", "typed in for this session")
	case os.Getenv("FORGEJO_TOKEN") != "":
		line("Forgejo", "API token", "$FORGEJO_TOKEN")
	case m.set.KeepassToken != "" && m.set.KeepassDB != "":
		line("Forgejo", "API token", "KeePassXC entry "+m.set.KeepassToken)
	default:
		line("Forgejo", "API token", m.styles.warn.Render("not set (s sets it; publishing a release needs it)"))
	}
	if !m.compact() {
		b.WriteString("\n")
	}

	switch {
	case s.err != nil:
		b.WriteString(st.bad.Render("Cannot read the metadata: "+s.err.Error()) + "\n")
		return b.String()
	case !s.initialised:
		b.WriteString(st.warn.Render("No metadata here yet.") + "\n")
		return b.String()
	}
	if s.chainErr != nil {
		b.WriteString(st.bad.Render("The signatures do not verify, nothing can be signed or transferred:") + "\n")
		b.WriteString(st.bad.Render(s.chainErr.Error()) + "\n")
	}
	if !s.rootOK {
		b.WriteString(st.bad.Render("The newest root version lacks signatures (tufpub status shows which).") + "\n")
	}
	now := time.Now()
	for i, r := range s.roles {
		column := strings.Repeat(" ", uiColumn)
		if i == 0 {
			column = st.title.Render(fmt.Sprintf("%-*s", uiColumn, "Metadata"))
		}
		b.WriteString(column)
		note, level := expiryNote(r, s.config.ExpiryDays[r.Role], now)
		style := []lipgloss.Style{st.ok, st.warn, st.bad}[level]
		extra := ""
		if r.Role == tuf.Targets {
			extra = st.dim.Render("  " + count(r.Targets, "file") + ", " + count(len(s.extensions()), "extension"))
			if len(s.signers.Trusted) > 1 {
				extra += st.dim.Render(fmt.Sprintf(", %d of %d signatures", len(s.signers.Signed), len(s.signers.Trusted)))
			}
		}
		b.WriteString(fmt.Sprintf("%-10s %s  %s%s\n", r.Role, st.dim.Render(fmt.Sprintf("v%-4d", r.Version)), style.Render(note), extra))
	}
	if len(s.roles) < len(tuf.Roles) {
		b.WriteString(st.warn.Render("Metadata is missing for at least one role.") + "\n")
	}
	return b.String()
}

// uiSettings is one repository and where its keys come from. The menu
// remembers them per directory in <user config>/tufpub/repositories.json:
// paths and the name of an entry, never a key or a passphrase.
type uiSettings struct {
	Dir           string `json:"dir"`
	Keys          string `json:"keys,omitempty"`
	KeepassDB     string `json:"keepass_db,omitempty"`
	KeepassEntry  string `json:"keepass_entry,omitempty"`
	KeepassToken  string `json:"keepass_token,omitempty"`  // entry with the Forgejo API token
	KeepassDeploy string `json:"keepass_deploy,omitempty"` // entry with target and login of the update host
}

// options are handed to every command. All of them are always given, empty
// ones too, so that a command started for another repository does not fall
// back to the environment variables of the one the menu was started in.
func (u uiSettings) options() []string {
	return []string{"-repo", u.Dir, "-keys", u.Keys, "-keepass-db", u.KeepassDB, "-keepass-entry", u.KeepassEntry,
		"-keepass-token", u.KeepassToken, "-keepass-deploy", u.KeepassDeploy}
}

func (u uiSettings) keysLabel() string {
	keepass := u.KeepassDB != "" && u.KeepassEntry != ""
	switch {
	case u.Keys != "" && keepass:
		return "directory " + u.Keys + ", passphrase from KeePassXC entry " + u.KeepassEntry
	case u.Keys != "":
		return "directory " + u.Keys
	case keepass:
		return "KeePassXC entry " + u.KeepassEntry
	}
	return "not set (s sets them; signing needs them)"
}

// count is "1 file" or "3 files".
func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func fileExists(file string) bool {
	st, err := os.Stat(file)
	return err == nil && !st.IsDir()
}

func expandHome(p string) string {
	if home, err := os.UserHomeDir(); err == nil && (p == "~" || strings.HasPrefix(p, "~/")) {
		return filepath.Join(home, p[1:])
	}
	return p
}

// themeFile holds the theme chosen with T, next to the remembered repositories.
func themeFile() string {
	if file := settingsFile(); file != "" {
		return filepath.Join(filepath.Dir(file), "menu.json")
	}
	return ""
}

// startTheme is the theme to start with: the one asked for in the
// environment, else the one chosen last time.
func startTheme(env, file string) string {
	if env != "" {
		return env
	}
	var saved struct {
		Theme string `json:"theme"`
	}
	if data, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(data, &saved)
	}
	return saved.Theme
}

// saveTheme remembers the theme; errors are ignored, it is only a convenience.
func saveTheme(file, name string) {
	if file == "" {
		return
	}
	if data, err := json.Marshal(map[string]string{"theme": name}); err == nil && os.MkdirAll(filepath.Dir(file), 0o700) == nil {
		_ = os.WriteFile(file, append(data, '\n'), 0o600)
	}
}

func settingsFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "tufpub", "repositories.json")
}

// loadSettings returns the remembered repositories, the one used last first.
func loadSettings(file string) []uiSettings {
	var list []uiSettings
	if data, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(data, &list)
	}
	return list
}

// remember puts u first in the list and drops an older note of its directory.
func remember(list []uiSettings, u uiSettings) []uiSettings {
	out := []uiSettings{u}
	for _, k := range list {
		if k.Dir != u.Dir {
			out = append(out, k)
		}
	}
	return out
}

// saveSettings writes the list; errors are ignored, it is only a convenience.
func saveSettings(file string, list []uiSettings) {
	if file == "" {
		return
	}
	if data, err := json.MarshalIndent(list, "", "  "); err == nil && os.MkdirAll(filepath.Dir(file), 0o700) == nil {
		_ = os.WriteFile(file, append(data, '\n'), 0o600)
	}
}

// open makes u the repository of the menu and remembers it.
func (m *uiModel) open(u uiSettings) {
	m.set, m.repo = u, tuf.Repo{Dir: u.Dir}
	m.state, m.cursor = loadState(m.repo), 0
	m.known = remember(m.known, u)
	saveSettings(settingsFile(), m.known)
}

// runUI starts the menu for the repository in dir. Key settings given by an
// option or the environment win; without any, those remembered for the
// directory are used.
func runUI(dir string) error {
	u := uiSettings{Dir: dir, Keys: keysDir, KeepassDB: kpDB, KeepassEntry: kpEntry, KeepassToken: kpToken, KeepassDeploy: kpDeploy}
	if abs, err := filepath.Abs(dir); err == nil {
		u.Dir = abs
	}
	m := uiModel{known: loadSettings(settingsFile()), styles: newStyles(startTheme(os.Getenv("TUFPUB_THEME"), themeFile()))}
	if u.Keys == "" && u.KeepassDB == "" && u.KeepassEntry == "" && u.KeepassToken == "" && u.KeepassDeploy == "" {
		for _, k := range m.known {
			if k.Dir == u.Dir {
				u = k
			}
		}
	}
	m.open(u)
	_, err := tea.NewProgram(m).Run()
	return err
}
