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
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const statusSGR = `\x1b\[[0-9;]*m`

var (
	shortStatusPrefix = regexp.MustCompile(`^(?:(?:` + statusSGR + `)*[ A-Za-z?!]){2}(?:` + statusSGR + `)* `)
	shortStatusColor  = regexp.MustCompile(`(` + statusSGR + `)[A-Za-z?!]{1,2}` + statusSGR + `$`)
	aheadPattern      = regexp.MustCompile(`ahead (\d+)`)
	behindPattern     = regexp.MustCompile(`behind (\d+)`)
	spinnerFrames     = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
)

const (
	statusInterval  = 300 * time.Millisecond
	spinnerInterval = 80 * time.Millisecond
	buttonRow       = 2
	buttonGap       = "  "
	minPanelWidth   = 30
	minPanelHeight  = 14
)

// Adaptive color palette for both light and dark terminals.
var (
	colorAccent      = lipgloss.AdaptiveColor{Light: "#2563EB", Dark: "#3B82F6"}
	colorSuccess     = lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"}
	colorError       = lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#F87171"}
	colorWarning     = lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"}
	colorText        = lipgloss.AdaptiveColor{Light: "#0F172A", Dark: "#F1F5F9"}
	colorMuted       = lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#94A3B8"}
	colorBorder      = lipgloss.AdaptiveColor{Light: "#CBD5E1", Dark: "#334155"}
	colorBtnDisabled = lipgloss.AdaptiveColor{Light: "#E2E8F0", Dark: "#1E293B"}
	colorBtnDisText  = lipgloss.AdaptiveColor{Light: "#94A3B8", Dark: "#64748B"}
	colorPillBG      = lipgloss.AdaptiveColor{Light: "#F1F5F9", Dark: "#1E293B"}
	colorModelBG     = lipgloss.AdaptiveColor{Light: "#DBEAFE", Dark: "#1E3A5F"}
	colorModelFG     = lipgloss.AdaptiveColor{Light: "#1D4ED8", Dark: "#93C5FD"}

	styleBrand = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(colorAccent).
			Padding(0, 1)

	styleRepo = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorText)

	styleBranch = lipgloss.NewStyle().
			Foreground(colorText).
			Background(colorPillBG).
			Padding(0, 1)

	styleAhead = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent)

	styleBehind = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorWarning)

	styleNoUpstream = lipgloss.NewStyle().
			Foreground(colorWarning)

	styleDivider = lipgloss.NewStyle().
			Foreground(colorBorder)

	styleSectionTitle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorText)

	styleMuted = lipgloss.NewStyle().
			Foreground(colorMuted)

	styleSuccess = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorSuccess)

	styleError = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorError)

	styleWarning = lipgloss.NewStyle().
			Foreground(colorWarning)

	styleRunning = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent)

	styleModelBadge = lipgloss.NewStyle().
			Foreground(colorModelFG).
			Background(colorModelBG).
			Padding(0, 1)

	styleBtnActive = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(colorAccent).
			Padding(0, 2)

	styleBtnDisabled = lipgloss.NewStyle().
				Foreground(colorBtnDisText).
				Background(colorBtnDisabled).
				Padding(0, 2)

	styleKey = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorText)

	styleKeyDisabled = lipgloss.NewStyle().
				Foreground(colorBtnDisText)
)

type statusSnapshot struct {
	seq          int
	branch       string
	upstream     string
	upstreamGone bool
	ahead        int
	behind       int
	files        []string
	err          string
}

type refreshStatus struct {
	seq int
}

type spinnerTickMsg struct{}

type actionPhaseMsg struct {
	seq   int
	phase string
}

