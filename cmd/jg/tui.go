package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const statusSGR = `\x1b\[[0-9;]*m`

var (
	shortStatusPrefix = regexp.MustCompile(`^(?:(?:` + statusSGR + `)*[ A-Za-z?!]){2}(?:` + statusSGR + `)* `)
	shortStatusColor  = regexp.MustCompile(`(` + statusSGR + `)[A-Za-z?!]{1,2}` + statusSGR + `$`)
)

const (
	statusInterval = 300 * time.Millisecond
	commitButton   = "  Commit  "
	pushButton     = "  Push  "
	buttonGap      = "  "
	buttonRow      = 2
	minPanelWidth  = 24
	minPanelHeight = 10
)

type statusSnapshot struct {
	files []string
	err   string
}

type refreshStatus struct{}
type actionResult struct {
	output string
	model  string
	failed bool
}

type gitPanel struct {
	ctx           context.Context
	dir           string
	width, height int
	status        *statusSnapshot
	offset        int
	busy          string
	result        actionResult
}

func runPanel(ctx context.Context, dir string, stdout io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	program := tea.NewProgram(&gitPanel{ctx: ctx, dir: dir}, tea.WithContext(ctx),
		tea.WithOutput(stdout), tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err := program.Run()
	return err
}

func (m *gitPanel) Init() tea.Cmd {
	return m.readStatus
}

func (m *gitPanel) readStatus() tea.Msg {
	ctx, cancel := context.WithTimeout(m.ctx, 5*time.Second)
	defer cancel()
	var out, diagnostics bytes.Buffer
	err := git(ctx, m.dir, nil, &out, &diagnostics,
		"--no-optional-locks", "-c", "color.status=always",
		"status", "--short", "--no-branch", "--no-show-stash", "--untracked-files=all")
	if err != nil {
		if diagnostics.Len() == 0 {
			fmt.Fprint(&diagnostics, err)
		}
		return statusSnapshot{err: strings.TrimSpace(diagnostics.String())}
	}
	var status statusSnapshot
	if out.Len() > 0 {
		status.files = strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		for i, file := range status.files {
			status.files[i] = colorStatusFilename(file)
		}
	}
	return status
}

func (m *gitPanel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.scroll(0)
	case statusSnapshot:
		m.status = &msg
		m.scroll(0)
		return m, tea.Tick(statusInterval, func(time.Time) tea.Msg { return refreshStatus{} })
	case refreshStatus:
		return m, m.readStatus
	case actionResult:
		m.busy = ""
		m.result = msg
		m.scroll(0)
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "c":
			return m, m.start("commit")
		case "p":
			return m, m.start("push")
		case "up", "k":
			m.scroll(-1)
		case "down", "j":
			m.scroll(1)
		case "pgup":
			m.scroll(-m.fileRows())
		case "pgdown":
			m.scroll(m.fileRows())
		}
	case tea.MouseMsg:
		switch {
		case msg.Button == tea.MouseButtonWheelUp:
			m.scroll(-3)
		case msg.Button == tea.MouseButtonWheelDown:
			m.scroll(3)
		case msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress &&
			msg.Y == buttonRow && m.width >= minPanelWidth && m.height >= minPanelHeight:
			pushStart := len(commitButton) + len(buttonGap)
			switch {
			case msg.X >= 0 && msg.X < len(commitButton):
				return m, m.start("commit")
			case msg.X >= pushStart && msg.X < pushStart+len(pushButton):
				return m, m.start("push")
			}
		}
	}
	return m, nil
}

func (m *gitPanel) canCommit() bool {
	return m.busy == "" && m.status != nil && len(m.status.files) > 0
}

func (m *gitPanel) start(action string) tea.Cmd {
	if m.busy != "" || (action == "commit" && !m.canCommit()) {
		return nil
	}
	m.busy = action
	m.result = actionResult{}
	m.scroll(0)
	return func() tea.Msg {
		var output bytes.Buffer
		model, err := runAction(m.ctx, m.dir, action, nil, &output, &output)
		var gitErr *exec.ExitError
		if err != nil && (output.Len() == 0 || !errors.As(err, &gitErr)) {
			fmt.Fprintln(&output, err)
		}
		return actionResult{output: output.String(), model: model, failed: err != nil}
	}
}

func (m *gitPanel) scroll(step int) {
	if m.status != nil {
		m.offset = min(max(0, m.offset+step), max(0, len(m.status.files)-m.fileRows()))
	}
}

func (m *gitPanel) outputRows() int {
	return max(1, min(7, m.height/4, m.height-9))
}

func (m *gitPanel) fileRows() int {
	// The remaining rows are for the header, buttons, section titles, and footer.
	rows := m.height - 8 - m.outputRows()
	if m.result.model != "" {
		rows--
	}
	return max(1, rows)
}

