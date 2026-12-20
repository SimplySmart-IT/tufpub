package main

// Commands of the menu run inside it: each one gets a pseudo-terminal of its
// own, its output is shown in a pane, and what is typed goes to it. The
// command still asks its questions itself (passphrase, master password, the
// confirmation of a release), so they are the ones of the command line; only
// the screen is no longer handed over and taken back.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/creack/pty"
)

// maxRunLines is how many lines of output are kept.
const maxRunLines = 2000

// termText is the little a terminal has to do to show the output of these
// commands: lines, carriage return, backspace. Colors and cursor movements
// are dropped.
type termText struct {
	lines   [][]rune
	col     int
	pending []byte // an incomplete character or escape sequence at the end of a chunk
}

func newTermText() *termText { return &termText{lines: [][]rune{nil}} }

// escapeEnd returns the length of the escape sequence at the start of b, or 0
// if it is not complete yet.
func escapeEnd(b []byte) int {
	if len(b) < 2 {
		return 0
	}
	switch b[1] {
	case '[': // CSI: parameters, then a final byte
		for i := 2; i < len(b); i++ {
			if b[i] >= 0x40 && b[i] <= 0x7e {
				return i + 1
			}
		}
		return 0
	case ']', 'P', '_', '^': // strings, ended by BEL or ESC \
		for i := 2; i < len(b); i++ {
			if b[i] == 0x07 {
				return i + 1
			}
			if b[i] == 0x1b && i+1 < len(b) && b[i+1] == '\\' {
				return i + 2
			}
		}
		return 0
	}
	return 2
}

// Write takes output of the command.
func (t *termText) Write(data []byte) {
	b := append(t.pending, data...)
	t.pending = nil
	for len(b) > 0 {
		if b[0] == 0x1b {
			n := escapeEnd(b)
			if n == 0 {
				if len(b) < 256 { // wait for the rest
					t.pending = append([]byte{}, b...)
				}
				return
			}
			b = b[n:]
			continue
		}
		if !utf8.FullRune(b) {
			t.pending = append([]byte{}, b...)
			return
		}
		r, n := utf8.DecodeRune(b)
		b = b[n:]
		line := &t.lines[len(t.lines)-1]
		switch {
		case r == '\n':
			t.lines = append(t.lines, nil)
			t.col = 0
			if len(t.lines) > maxRunLines {
				t.lines = t.lines[len(t.lines)-maxRunLines:]
			}
		case r == '\r':
			t.col = 0
		case r == '\b':
			t.col = max(t.col-1, 0)
		case r == '\t':
			for ok := true; ok; ok = t.col%8 != 0 {
				t.put(line, ' ')
			}
		case r < 0x20 || r == 0x7f || r == utf8.RuneError:
			// other control characters are not shown
		default:
			t.put(line, r)
		}
	}
}

func (t *termText) put(line *[]rune, r rune) {
	for len(*line) < t.col {
		*line = append(*line, ' ')
	}
	if t.col < len(*line) {
		(*line)[t.col] = r
	} else {
		*line = append(*line, r)
	}
	t.col++
}

// Tail gives the last rows of the text for a pane of the given width; longer
// lines continue on the next row. up scrolls back by that many rows, and
// cursor marks the place where typing goes.
func (t *termText) Tail(rows, width int, cursor bool, up int) []string {
	var out []string
	for i, line := range t.lines {
		if cursor && i == len(t.lines)-1 {
			col := min(t.col, len(line))
			line = append(append(append([]rune{}, line[:col]...), '▏'), line[col:]...)
		}
		for width > 0 && len(line) > width {
			cut := width
			for j := width; j > width/2; j-- { // at a space, when there is one near the end
				if line[j] == ' ' {
					cut = j + 1
					break
				}
			}
			out = append(out, strings.TrimRight(string(line[:cut]), " "))
			line = line[cut:]
		}
		out = append(out, strings.TrimRight(string(line), " "))
	}
	last := len(out) - max(0, min(up, len(out)-rows))
	return out[max(0, last-rows):last]
}