type actionResult struct {
	actionOutcome
	seq    int
	action string
	output string
	failed bool
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type gitPanel struct {
	ctx           context.Context
	dir           string
	width, height int
	status        *statusSnapshot
	statusSeq     int
	minStatusSeq  int
	offset        int
	busy          string
	phase         string
	spinnerIdx    int
	actionSeq     int
	actionCh      <-chan tea.Msg
	result        *actionResult
}

func runPanel(ctx context.Context, dir string, stdout io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	program := tea.NewProgram(&gitPanel{ctx: ctx, dir: dir}, tea.WithContext(ctx),
		tea.WithOutput(stdout), tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err := program.Run()
	if err != nil && (errors.Is(err, tea.ErrProgramKilled) || errors.Is(err, context.Canceled)) && ctx.Err() != nil {
		return nil
	}
	return err
}

func (m *gitPanel) Init() tea.Cmd {
	m.statusSeq = 1
	return m.readStatusCmd(m.statusSeq)
}

func (m *gitPanel) readStatus() tea.Msg {
	return m.readStatusWithSeq(0)
}

func (m *gitPanel) readStatusCmd(seq int) tea.Cmd {
	return func() tea.Msg {
		return m.readStatusWithSeq(seq)
	}
}

func (m *gitPanel) readStatusWithSeq(seq int) statusSnapshot {
	ctx, cancel := context.WithTimeout(m.ctx, 5*time.Second)
	defer cancel()
	var out, diagnostics bytes.Buffer
	err := git(ctx, m.dir, nil, &out, &diagnostics,
		"--no-optional-locks", "-c", "color.status=always",
		"status", "--short", "--branch", "--no-show-stash", "--untracked-files=all")
	if err != nil {
		if diagnostics.Len() == 0 {
			fmt.Fprint(&diagnostics, err)
		}
		return statusSnapshot{seq: seq, err: strings.TrimSpace(diagnostics.String())}
	}
	status := statusSnapshot{seq: seq}
	raw := strings.TrimSuffix(out.String(), "\n")
	if raw == "" {
		return status
	}
	lines := strings.Split(raw, "\n")
	if len(lines) > 0 && strings.HasPrefix(ansi.Strip(lines[0]), "## ") {
		parseBranchHeader(ansi.Strip(lines[0]), &status)
		lines = lines[1:]
	}
	if len(lines) > 0 {
		status.files = make([]string, len(lines))
		for i, file := range lines {
			status.files[i] = colorStatusFilename(file)
		}
	}
	return status
}

func parseBranchHeader(header string, s *statusSnapshot) {
	body := strings.TrimSpace(strings.TrimPrefix(header, "## "))
	switch {
	case strings.HasPrefix(body, "No commits yet on "):
		s.branch = strings.TrimPrefix(body, "No commits yet on ")
		return
	case strings.HasPrefix(body, "Initial commit on "):
		s.branch = strings.TrimPrefix(body, "Initial commit on ")
		return
	case strings.HasPrefix(body, "HEAD (no branch)"):
		s.branch = "HEAD (detached)"
		return
	}
	branchPart, rest, hasUpstream := strings.Cut(body, "...")
	s.branch = strings.TrimSpace(branchPart)
	if !hasUpstream {
		return
	}
	upstreamPart, bracketPart, hasBrackets := strings.Cut(rest, " [")
	s.upstream = strings.TrimSpace(upstreamPart)
	if !hasBrackets {
		return
	}
	bracketPart = strings.TrimSuffix(bracketPart, "]")
	if strings.Contains(bracketPart, "gone") {
		s.upstreamGone = true
	}
	if m := aheadPattern.FindStringSubmatch(bracketPart); m != nil {
		s.ahead, _ = strconv.Atoi(m[1])
	}
	if m := behindPattern.FindStringSubmatch(bracketPart); m != nil {
		s.behind, _ = strconv.Atoi(m[1])
	}
}

func waitActionMsg(ch <-chan tea.Msg) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return nil
		}
		return msg
	}
}

func tickSpinner() tea.Cmd {
	return tea.Tick(spinnerInterval, func(time.Time) tea.Msg { return spinnerTickMsg{} })
}

