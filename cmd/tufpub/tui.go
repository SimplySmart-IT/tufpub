package main

// Terminal menu, started by "tufpub" without a command (or "tufpub ui").
//
// The menu shows the state of the repository and collects the few values a
// command needs. It signs nothing itself: every action hands the terminal to
// the same command a script would call, so passphrases, summaries and
// confirmations are exactly those of the command line.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"tufpub/internal/tuf"
)

// uiTheme holds the colors of the menu; they work on dark and light terminals.
type uiTheme struct {
	Accent, Highlight, OK, Bad, Warn, Dim color.Color
}

var uiThemes = map[string]uiTheme{
	"purple": {
		Accent: lipgloss.Color("#9d6bff"), Highlight: lipgloss.Color("#f07cd8"), OK: lipgloss.Color("#6fdcb0"),
		Bad: lipgloss.Color("#ff6b8b"), Warn: lipgloss.Color("#ffc56b"), Dim: lipgloss.Color("#9a8cb3"),
	},
	"classic": {
		Accent: lipgloss.Color("#3fb0b8"), Highlight: lipgloss.Color("#3fb0b8"), OK: lipgloss.Color("#2f9e6a"),
		Bad: lipgloss.Color("#d4544a"), Warn: lipgloss.Color("#c98a1c"), Dim: lipgloss.Color("#7f95a3"),
	},
}

// uiStyles are the styles of one theme.
type uiStyles struct {
	name                                            string
	frame, box, title, selected, dim, ok, bad, warn lipgloss.Style
}

func newStyles(name string) uiStyles {
	t, known := uiThemes[name]
	if !known {
		name, t = "purple", uiThemes["purple"]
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
	}
	return s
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
	Fields           func(s uiState) []uiField                 // form to fill in first, if any
	Pick             func(s uiState) []string                  // or: a list to choose one line from
	Args             func(f []uiField, picked string) []string // arguments of the command to run
	Show             bool                                      // show Pick as a plain list, run nothing
	Confirm          string                                    // question asked before the command runs, about the picked line
	Apply            func(m *uiModel, f []uiField) error       // or: change the menu itself, run nothing
}

func uiActions(s uiState) []uiAction {
	return append(uiCommands(s), uiSwitch)
}

