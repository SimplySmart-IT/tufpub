package main

// Terminal menu, started by "tufpub" without a command (or "tufpub ui").
//
// The menu shows the state of the repository and collects the few values a
// command needs. It signs nothing itself: every action hands the terminal to
// the same command a script would call, so passphrases, summaries and
// confirmations are exactly those of the command line.

import (
	"bufio"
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
	name                                       string
	frame, title, selected, dim, ok, bad, warn lipgloss.Style
}

func newStyles(name string) uiStyles {
	t, known := uiThemes[name]
	if !known {
		name, t = "purple", uiThemes["purple"]
	}
	return uiStyles{
		name:     name,
		frame:    lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(t.Accent).Padding(0, 1),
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
}

// uiAction is one entry of the menu.
type uiAction struct {
	Key, Label, Hint string
	Fields           func(s uiState) []uiField                 // form to fill in first, if any
	Pick             func(s uiState) []string                  // or: a list to choose one line from
	Args             func(f []uiField, picked string) []string // arguments of the command to run
	Show             bool                                      // show Pick as a plain list, run nothing
	Confirm          string                                    // question asked before the command runs, about the picked line
}

func uiActions(s uiState) []uiAction {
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
					{Label: "Extension", Hint: "directory of the extension; Tab goes through the published ones", Suggest: s.extensions()},
					{Label: "File", Hint: "path of the edited changelog.xml"},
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
	repo    tuf.Repo
	global  []string // options handed on to every command: -repo, -keys, -keepass-*
	keys    string   // where the keys come from, for display
	styles  uiStyles
	state   uiState
	screen  int
	cursor  int // menu
	action  uiAction
	fields  []uiField
	focus   int
	suggest int
	list    []string
	line    int
	flash   string
	flashOK bool
	width   int
	height  int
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
	fmt.Fprintf(c.out, "\n$ tufpub %s\n\n", strings.Join(c.args, " "))
	cmd := exec.Command(self, c.args...)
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
	full := append([]string{args[0]}, m.global...)
	full = append(full, args[1:]...)
	m.screen, m.flash = uiMenu, ""
	return m, tea.Exec(&uiCommand{args: full}, func(err error) tea.Msg { return uiDoneMsg{label: label, err: err} })
}

func (m uiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case uiDoneMsg:
		m.state = loadState(m.repo)
		m.cursor = min(m.cursor, len(uiActions(m.state)))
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
	switch key {
	case "esc":
		m.screen = uiMenu
	case "up", "shift+tab":
		m.focus, m.suggest = (m.focus+len(m.fields)-1)%len(m.fields), -1
	case "down":
		m.focus, m.suggest = (m.focus+1)%len(m.fields), -1
	case "tab":
		if len(f.Suggest) > 0 {
			m.suggest = (m.suggest + 1) % len(f.Suggest)
			f.Value = f.Suggest[m.suggest]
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
		return m.start(m.action.Args(m.fields, ""))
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
	return max(m.height-8, 3)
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
		b.WriteString(st.dim.Render("↑/↓ choose · Enter run · r reload · T theme · q quit"))
	case uiForm:
		b.WriteString(st.title.Render(m.action.Label) + "\n\n")
		width := 0
		for _, f := range m.fields {
			width = max(width, len(f.Label))
		}
		for i, f := range m.fields {
			value := f.Value
			if f.Toggle {
				value = "[ ]"
				if f.On {
					value = "[x]"
				}
			}
			label := fmt.Sprintf("%-*s  ", width, f.Label)
			if i == m.focus {
				if !f.Toggle {
					value += "▏"
				}
				b.WriteString(st.selected.Render("› "+label) + value + "\n")
				b.WriteString(st.dim.Render(strings.Repeat(" ", width+4)+f.Hint) + "\n")
			} else {
				b.WriteString("  " + label + value + "\n")
			}
		}
		b.WriteString("\n" + m.viewFlash())
		b.WriteString(st.dim.Render("↑/↓ field · Space switch · Tab suggestion · Enter run · Esc back"))
	case uiPick:
		b.WriteString(st.title.Render(m.action.Label) + st.dim.Render(fmt.Sprintf("  %d", len(m.list))) + "\n\n")
		rows := m.rows()
		first := max(0, min(m.line-rows/2, len(m.list)-rows))
		for i := first; i < min(first+rows, len(m.list)); i++ {
			if i == m.line {
				b.WriteString(st.selected.Render("› "+m.list[i]) + "\n")
			} else {
				b.WriteString("  " + m.list[i] + "\n")
			}
		}
		help := "↑/↓ choose · Enter select · Esc back"
		if m.action.Show {
			help = "↑/↓ scroll · Esc back"
		}
		b.WriteString("\n" + st.dim.Render(help))
	case uiConfirm:
		b.WriteString(st.title.Render(m.action.Label) + "\n\n")
		b.WriteString(st.selected.Render(m.list[m.line]) + "\n\n")
		b.WriteString(st.warn.Render(m.action.Confirm) + "\n\n")
		b.WriteString(st.dim.Render("y yes · n no"))
	}

	frame := st.frame
	if m.width > 4 {
		frame = frame.Width(min(m.width, 100))
	}
	v := tea.NewView(frame.Render(b.String()))
	v.AltScreen = true
	v.WindowTitle = "tufpub"
	return v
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
	line("Keys", m.keys)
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

// runUI starts the menu for the repository in dir.
func runUI(dir string) error {
	global := []string{"-repo", dir}
	keys := "not set: every command asks for -key (set $TUFPUB_KEYS or the KeePassXC variables)"
	if keysDir != "" {
		global = append(global, "-keys", keysDir)
		keys = "directory " + keysDir
	}
	if kpDB != "" && kpEntry != "" {
		global = append(global, "-keepass-db", kpDB, "-keepass-entry", kpEntry)
		if keysDir == "" {
			keys = "KeePassXC entry " + kpEntry
		} else {
			keys += ", passphrase from KeePassXC entry " + kpEntry
		}
	}
	repo := tuf.Repo{Dir: dir}
	if abs, err := filepath.Abs(dir); err == nil {
		repo.Dir = abs
	}
	m := uiModel{repo: repo, global: global, keys: keys, styles: newStyles(os.Getenv("TUFPUB_THEME")), state: loadState(repo)}
	_, err := tea.NewProgram(m).Run()
	return err
}