func (m *gitPanel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.scroll(0)
	case statusSnapshot:
		if msg.seq < m.minStatusSeq {
			return m, nil
		}
		snap := msg
		m.status = &snap
		m.scroll(0)
		if msg.seq == m.statusSeq {
			seq := msg.seq
			return m, tea.Tick(statusInterval, func(time.Time) tea.Msg { return refreshStatus{seq: seq} })
		}
	case refreshStatus:
		if msg.seq == m.statusSeq {
			m.statusSeq++
			return m, m.readStatusCmd(m.statusSeq)
		}
	case spinnerTickMsg:
		if m.busy != "" {
			m.spinnerIdx = (m.spinnerIdx + 1) % len(spinnerFrames)
			return m, tickSpinner()
		}
	case actionPhaseMsg:
		if msg.seq == m.actionSeq && m.busy != "" {
			m.phase = msg.phase
			return m, waitActionMsg(m.actionCh)
		}
	case actionResult:
		if msg.seq == m.actionSeq {
			m.busy = ""
			m.phase = ""
			m.actionCh = nil
			res := msg
			m.result = &res
			m.statusSeq++
			m.minStatusSeq = m.statusSeq
			m.scroll(0)
			return m, m.readStatusCmd(m.statusSeq)
		}
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "c":
			return m, m.start("commit")
		case "p":
			return m, m.start("push")
		case "r":
			m.statusSeq++
			return m, m.readStatusCmd(m.statusSeq)
		case "up", "k":
			m.scroll(-1)
		case "down", "j":
			m.scroll(1)
		case "pgup", "ctrl+u":
			m.scroll(-m.fileRows())
		case "pgdown", "ctrl+d":
			m.scroll(m.fileRows())
		case "home", "g":
			m.offset = 0
		case "end", "G":
			if m.status != nil {
				m.scroll(len(m.status.files))
			}
		}
	case tea.MouseMsg:
		switch {
		case msg.Button == tea.MouseButtonWheelUp:
			m.scroll(-3)
		case msg.Button == tea.MouseButtonWheelDown:
			m.scroll(3)
		case msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress &&
			msg.Y == buttonRow && m.width >= minPanelWidth && m.height >= minPanelHeight:
			cStart, cEnd, pStart, pEnd := m.buttonBounds()
			switch {
			case msg.X >= cStart && msg.X < cEnd:
				return m, m.start("commit")
			case msg.X >= pStart && msg.X < pEnd:
				return m, m.start("push")
			}
		}
	}
	return m, nil
}

func (m *gitPanel) canCommit() bool {
	return m.busy == "" && m.status != nil && m.status.err == "" && len(m.status.files) > 0
}

func (m *gitPanel) canPush() bool {
	if m.busy != "" || m.status == nil || m.status.err != "" {
		return false
	}
	if len(m.status.files) > 0 {
		return true
	}
	return m.status.ahead > 0
}

func (m *gitPanel) start(action string) tea.Cmd {
	if m.busy != "" {
		return nil
	}
	if action == "commit" && !m.canCommit() {
		return nil
	}
	if action == "push" && !m.canPush() {
		return nil
	}
	m.actionSeq++
	seq := m.actionSeq
	m.busy = action
	m.spinnerIdx = 0
	if action == "push" && m.status != nil && len(m.status.files) == 0 {
		m.phase = "Pushing to remote…"
	} else {
		m.phase = "Staging changes…"
	}
	m.result = nil
	ch := make(chan tea.Msg, 16)
	m.actionCh = ch
	m.scroll(0)

	ctx := m.ctx
	dir := m.dir
	go func() {
		defer close(ch)
		var output syncBuffer
		onPhase := func(phase string) {
			select {
			case ch <- actionPhaseMsg{seq: seq, phase: phase}:
			default:
			}
		}
		outcome, err := runActionWithProgress(ctx, dir, action, nil, &output, &output, onPhase)
		var gitErr *exec.ExitError
		if err != nil && (output.Len() == 0 || !errors.As(err, &gitErr)) {
			fmt.Fprintln(&output, err)
		}
		ch <- actionResult{
			actionOutcome: outcome,
			seq:           seq,
			action:        action,
			output:        output.String(),
			failed:        err != nil,
		}
	}()

	return tea.Batch(waitActionMsg(ch), tickSpinner())
}

func (m *gitPanel) padX() int {
	if m.width < 34 {
		return 0
	}
	return 1
}

func (m *gitPanel) contentWidth() int {
	return max(10, m.width-2*m.padX())
}

func (m *gitPanel) fixedRows() int {
	// Header(1) + Divider(1) + Buttons(1) + Spacer(1) +
	// WT Header(1) + WT Borders(2) + [Mid Spacer(1)] +
	// Act Header(1) + Act Borders(2) + Footer(1)
	if m.height <= 15 {
		return 11
	}
	return 12
}

func (m *gitPanel) outputRows() int {
	avail := m.height - m.fixedRows()
	if avail <= 2 {
		return 1
	}
	return max(2, min(6, avail/3))
}

func (m *gitPanel) fileRows() int {
	return max(1, m.height-m.fixedRows()-m.outputRows())
}

func (m *gitPanel) scroll(step int) {
	if m.status != nil {
		m.offset = min(max(0, m.offset+step), max(0, len(m.status.files)-m.fileRows()))
	}
}

func (m *gitPanel) commitButtonText() string {
	if m.busy == "commit" {
		return spinnerFrames[m.spinnerIdx] + " Committing"
	}
	return "Commit"
}