// uiSwitch opens another repository in the menu, with its own key settings.
var uiSwitch = uiAction{
	Key: "switch", Label: "Repository and keys",
	Hint: "open another repository, or change where keys and API token come from",
	Apply: func(m *uiModel, f []uiField) error {
		// the fields in the order of the dialog
		next := uiSettings{Dir: expandHome(f[0].Value), KeepassDB: expandHome(f[1].Value), KeepassEntry: f[2].Value,
			KeepassToken: f[3].Value, Keys: expandHome(f[4].Value)}
		token := strings.TrimSpace(f[5].Value)
		note := ""
		abs, err := filepath.Abs(next.Dir)
		if err != nil {
			return err
		}
		if st, err := os.Stat(abs); err != nil || !st.IsDir() {
			return fmt.Errorf("%s is not a directory", abs)
		}
		if (next.KeepassEntry != "" || next.KeepassToken != "") && next.KeepassDB == "" {
			return fmt.Errorf("a KeePassXC entry needs the database it is in")
		}
		if next.KeepassDB != "" && next.KeepassEntry == "" && next.KeepassToken == "" {
			return fmt.Errorf("the KeePassXC database needs an entry: for the keys, the token, or both")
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
			Fields: func(uiState) []uiField {
				return []uiField{
					{Label: "Repository", Hint: "owner/name on the Forgejo server"},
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
			Confirm: "Withdraw this archive? Sites will no longer be offered it.",
			Args:    func(_ []uiField, picked string) []string { return []string{"withdraw", picked} },
		},
		{
			Key: "renew", Label: "Renew snapshot and timestamp",
			Hint: "sign both again, for example before the snapshot expires",
			Args: func([]uiField, string) []string { return []string{"renew"} },
		},
		{
			Key: "list", Label: "Published files",
			Hint: "every path in the signed targets metadata",
			Pick: func(s uiState) []string { return s.paths }, Show: true,
		},
	}
}

const (
	uiMenu = iota
	uiForm
	uiPick
	uiConfirm
)

type uiModel struct {
	repo       tuf.Repo
	set        uiSettings // the repository and where its keys come from
	known      []uiSettings
	token      string // Forgejo API token typed in the dialog: for this session, never stored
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
	line       int
	flash      string
	flashOK    bool
	width      int
	height     int
}

type uiDoneMsg struct {
	label string
	err   error
}

func (m uiModel) Init() tea.Cmd { return nil }

// uiCommand runs one tufpub command with the terminal handed over, then waits
// for Enter: the output would be gone as soon as the menu draws again.
type uiCommand struct {
	args []string
	env  []string // added to the environment, never shown
	in   io.Reader
	out  io.Writer
	errw io.Writer
}

func (c *uiCommand) SetStdin(r io.Reader)  { c.in = r }
func (c *uiCommand) SetStdout(w io.Writer) { c.out = w }
func (c *uiCommand) SetStderr(w io.Writer) { c.errw = w }

func (c *uiCommand) Run() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	shown := make([]string, len(c.args))
	for i, a := range c.args {
		if shown[i] = a; a == "" || strings.ContainsAny(a, " \t'\"") {
			shown[i] = fmt.Sprintf("%q", a)
		}
	}
	fmt.Fprintf(c.out, "\n$ tufpub %s\n\n", strings.Join(shown, " "))
	cmd := exec.Command(self, c.args...)
	cmd.Env = append(os.Environ(), c.env...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.in, c.out, c.errw
	err = cmd.Run()
	if err != nil {
		fmt.Fprintf(c.out, "\nThe command failed (%v). Nothing else was done.\n", err)
	}
	fmt.Fprint(c.out, "\nPress Enter to go back to the menu ")
	_, _ = bufio.NewReader(c.in).ReadString('\n')
	return err
}

func (m uiModel) start(args []string) (uiModel, tea.Cmd) {
	label := m.action.Label
	full := append([]string{args[0]}, m.set.options()...)
	full = append(full, args[1:]...)
	m.screen, m.flash = uiMenu, ""
	var env []string
	if m.token != "" {
		// through the environment, so that it shows up in no command line or process list
		env = []string{"FORGEJO_TOKEN=" + m.token}
	}
	return m, tea.Exec(&uiCommand{args: full, env: env}, func(err error) tea.Msg { return uiDoneMsg{label: label, err: err} })
}

func (m uiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case uiDoneMsg:
		m.state = loadState(m.repo)
		m.cursor = min(m.cursor, len(uiActions(m.state))-1)
		if msg.err != nil {
			m.flash, m.flashOK = msg.label+": failed ("+msg.err.Error()+")", false
		} else {
			m.flash, m.flashOK = msg.label+": done", true
		}
	case tea.PasteMsg:
		if m.screen == uiForm && !m.fields[m.focus].Toggle {
			m.fields[m.focus].Value += strings.TrimSpace(strings.ReplaceAll(msg.Content, "\n", " "))
		}
	case tea.KeyPressMsg:
		key := msg.String()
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
	case "s":
		m.cursor = len(actions) - 1
		return m.menuKey("enter")
	case "T":
		next := "classic"
		if m.styles.name == "classic" {
			next = "purple"
		}
		m.styles = newStyles(next)
	case "enter":
		m.action = actions[m.cursor]
		m.flash = ""
		switch {
		case m.action.Key == "switch":
			var dirs []string
			for _, k := range m.known {
				dirs = append(dirs, k.Dir)
			}
			// filled with the current settings, so that the dialog also serves to change them
			m.fields = []uiField{
				{Section: "Repository", Label: "Directory", Value: m.set.Dir,
					Hint: "Tab: repositories opened before, or completes a typed path", Suggest: dirs, Path: pathDir},
				{Section: "Keys and token in KeePassXC (recommended)", Label: "Database", Value: m.set.KeepassDB,
					Hint: "the .kdbx file; setup offers to create a missing one; empty: no KeePassXC", Optional: true, Path: pathAny},
				{Label: "Entry for the keys", Value: m.set.KeepassEntry,
					Hint: "its password is the passphrase of the keys, e.g. tufpub/updates", Optional: true},
				{Label: "Entry for the API token", Value: m.set.KeepassToken,
					Hint: "its password is the Forgejo API token, e.g. forgejo/read-token", Optional: true},
				{Section: "Keys in a directory, if not in KeePassXC", Label: "Keys directory", Value: m.set.Keys,
					Hint: "directory with the key files; empty if they are in KeePassXC only", Optional: true, Path: pathDir},
				{Section: "Forgejo API token, if not from KeePassXC", Label: "API token", Value: m.token, Secret: true,
					Hint: "kept for this session only, never written; empty: $FORGEJO_TOKEN", Optional: true},
			}
			m.suggest = -1
			for i, d := range dirs {
				if d == m.set.Dir {
					m.suggest = i
				}
			}
			m.focus, m.screen = 0, uiForm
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
			return m, nil
		}
		if cycling {
			m.suggest = (m.suggest + 1) % len(f.Suggest)
			f.Value = f.Suggest[m.suggest]
			if m.action.Key == "switch" {
				// a repository opened before brings its key settings along
				known := m.known[m.suggest]
				m.fields[1].Value, m.fields[2].Value, m.fields[3].Value, m.fields[4].Value = known.KeepassDB, known.KeepassEntry, known.KeepassToken, known.Keys
				m.fields[5].Value = "" // a token belongs to one server: not carried over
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
	case "left", "right":
		if f.Toggle {
			f.On = !f.On
		}
	case "space":
		if f.Toggle {
			f.On = !f.On
		} else {
			f.Value += " "
		}
	case "backspace":
		if r := []rune(f.Value); len(r) > 0 && !f.Toggle {
			f.Value = string(r[:len(r)-1])
		}
	case "ctrl+u":
		if !f.Toggle {
			f.Value = ""
		}
	default:
		if !f.Toggle && text != "" {
			f.Value += text
		}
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
	case "enter":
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
	b.WriteString(st.title.Render("tufpub") + st.dim.Render("  "+Version+"  ·  signed updates for Joomla extensions") + "\n\n")

	switch m.screen {
	case uiMenu:
		b.WriteString(m.viewState())
		b.WriteString("\n")
		for i, a := range uiActions(m.state) {
			if i == m.cursor {
				b.WriteString(st.selected.Render("› "+a.Label) + st.dim.Render("  "+a.Hint) + "\n")
			} else {
				b.WriteString("  " + a.Label + "\n")
			}
		}
		b.WriteString("\n" + m.viewFlash())
		b.WriteString(st.dim.Render("↑/↓ choose · Enter run · s repository and keys · r reload · T theme · q quit"))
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

// viewDialog is the content of the open dialog: a form, a list or a question.
// Each field takes a line for its label and one for its value; the focused
// one shows its hint below.
func (m uiModel) viewDialog() string {
	st := m.styles
	var b strings.Builder
	b.WriteString(st.title.Render(m.action.Label) + "\n")

	switch m.screen {
	case uiForm:
		labelWidth := 0
		for _, f := range m.fields {
			labelWidth = max(labelWidth, len([]rune(f.Label)))
		}
		if m.fields[0].Section == "" {
			b.WriteString("\n")
		}
		for i, f := range m.fields {
			if f.Section != "" {
				b.WriteString("\n" + st.title.Render(f.Section) + "\n")
			}
			value := f.Value
			if f.Secret {
				value = strings.Repeat("•", len([]rune(f.Value)))
			}
			if f.Toggle {
				value = "‹ no ›"
				if f.On {
					value = "‹ yes ›"
				}
			}
			if i != m.focus {
				b.WriteString("  " + st.dim.Render(fmt.Sprintf("%-*s", labelWidth, f.Label)) + "  " + value + "\n")
				continue
			}
			if !f.Toggle {
				value += "▏"
			}
			b.WriteString(st.selected.Render("❯ "+fmt.Sprintf("%-*s", labelWidth, f.Label)) + "  " + st.selected.Render(value) + "\n")
			b.WriteString("    " + st.dim.Render(f.Hint) + "\n")
			if len(m.candidates) > 0 {
				shown, more := m.candidates, ""
				if len(shown) > 8 {
					shown, more = shown[:8], fmt.Sprintf("  … %d more", len(m.candidates)-8)
				}
				b.WriteString("    " + strings.Join(shown, "  ") + st.dim.Render(more) + "\n")
			}
		}
		b.WriteString("\n" + m.viewFlash())
		b.WriteString(st.dim.Render("↑/↓ field · Space switch · Tab complete · Enter confirm · Esc cancel"))
	case uiPick:
		b.WriteString(st.dim.Render(fmt.Sprintf("%d entries", len(m.list))) + "\n\n")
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
func (m uiModel) viewState() string {
	st, s := m.styles, m.state
	var b strings.Builder
	line := func(label, value string) {
		b.WriteString(st.dim.Render(fmt.Sprintf("%-11s", label)) + value + "\n")
	}
	line("Repository", m.repo.Dir)
	if s.config.BaseURL != "" {
		line("Published", s.config.BaseURL)
	}
	line("Keys", m.set.keysLabel())
	server := s.config.Server
	if server == "" {
		server = m.styles.warn.Render(`not set ("server" in tufpub.json)`)
	}
	line("Forgejo", server)
	switch {
	case m.token != "":
		line("API token", "typed in for this session")
	case os.Getenv("FORGEJO_TOKEN") != "":
		line("API token", "$FORGEJO_TOKEN")
	case m.set.KeepassToken != "" && m.set.KeepassDB != "":
		line("API token", "KeePassXC entry "+m.set.KeepassToken)
	default:
		line("API token", m.styles.warn.Render("not set (s sets it; publishing a release needs it)"))
	}
	b.WriteString("\n")

	switch {
	case s.err != nil:
		b.WriteString(st.bad.Render("Cannot read the metadata: "+s.err.Error()) + "\n")
		return b.String()
	case !s.initialised:
		b.WriteString(st.warn.Render("No metadata here yet.") + "\n")
		return b.String()
	}
	if !s.rootOK {
		b.WriteString(st.bad.Render("The newest root version lacks signatures (tufpub status shows which).") + "\n")
	}
	now := time.Now()
	for _, r := range s.roles {
		note, level := expiryNote(r, s.config.ExpiryDays[r.Role], now)
		style := []lipgloss.Style{st.ok, st.warn, st.bad}[level]
		extra := ""
		if r.Role == tuf.Targets {
			extra = st.dim.Render(fmt.Sprintf("  %d files in %d extension directories", r.Targets, len(s.extensions())))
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
	Dir          string `json:"dir"`
	Keys         string `json:"keys,omitempty"`
	KeepassDB    string `json:"keepass_db,omitempty"`
	KeepassEntry string `json:"keepass_entry,omitempty"`
	KeepassToken string `json:"keepass_token,omitempty"` // entry with the Forgejo API token
}

// options are handed to every command. All of them are always given, empty
// ones too, so that a command started for another repository does not fall
// back to the environment variables of the one the menu was started in.
func (u uiSettings) options() []string {
	return []string{"-repo", u.Dir, "-keys", u.Keys, "-keepass-db", u.KeepassDB, "-keepass-entry", u.KeepassEntry,
		"-keepass-token", u.KeepassToken}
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

func expandHome(p string) string {
	if home, err := os.UserHomeDir(); err == nil && (p == "~" || strings.HasPrefix(p, "~/")) {
		return filepath.Join(home, p[1:])
	}
	return p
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
	u := uiSettings{Dir: dir, Keys: keysDir, KeepassDB: kpDB, KeepassEntry: kpEntry, KeepassToken: kpToken}
	if abs, err := filepath.Abs(dir); err == nil {
		u.Dir = abs
	}
	m := uiModel{known: loadSettings(settingsFile()), styles: newStyles(os.Getenv("TUFPUB_THEME"))}
	if u.Keys == "" && u.KeepassDB == "" && u.KeepassEntry == "" && u.KeepassToken == "" {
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