func (m *gitPanel) View() string {
	if m.width < minPanelWidth || m.height < minPanelHeight {
		return ansi.Truncate("Enlarge the Git panel", m.width, "…")
	}
	files := m.statusLines()
	rows := []string{
		bold("jg") + "  " + cleanPanelText(filepath.Base(m.dir)),
		"",
		renderButton(commitButton, m.canCommit()) + buttonGap + renderButton(pushButton, m.busy == ""),
		"",
		bold("Working tree") + m.fileCount(),
	}
	rows = append(rows, files...)
	for range m.fileRows() - len(files) {
		rows = append(rows, "")
	}
	activity := bold("Activity")
	if m.result.failed {
		activity += "  " + activityColor("31", "Failed")
	} else if m.result.output != "" {
		activity += "  " + activityColor("32", "Done")
	}
	// In a short pane, use the separator row for the model.
	if m.result.model == "" || m.height > 8+m.fileRows()+m.outputRows() {
		rows = append(rows, "")
	}
	rows = append(rows, activity)
	if m.result.model != "" {
		model := strings.Join(strings.Fields(cleanPanelText(m.result.model)), " ")
		rows = append(rows, "  "+bold("Model")+"  "+activityColor("34", model))
	}
	output := m.activityLines()
	rows = append(rows, output...)
	for range m.outputRows() - len(output) {
		rows = append(rows, "")
	}
	rows = append(rows, "c Commit   p Push   q Quit")
	for i, row := range rows {
		rows[i] = ansi.Truncate(row, m.width, "…")
	}
	return strings.Join(rows, "\n")
}

func (m *gitPanel) statusLines() []string {
	switch {
	case m.status == nil:
		return []string{"Checking working tree…"}
	case m.status.err != "":
		return []string{"Status failed: " + strings.ReplaceAll(cleanPanelText(m.status.err), "\n", " ")}
	case len(m.status.files) == 0:
		return []string{"Working tree clean"}
	default:
		end := min(m.offset+m.fileRows(), len(m.status.files))
		return m.status.files[m.offset:end]
	}
}

func (m *gitPanel) fileCount() string {
	if m.status == nil || len(m.status.files) == 0 {
		return ""
	}
	total := len(m.status.files)
	if total <= m.fileRows() {
		return fmt.Sprintf("  %d", total)
	}
	return fmt.Sprintf("  %d–%d of %d", m.offset+1, min(total, m.offset+m.fileRows()), total)
}

func (m *gitPanel) activityLines() []string {
	switch m.busy {
	case "commit":
		return []string{"  Committing…"}
	case "push":
		return []string{"  Pushing…"}
	}
	lines := strings.Split(strings.TrimSpace(cleanPanelText(m.result.output)), "\n")
	rows := make([]string, m.outputRows())
	next := len(rows)
	for i := len(lines) - 1; i >= 0 && next > 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		color := outputColor(line, m.result.failed && next == len(rows))
		indent := "  "
		if strings.HasPrefix(lines[i], " ") {
			indent += "  "
		}
		width := m.width - len(indent)
		if ansi.StringWidth(line) <= width || next == 1 {
			next--
			rows[next] = indent + activityColor(color, ansi.Truncate(line, width, "…"))
			continue
		}
		first, continuation, _ := strings.Cut(ansi.Wrap(line, width-2, ""), "\n")
		continuation = strings.Join(strings.Fields(continuation), " ")
		next -= 2
		rows[next] = indent + activityColor(color, first)
		rows[next+1] = indent + "  " + activityColor(color, ansi.Truncate(continuation, width-2, "…"))
	}
	return rows[next:]
}

func outputColor(line string, lastFailedLine bool) string {
	switch {
	case lastFailedLine, strings.HasPrefix(line, "fatal:"), strings.HasPrefix(line, "error:"), strings.HasPrefix(line, "!"):
		return "31"
	case strings.HasPrefix(line, "warning:"), strings.HasPrefix(line, "Primary provider unavailable"):
		return "33"
	case strings.HasPrefix(line, "["), strings.HasPrefix(line, "To "), strings.Contains(line, " -> "):
		return "32"
	default:
		return ""
	}
}

func activityColor(color, s string) string {
	if color == "" {
		return s
	}
	return "\x1b[" + color + "m" + s + "\x1b[0m"
}

func colorStatusFilename(line string) string {
	end := shortStatusPrefix.FindStringIndex(line)
	if end == nil {
		return cleanPanelText(line)
	}
	prefix, name := line[:end[1]], cleanPanelText(line[end[1]:])
	// Use the last status marker's color for the filename, as in long status.
	if color := shortStatusColor.FindStringSubmatch(strings.TrimRight(prefix, " ")); color != nil {
		name = color[1] + name + "\x1b[m"
	}
	return prefix + name
}

func cleanPanelText(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case r != '\n' && unicode.IsControl(r):
			return -1
		default:
			return r
		}
	}, ansi.Strip(s))
}

func bold(s string) string {
	return "\x1b[1m" + s + "\x1b[0m"
}

func renderButton(s string, enabled bool) string {
	if enabled {
		return "\x1b[1;38;2;255;255;255;48;2;40;89;168m" + s + "\x1b[0m"
	}
	return s
}