func (m *gitPanel) pushButtonText() string {
	if m.busy == "push" {
		return spinnerFrames[m.spinnerIdx] + " Pushing"
	}
	return "Push"
}

func (m *gitPanel) renderButtons() string {
	commitBtn := renderButton(m.commitButtonText(), m.canCommit() || m.busy == "commit")
	pushBtn := renderButton(m.pushButtonText(), m.canPush() || m.busy == "push")
	return commitBtn + buttonGap + pushBtn
}

func (m *gitPanel) buttonBounds() (commitStart, commitEnd, pushStart, pushEnd int) {
	pad := m.padX()
	commitW := lipgloss.Width(renderButton(m.commitButtonText(), m.canCommit() || m.busy == "commit"))
	pushW := lipgloss.Width(renderButton(m.pushButtonText(), m.canPush() || m.busy == "push"))
	gapW := lipgloss.Width(buttonGap)
	commitStart = pad
	commitEnd = commitStart + commitW
	pushStart = commitEnd + gapW
	pushEnd = pushStart + pushW
	return
}

func (m *gitPanel) View() string {
	if m.width < minPanelWidth || m.height < minPanelHeight {
		msg := styleMuted.Render("Resize panel to view jg")
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, msg)
	}

	cw := m.contentWidth()
	innerW := max(4, cw-4) // 2 border chars + 2 inner horizontal padding chars
	pad := strings.Repeat(" ", m.padX())

	var rows []string

	// Row 0: Header
	rows = append(rows, pad+m.renderHeader(cw))

	// Row 1: Subtle divider
	rows = append(rows, pad+styleDivider.Render(strings.Repeat("─", cw)))

	// Row 2: Action buttons
	rows = append(rows, pad+m.renderButtons())

	// Row 3: Spacer
	rows = append(rows, "")

	// Row 4: Working Tree header
	wtTitle := styleSectionTitle.Render("Working Tree")
	wtMeta := styleMuted.Render(m.fileCount())
	rows = append(rows, pad+spreadLine(wtTitle, wtMeta, cw))

	// Working Tree card
	wtLines := m.statusLines(innerW)
	wtBox := renderCard(wtLines, cw, m.fileRows(), colorBorder)
	for _, line := range strings.Split(wtBox, "\n") {
		rows = append(rows, pad+line)
	}

	// Optional mid spacer
	if m.height > 15 {
		rows = append(rows, "")
	}

	// Activity header
	actTitle := styleSectionTitle.Render("Activity")
	actMeta := m.renderActivityBadge()
	rows = append(rows, pad+spreadLine(actTitle, actMeta, cw))

	// Activity card
	actLines := m.activityLines(innerW)
	actBorder := m.activityBorderColor()
	actBox := renderCard(actLines, cw, m.outputRows(), actBorder)
	for _, line := range strings.Split(actBox, "\n") {
		rows = append(rows, pad+line)
	}

	// Footer
	rows = append(rows, pad+m.renderFooter(cw))

	for i, row := range rows {
		rows[i] = ansi.Truncate(row, m.width, "…")
	}
	return strings.Join(rows, "\n")
}

func (m *gitPanel) renderHeader(width int) string {
	left := styleBrand.Render("jg") + " " + styleRepo.Render(cleanPanelText(filepath.Base(m.dir)))
	var rightParts []string
	if m.status != nil && m.status.branch != "" {
		rightParts = append(rightParts, styleBranch.Render(cleanPanelText(m.status.branch)))
		if m.status.upstream == "" {
			rightParts = append(rightParts, styleNoUpstream.Render("no upstream"))
		} else if m.status.upstreamGone {
			rightParts = append(rightParts, styleNoUpstream.Render("gone"))
		} else {
			if m.status.ahead > 0 {
				rightParts = append(rightParts, styleAhead.Render(fmt.Sprintf("↑%d", m.status.ahead)))
			}
			if m.status.behind > 0 {
				rightParts = append(rightParts, styleBehind.Render(fmt.Sprintf("↓%d", m.status.behind)))
			}
		}
	}
	right := strings.Join(rightParts, " ")
	return spreadLine(left, right, width)
}