// uiRun is the command that runs, or has just ended, in the pane.
type uiRun struct {
	label  string
	shown  string // the command line, for the heading
	cmd    *exec.Cmd
	tty    *os.File // our end of the pseudo-terminal
	text   *termText
	events chan tea.Msg
	done   bool
	key    string // the menu entry that started it
	dry    bool   // a dry run: nothing was signed
	scroll int    // rows scrolled back
	err    error
}

type uiOutMsg []byte

type uiExitMsg struct{ err error }

// next waits for the next output or the end of the command.
func (r *uiRun) next() tea.Cmd {
	return func() tea.Msg { return <-r.events }
}

// paneSize is the room for output inside the frame.
func (m uiModel) paneSize() (rows, cols int) {
	rows, cols = 16, 90
	if m.height > 10 {
		rows = m.height - 9
	}
	if m.width > 10 {
		cols = m.width - 6
	}
	return rows, cols
}

// start runs one tufpub command in the pane.
func (m uiModel) start(args []string) (uiModel, tea.Cmd) {
	full := append([]string{args[0]}, m.set.options()...)
	full = append(full, args[1:]...)
	shown := make([]string, len(full))
	for i, a := range full {
		if shown[i] = a; a == "" || strings.ContainsAny(a, " \t'\"") {
			shown[i] = fmt.Sprintf("%q", a)
		}
	}
	run := &uiRun{key: m.action.Key, dry: slices.Contains(args, "-dry-run"), label: m.action.Label, shown: "tufpub " + strings.Join(shown, " "), text: newTermText(), events: make(chan tea.Msg, 64)}
	m.run, m.screen, m.flash = run, uiOutput, ""

	self, err := os.Executable()
	if err == nil {
		run.cmd = exec.Command(self, full...)
		run.cmd.Env = append(os.Environ(), "TERM=dumb")
		if m.token != "" {
			// through the environment, so that it shows up in no command line or process list
			run.cmd.Env = append(run.cmd.Env, "FORGEJO_TOKEN="+m.token)
		}
		rows, cols := m.paneSize()
		// a terminal of its own: /dev/tty of the command is this one, so its
		// questions arrive here and its answers come from here
		run.tty, err = pty.StartWithSize(run.cmd, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)})
	}
	if err != nil {
		run.done, run.err = true, err
		return m, nil
	}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := run.tty.Read(buf)
			if n > 0 {
				run.events <- uiOutMsg(append([]byte{}, buf[:n]...))
			}
			if err != nil { // the command closed its side
				break
			}
		}
		err := run.cmd.Wait()
		run.tty.Close()
		run.events <- uiExitMsg{err: err}
	}()
	return m, run.next()
}

// outputKey handles a key while the pane is open: the command gets it as long
// as it runs; afterwards Enter or Esc closes the pane.
func (m uiModel) outputKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	run, key := m.run, msg.String()
	rows, _ := m.paneSize()
	switch {
	case key == "pgup", run.done && key == "up":
		run.scroll += map[bool]int{true: 1, false: rows - 1}[key == "up"]
		return m, nil
	case key == "pgdown", run.done && key == "down":
		run.scroll = max(0, run.scroll-map[bool]int{true: 1, false: rows - 1}[key == "down"])
		return m, nil
	}
	if run.done {
		switch key {
		case "enter", "esc", "q":
			m.screen, m.run = uiMenu, nil
			m.state = loadState(m.repo)
			m.cursor = min(m.cursor, len(uiActions(m.state))-1)
			var exit *exec.ExitError
			if errors.As(run.err, &exit) && exit.ExitCode() == -1 {
				m.flash, m.flashOK = run.label+": stopped", false
			} else if run.err != nil {
				m.flash, m.flashOK = run.label+": failed ("+run.err.Error()+")", false
			} else {
				m.flash, m.flashOK = run.label+": done", true
				if next := nextStep(m.state, run.key); next >= 0 && !run.dry {
					m.cursor = next
					m.flash += ". Next: commit and push, or transfer to the update host."
				}
			}
		}
		return m, nil
	}
	send := msg.Text
	switch key {
	case "enter":
		send = "\r"
	case "backspace":
		send = "\x7f"
	case "tab":
		send = "\t"
	case "space":
		send = " "
	case "ctrl+c":
		send = "\x03" // interrupts the command, not the menu
	case "ctrl+d":
		send = "\x04"
	case "ctrl+u":
		send = "\x15"
	case "ctrl+w":
		send = "\x17"
	}
	if send != "" {
		_, _ = io.WriteString(run.tty, send)
	}
	return m, nil
}