func (m *gitPanel) renderActivityBadge() string {
	var parts []string
	switch {
	case m.busy != "":
		parts = append(parts, styleRunning.Render(spinnerFrames[m.spinnerIdx]+" Running"))
	case m.result == nil:
		parts = append(parts, styleMuted.Render("Ready"))
	case m.result.failed && m.result.committed:
		parts = append(parts, styleSuccess.Render("✓ Committed"), styleError.Render("✗ Push failed"))
	case m.result.failed:
		parts = append(parts, styleError.Render("✗ Failed"))
	default:
		parts = append(parts, styleSuccess.Render("✓ Done"))
	}
	if m.result != nil && m.result.model != "" {
		model := strings.Join(strings.Fields(cleanPanelText(m.result.model)), " ")
		parts = append(parts, styleModelBadge.Render(model))
	}
	return strings.Join(parts, " ")
}

func (m *gitPanel) activityBorderColor() lipgloss.AdaptiveColor {
	switch {
	case m.busy != "":
		return colorAccent
	case m.result == nil:
		return colorBorder
	case m.result.failed:
		return colorError
	default:
		return colorSuccess
	}
}

func (m *gitPanel) renderFooter(width int) string {
	commitKey := styleKey.Render("c") + styleMuted.Render(" commit")
	if !m.canCommit() {
		commitKey = styleKeyDisabled.Render("c commit")
	}
	pushKey := styleKey.Render("p") + styleMuted.Render(" push")
	if !m.canPush() {
		pushKey = styleKeyDisabled.Render("p push")
	}
	sep := styleMuted.Render("  ·  ")
	scrollKey := styleKey.Render("↑/↓") + styleMuted.Render(" scroll")
	quitKey := styleKey.Render("q") + styleMuted.Render(" quit")

	full := commitKey + sep + pushKey + sep + scrollKey + sep + quitKey
	if lipgloss.Width(full) <= width {
		return full
	}
	return commitKey + sep + pushKey + sep + quitKey
}

func (m *gitPanel) statusLines(width int) []string {
	switch {
	case m.status == nil:
		return []string{styleMuted.Render("Checking working tree…")}
	case m.status.err != "":
		msg := strings.ReplaceAll(cleanPanelText(m.status.err), "\n", " ")
		return []string{styleError.Render("Status error: ") + ansi.Truncate(msg, max(1, width-14), "…")}
	case len(m.status.files) == 0:
		switch {
		case m.status.ahead > 0:
			noun := "commits"
			if m.status.ahead == 1 {
				noun = "commit"
			}
			return []string{styleSuccess.Render("✓ ") + styleMuted.Render(fmt.Sprintf("Working tree clean · %d %s ready to push", m.status.ahead, noun))}
		case m.status.upstream != "" && !m.status.upstreamGone:
			return []string{styleSuccess.Render("✓ ") + styleMuted.Render("Working tree clean · up to date")}
		default:
			return []string{styleSuccess.Render("✓ ") + styleMuted.Render("Working tree clean")}
		}
	default:
		end := min(m.offset+m.fileRows(), len(m.status.files))
		out := make([]string, 0, end-m.offset)
		for _, f := range m.status.files[m.offset:end] {
			out = append(out, ansi.Truncate(f, width, "…"))
		}
		return out
	}
}

func (m *gitPanel) fileCount() string {
	if m.status == nil || len(m.status.files) == 0 {
		return ""
	}
	total := len(m.status.files)
	if total <= m.fileRows() {
		if total == 1 {
			return "1 file"
		}
		return fmt.Sprintf("%d files", total)
	}
	return fmt.Sprintf("%d–%d of %d", m.offset+1, min(total, m.offset+m.fileRows()), total)
}