// viewOutput is the pane: the command line, its output, and what the keys do.
func (m uiModel) viewOutput() string {
	st, run := m.styles, m.run
	rows, cols := m.paneSize()
	var b strings.Builder
	b.WriteString(st.title.Render(run.label) + "\n")
	shown := []rune("$ " + run.shown)
	if len(shown) > cols {
		shown = append(shown[:cols-1], '…')
	}
	b.WriteString(st.dim.Render(string(shown)) + "\n\n")
	total := len(run.text.Tail(1<<30, cols, !run.done, 0))
	run.scroll = max(0, min(run.scroll, total-rows))
	lines := run.text.Tail(rows, cols, !run.done, run.scroll)
	b.WriteString(strings.Join(lines, "\n") + "\n")
	b.WriteString(strings.Repeat("\n", max(rows-len(lines), 0)))
	more := ""
	if total > rows {
		more = " · PgUp/PgDn scroll"
	}
	stopped := false
	var exit *exec.ExitError
	if errors.As(run.err, &exit) {
		stopped = exit.ExitCode() == -1 // ended by a signal, usually Ctrl+C
	}
	switch {
	case !run.done:
		b.WriteString(st.dim.Render("running · typing goes to the command, passwords stay hidden · Ctrl+C stops it" + more))
	case stopped:
		b.WriteString(st.warn.Render("stopped") + st.dim.Render(" · Enter back to the menu"+more))
	case run.err != nil:
		b.WriteString(st.bad.Render("failed ("+run.err.Error()+")") + st.dim.Render(" · Enter back to the menu"+more))
	default:
		b.WriteString(st.ok.Render("done") + st.dim.Render(" · Enter back to the menu"+more))
	}
	return b.String()
}

// editText applies a key to a text with a cursor; back is the number of
// characters right of the cursor. It returns the new text and cursor, and
// whether the key was one it knows.
func editText(value string, back int, key, text string) (string, int, bool) {
	r := []rune(value)
	back = max(0, min(back, len(r)))
	left, right := r[:len(r)-back], r[len(r)-back:]
	join := func(l, rt []rune) (string, int, bool) { return string(l) + string(rt), len(rt), true }
	switch key {
	case "left":
		return value, min(back+1, len(r)), true
	case "right":
		return value, max(back-1, 0), true
	case "home", "ctrl+a":
		return value, len(r), true
	case "end", "ctrl+e":
		return value, 0, true
	case "backspace":
		if len(left) > 0 {
			return join(left[:len(left)-1], right)
		}
		return value, back, true
	case "delete", "ctrl+d":
		if len(right) > 0 {
			return join(left, right[1:])
		}
		return value, back, true
	case "ctrl+u":
		return join(nil, right)
	case "ctrl+k":
		return join(left, nil)
	case "ctrl+w", "alt+backspace":
		// the word before the cursor; space / . _ - end a word (paths, addresses, names)
		sep := func(c rune) bool { return strings.ContainsRune(" /._-", c) }
		i := len(left)
		for i > 0 && sep(left[i-1]) {
			i--
		}
		for i > 0 && !sep(left[i-1]) {
			i--
		}
		return join(left[:i], right)
	case "space":
		text = " "
	}
	if text == "" {
		return value, back, false
	}
	return join(append(append([]rune{}, left...), []rune(text)...), right)
}