func (m *gitPanel) activityLines(width int) []string {
	if m.busy != "" {
		phase := m.phase
		if phase == "" {
			if m.busy == "push" {
				phase = "Pushing…"
			} else {
				phase = "Committing…"
			}
		}
		return []string{styleRunning.Render(spinnerFrames[m.spinnerIdx]) + " " + phase}
	}
	if m.result == nil {
		return []string{styleMuted.Render("Press c to commit or p to commit and push.")}
	}

	rawLines := cleanLines(m.result.output)
	var filtered []string
	for _, raw := range rawLines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || trimmed == generatingMessage || trimmed == tryingFallback {
			continue
		}
		filtered = append(filtered, raw)
	}

	limit := m.outputRows()
	var rows []string

	// If fallback was used, prepend a subtle past-tense note when there's room.
	if m.result.usedFallback && limit > 1 {
		rows = append(rows, styleWarning.Render("Fallback provider used"))
	}

	if len(filtered) == 0 {
		if m.result.failed {
			rows = append(rows, styleError.Render("Action failed"))
		} else {
			rows = append(rows, styleSuccess.Render("Completed successfully"))
		}
		return rows
	}

	// Build styled/wrapped display lines from filtered output.
	type styledLine struct {
		text  string
		isErr bool
	}
	var display []styledLine
	for idx, raw := range filtered {
		trimmed := strings.TrimSpace(raw)
		isLastFailed := m.result.failed && idx == len(filtered)-1
		isErr := isLastFailed || strings.HasPrefix(trimmed, "fatal:") || strings.HasPrefix(trimmed, "error:") || strings.HasPrefix(trimmed, "!")
		indent := ""
		if strings.HasPrefix(raw, " ") {
			indent = "  "
		}
		availW := max(4, width-len(indent))
		wrapped := strings.Split(ansi.Wrap(trimmed, availW, ""), "\n")
		for wi, part := range wrapped {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			prefix := indent
			if wi > 0 {
				prefix += "  "
			}
			lineText := prefix + styleOutputLine(part, isLastFailed, isErr)
			display = append(display, styledLine{text: ansi.Truncate(lineText, width, "…"), isErr: isErr})
		}
	}

	rem := limit - len(rows)
	if rem <= 0 {
		return rows[:limit]
	}

	if len(display) <= rem {
		for _, d := range display {
			rows = append(rows, d.text)
		}
		return rows
	}

	// If failed and we have more lines than space, prioritize keeping the first diagnostic error line
	// plus the most recent lines (and commit summary if present).
	if m.result.failed {
		firstErr := -1
		for i, d := range display {
			if d.isErr {
				firstErr = i
				break
			}
		}
		if firstErr >= 0 && firstErr < len(display)-rem {
			rows = append(rows, display[firstErr].text)
			rem--
		}
	}

	start := max(0, len(display)-rem)
	for _, d := range display[start:] {
		rows = append(rows, d.text)
	}
	return rows
}

func styleOutputLine(line string, lastFailed, isErr bool) string {
	switch {
	case isErr || lastFailed:
		return styleError.Render(line)
	case strings.HasPrefix(line, "warning:"), strings.HasPrefix(line, "hint:"), line == noUpstream:
		return styleWarning.Render(line)
	case strings.HasPrefix(line, "["), strings.Contains(line, " -> "):
		return styleSuccess.Render(line)
	default:
		return lipgloss.NewStyle().Foreground(colorText).Render(line)
	}
}

func renderCard(lines []string, totalWidth, innerHeight int, borderColor lipgloss.AdaptiveColor) string {
	innerWidth := max(2, totalWidth-2) // border takes 2 columns
	textWidth := max(1, innerWidth-2)  // Padding(0, 1) takes 2 columns
	padded := make([]string, innerHeight)
	for i := 0; i < innerHeight; i++ {
		if i < len(lines) {
			padded[i] = ansi.Truncate(lines[i], textWidth, "…")
		} else {
			padded[i] = ""
		}
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Padding(0, 1).
		Width(innerWidth).
		Height(innerHeight).
		Render(strings.Join(padded, "\n"))
}

func spreadLine(left, right string, width int) string {
	if right == "" {
		return ansi.Truncate(left, width, "…")
	}
	leftW := lipgloss.Width(left)
	rightW := lipgloss.Width(right)
	if leftW+1+rightW <= width {
		return left + strings.Repeat(" ", width-leftW-rightW) + right
	}
	// If tight, truncate left to preserve the right-side status badge when possible.
	maxLeft := width - rightW - 1
	if maxLeft < 4 {
		return ansi.Truncate(left+" "+right, width, "…")
	}
	return ansi.Truncate(left, maxLeft, "…") + " " + right
}

func renderButton(label string, enabled bool) string {
	if enabled {
		return styleBtnActive.Render(label)
	}
	return styleBtnDisabled.Render(label)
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

func cleanLines(s string) []string {
	stripped := ansi.Strip(s)
	rawLines := strings.Split(stripped, "\n")
	out := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		// Handle terminal carriage-return progress overwrites cleanly.
		if strings.ContainsRune(raw, '\r') {
			segments := strings.Split(raw, "\r")
			resolved := ""
			for i := len(segments) - 1; i >= 0; i-- {
				if strings.TrimSpace(segments[i]) != "" {
					resolved = segments[i]
					break
				}
			}
			raw = resolved
		}
		out = append(out, cleanPanelText(raw))
	}
	return out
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
