package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/fsnotify/fsnotify"

	"github.com/imeelinew/ship/internal/gitx"
	"github.com/imeelinew/ship/internal/llm"
	"github.com/imeelinew/ship/internal/ops"
	"github.com/imeelinew/ship/internal/state"
)

const (
	statusInterval   = 1500 * time.Millisecond
	fsDebounce       = 80 * time.Millisecond
	spinnerInterval  = 80 * time.Millisecond
	mouseScrollLines = 2
	toolbarRow       = 2
	buttonGap        = "  "
	minPanelWidth    = 32
	minPanelHeight   = 14
)

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Adaptive palette for both light and dark terminals.
var (
	colorAccent      = lipgloss.AdaptiveColor{Light: "#2563EB", Dark: "#3B82F6"}
	colorAgentBG     = lipgloss.AdaptiveColor{Light: "#EDE9FE", Dark: "#2E1065"}
	colorAgentFG     = lipgloss.AdaptiveColor{Light: "#6D28D9", Dark: "#C4B5FD"}
	colorSuccess     = lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"}
	colorError       = lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#F87171"}
	colorWarning     = lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"}
	colorText        = lipgloss.AdaptiveColor{Light: "#0F172A", Dark: "#F1F5F9"}
	colorMuted       = lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#94A3B8"}
	colorBorder      = lipgloss.AdaptiveColor{Light: "#CBD5E1", Dark: "#334155"}
	colorBtnDisabled = lipgloss.AdaptiveColor{Light: "#E2E8F0", Dark: "#1E293B"}
	colorBtnDisText  = lipgloss.AdaptiveColor{Light: "#94A3B8", Dark: "#64748B"}
	colorPillBG      = lipgloss.AdaptiveColor{Light: "#F1F5F9", Dark: "#1E293B"}
	colorLangBG      = lipgloss.AdaptiveColor{Light: "#E0F2FE", Dark: "#0C4A6E"}
	colorLangFG      = lipgloss.AdaptiveColor{Light: "#0369A1", Dark: "#7DD3FC"}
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

	styleText = lipgloss.NewStyle().
			Foreground(colorText)

	styleBoldText = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorText)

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

	styleAgentBadge = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAgentFG).
			Background(colorAgentBG).
			Padding(0, 1)

	styleModelBadge = lipgloss.NewStyle().
			Foreground(colorModelFG).
			Background(colorModelBG).
			Padding(0, 1)

	styleLangPill = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorLangFG).
			Background(colorLangBG).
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

	styleScrollThumb = lipgloss.NewStyle().
				Foreground(colorAccent)

	styleScrollTrack = lipgloss.NewStyle().
				Foreground(colorBorder)
)

type statusMsg struct {
	seq  int
	snap gitx.StatusSnapshot
	head gitx.CommitInfo
	err  string
}

type stateMsg struct {
	repo state.RepoState
}

type fsEventMsg struct{}

type refreshTickMsg struct {
	seq int
}

type spinnerTickMsg struct{}

type actionPhaseMsg struct {
	seq   int
	phase string
}

type actionDoneMsg struct {
	seq    int
	event  state.ActionEvent
	failed bool
}

type Model struct {
	ctx           context.Context
	store         *state.Store
	dir           string
	gitDir        string
	width, height int

	status         *gitx.StatusSnapshot
	statusErr      string
	head           gitx.CommitInfo
	statusSeq      int
	minStatusSeq   int
	statusInFlight bool
	statusPending  bool
	offset         int

	languages []string
	language  string

	repoState  state.RepoState
	localBusy  string
	localPhase string
	spinnerIdx int
	spinning   bool
	actionSeq  int
	actionCh   <-chan tea.Msg
	fsCh       <-chan struct{}
}

func NewModel(ctx context.Context, st *state.Store, dir string) *Model {
	if ctx == nil {
		ctx = context.Background()
	}
	root := gitx.CanonicalPath(dir)
	cfg, _ := llm.LoadConfig(false)
	langs := llm.AvailableLanguages(cfg)

	lang := cfg.CommitLanguage
	var repoSnap state.RepoState
	if st != nil {
		if snap, err := st.RepoSnapshot(root); err == nil {
			repoSnap = snap
			if strings.TrimSpace(snap.Language) != "" {
				lang = snap.Language
			}
		}
	}
	lang = llm.NormalizeLanguage(lang)
	gitDir, _ := gitx.GitDir(ctx, root)

	return &Model{
		ctx:       ctx,
		store:     st,
		dir:       root,
		gitDir:    gitDir,
		languages: langs,
		language:  lang,
		repoState: repoSnap,
	}
}

func Run(ctx context.Context, st *state.Store, dir string, stdout io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	m := NewModel(ctx, st, dir)
	fsCh, closeWatch := startWatcher(ctx, st, m.gitDir)
	defer closeWatch()
	m.fsCh = fsCh

	program := tea.NewProgram(
		m,
		tea.WithContext(ctx),
		tea.WithOutput(stdout),
		tea.WithAltScreen(),
		tea.WithMouseCellMotion(),
	)
	_, err := program.Run()
	if err != nil && (errors.Is(err, tea.ErrProgramKilled) || errors.Is(err, context.Canceled)) && ctx.Err() != nil {
		return nil
	}
	return err
}

func shouldNotifyFSEvent(ev fsnotify.Event, statePath, gitDir string) bool {
	const relevantOps = fsnotify.Write | fsnotify.Create | fsnotify.Rename
	if ev.Op&relevantOps == 0 {
		return false
	}
	cleaned := filepath.Clean(ev.Name)
	if statePath != "" && cleaned == filepath.Clean(statePath) {
		return true
	}
	if gitDir != "" && filepath.Clean(filepath.Dir(cleaned)) == filepath.Clean(gitDir) {
		switch filepath.Base(cleaned) {
		case "HEAD", "index", "MERGE_HEAD", "REBASE_HEAD", "CHERRY_PICK_HEAD", "packed-refs":
			return true
		}
	}
	return false
}

func startWatcher(ctx context.Context, st *state.Store, gitDir string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, func() {}
	}
	var statePath string
	if st != nil {
		statePath = st.Path()
		_ = watcher.Add(st.Dir())
	}
	if gitDir != "" {
		_ = watcher.Add(gitDir)
	}

	go func() {
		defer watcher.Close()
		var timer *time.Timer
		var timerC <-chan time.Time
		defer func() {
			if timer != nil {
				timer.Stop()
			}
		}()

		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-watcher.Events:
				if !ok {
					return
				}
				if !shouldNotifyFSEvent(ev, statePath, gitDir) {
					continue
				}
				if timer == nil {
					timer = time.NewTimer(fsDebounce)
					timerC = timer.C
				} else {
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(fsDebounce)
				}
			case <-timerC:
				timerC = nil
				timer = nil
				select {
				case ch <- struct{}{}:
				default:
				}
			case _, ok := <-watcher.Errors:
				if !ok {
					return
				}
			}
		}
	}()

	return ch, func() { _ = watcher.Close() }
}

func waitFS(ch <-chan struct{}) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		_, ok := <-ch
		if !ok {
			return nil
		}
		return fsEventMsg{}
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

func (m *Model) requestStatusRefresh() tea.Cmd {
	if m.statusInFlight {
		m.statusPending = true
		return nil
	}
	m.statusInFlight = true
	m.statusPending = false
	m.statusSeq++
	return m.readStatusCmd(m.statusSeq)
}

func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.requestStatusRefresh(),
		m.readStateCmd(),
		waitFS(m.fsCh),
	}
	if m.isBusy() {
		m.spinning = true
		cmds = append(cmds, tickSpinner())
	}
	return tea.Batch(cmds...)
}

func (m *Model) readStatusCmd(seq int) tea.Cmd {
	ctx := m.ctx
	dir := m.dir
	return func() tea.Msg {
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		snap, err := gitx.Status(c, dir)
		if err != nil {
			return statusMsg{seq: seq, err: strings.TrimSpace(err.Error())}
		}
		head, _ := gitx.HeadCommit(c, dir)
		return statusMsg{seq: seq, snap: snap, head: head}
	}
}

func (m *Model) readStateCmd() tea.Cmd {
	st := m.store
	dir := m.dir
	if st == nil {
		return nil
	}
	return func() tea.Msg {
		snap, err := st.RepoSnapshot(dir)
		if err != nil {
			return nil
		}
		return stateMsg{repo: snap}
	}
}

func (m *Model) isBusy() bool {
	return m.localBusy != "" || m.repoState.InProgress != nil
}

func (m *Model) activeActor() string {
	if m.localBusy != "" {
		return state.ActorManual
	}
	if m.repoState.InProgress != nil {
		return m.repoState.InProgress.Actor
	}
	return ""
}

func (m *Model) activeAction() string {
	if m.localBusy != "" {
		return m.localBusy
	}
	if m.repoState.InProgress != nil {
		return m.repoState.InProgress.Action
	}
	return ""
}

func (m *Model) activePhase() string {
	if m.localBusy != "" {
		return m.localPhase
	}
	if m.repoState.InProgress != nil {
		return m.repoState.InProgress.Phase
	}
	return ""
}

func (m *Model) latestEvent() *state.ActionEvent {
	if len(m.repoState.History) == 0 {
		return nil
	}
	return &m.repoState.History[0]
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.scrollBy(0)

	case statusMsg:
		m.statusInFlight = false
		if msg.seq >= m.minStatusSeq {
			if msg.err != "" {
				m.statusErr = msg.err
			} else {
				snap := msg.snap
				m.status = &snap
				m.statusErr = ""
				m.head = msg.head
			}
			m.scrollBy(0)
		}
		if m.statusPending {
			return m, m.requestStatusRefresh()
		}
		if msg.seq == m.statusSeq {
			seq := msg.seq
			return m, tea.Tick(statusInterval, func(time.Time) tea.Msg { return refreshTickMsg{seq: seq} })
		}

	case refreshTickMsg:
		if msg.seq == m.statusSeq {
			return m, tea.Batch(m.requestStatusRefresh(), m.readStateCmd())
		}

	case fsEventMsg:
		return m, tea.Batch(m.requestStatusRefresh(), m.readStateCmd(), waitFS(m.fsCh))

	case stateMsg:
		m.repoState = msg.repo
		if strings.TrimSpace(msg.repo.Language) != "" {
			m.language = llm.NormalizeLanguage(msg.repo.Language)
		}
		if m.isBusy() && !m.spinning {
			m.spinning = true
			return m, tickSpinner()
		}

	case spinnerTickMsg:
		if m.isBusy() {
			m.spinnerIdx = (m.spinnerIdx + 1) % len(spinnerFrames)
			return m, tickSpinner()
		}
		m.spinning = false

	case actionPhaseMsg:
		if msg.seq == m.actionSeq && m.localBusy != "" {
			m.localPhase = msg.phase
			return m, waitActionMsg(m.actionCh)
		}

	case actionDoneMsg:
		if msg.seq == m.actionSeq {
			m.localBusy = ""
			m.localPhase = ""
			m.actionCh = nil
			m.repoState.InProgress = nil
			m.repoState.History = append([]state.ActionEvent{msg.event}, m.repoState.History...)
			m.minStatusSeq = m.statusSeq + 1
			m.scrollBy(0)
			return m, tea.Batch(m.requestStatusRefresh(), m.readStateCmd())
		}

	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "c":
			return m, m.startManual("commit")
		case "p":
			return m, m.startManual("push")
		case "l":
			m.cycleLanguage()
		case "r":
			return m, tea.Batch(m.requestStatusRefresh(), m.readStateCmd())
		case "up", "k":
			m.scrollBy(-1)
		case "down", "j":
			m.scrollBy(1)
		case "pgup", "ctrl+u":
			m.scrollBy(-m.fileRows())
		case "pgdown", "ctrl+d":
			m.scrollBy(m.fileRows())
		case "home", "g":
			m.offset = 0
		case "end", "G":
			m.offset = m.maxScroll()
		}

	case tea.MouseMsg:
		switch {
		case msg.Button == tea.MouseButtonWheelUp:
			m.scrollBy(-mouseScrollLines)
		case msg.Button == tea.MouseButtonWheelDown:
			m.scrollBy(mouseScrollLines)
		case msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress &&
			msg.Y == toolbarRow && m.width >= minPanelWidth && m.height >= minPanelHeight:
			b := m.toolbarBounds()
			switch {
			case msg.X >= b.commitStart && msg.X < b.commitEnd:
				return m, m.startManual("commit")
			case msg.X >= b.pushStart && msg.X < b.pushEnd:
				return m, m.startManual("push")
			case msg.X >= b.langStart && msg.X < b.langEnd:
				m.cycleLanguage()
			}
		}
	}
	return m, nil
}

func (m *Model) cycleLanguage() {
	m.language = llm.NextLanguage(m.language, m.languages)
	if m.store != nil {
		_ = m.store.SetLanguage(m.dir, m.language)
	}
}

func (m *Model) canCommit() bool {
	return !m.isBusy() && m.status != nil && m.statusErr == "" && len(m.status.Files) > 0
}

func (m *Model) canPush() bool {
	if m.isBusy() || m.status == nil || m.statusErr != "" {
		return false
	}
	return len(m.status.Files) > 0 || m.status.Ahead > 0
}

func (m *Model) startManual(action string) tea.Cmd {
	if m.isBusy() {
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
	m.localBusy = action
	m.spinnerIdx = 0
	if action == "push" && m.status != nil && len(m.status.Files) == 0 {
		m.localPhase = "Pushing to remote…"
	} else {
		m.localPhase = "Staging changes…"
	}

	ch := make(chan tea.Msg, 16)
	m.actionCh = ch

	ctx := m.ctx
	st := m.store
	dir := m.dir
	lang := m.language
	go func() {
		defer close(ch)
		onPhase := func(phase string) {
			select {
			case ch <- actionPhaseMsg{seq: seq, phase: phase}:
			default:
			}
		}
		out, err := ops.Run(ctx, st, ops.Options{
			Dir:      dir,
			Action:   action,
			Actor:    state.ActorManual,
			Language: lang,
			OnPhase:  onPhase,
		})
		ch <- actionDoneMsg{
			seq:    seq,
			event:  out.Event,
			failed: err != nil,
		}
	}()

	cmds := []tea.Cmd{waitActionMsg(ch)}
	if !m.spinning {
		m.spinning = true
		cmds = append(cmds, tickSpinner())
	}
	return tea.Batch(cmds...)
}

func (m *Model) padX() int {
	if m.width < 34 {
		return 0
	}
	return 1
}

func (m *Model) contentWidth() int {
	return max(10, m.width-2*m.padX())
}

func (m *Model) fixedRows() int {
	// Header(1) + Divider(1) + Toolbar(1) + Spacer(1) +
	// WT Header(1) + WT Borders(2) + [Mid Spacer(1)] +
	// Act Header(1) + Act Borders(2) + Footer(1)
	if m.height <= 15 {
		return 11
	}
	return 12
}

func (m *Model) outputRows() int {
	avail := m.height - m.fixedRows()
	if avail <= 2 {
		return 1
	}
	return max(2, min(6, avail/3))
}

func (m *Model) fileRows() int {
	return max(1, m.height-m.fixedRows()-m.outputRows())
}

func (m *Model) maxScroll() int {
	if m.status == nil {
		return 0
	}
	return max(0, len(m.status.Files)-m.fileRows())
}

func (m *Model) scrollBy(step int) {
	m.offset = min(max(0, m.offset+step), m.maxScroll())
}

func (m *Model) commitButtonText() string {
	if m.activeAction() == "commit" {
		return spinnerFrames[m.spinnerIdx] + " Committing"
	}
	return "Commit"
}

func (m *Model) pushButtonText() string {
	if m.activeAction() == "push" {
		return spinnerFrames[m.spinnerIdx] + " Pushing"
	}
	return "Push"
}

func (m *Model) langPillText() string {
	label := llm.LanguageLabel(m.language)
	if m.contentWidth() < 42 {
		return label
	}
	return "Lang: " + label
}

type toolbarLayout struct {
	rendered    string
	commitStart int
	commitEnd   int
	pushStart   int
	pushEnd     int
	langStart   int
	langEnd     int
}

func (m *Model) toolbarBounds() toolbarLayout {
	pad := m.padX()
	cw := m.contentWidth()

	commitBtn := renderButton(m.commitButtonText(), m.canCommit() || m.activeAction() == "commit")
	pushBtn := renderButton(m.pushButtonText(), m.canPush() || m.activeAction() == "push")
	langBtn := styleLangPill.Render(m.langPillText())

	commitW := lipgloss.Width(commitBtn)
	pushW := lipgloss.Width(pushBtn)
	langW := lipgloss.Width(langBtn)
	gapW := lipgloss.Width(buttonGap)

	left := commitBtn + buttonGap + pushBtn
	leftW := commitW + gapW + pushW

	layout := toolbarLayout{
		commitStart: pad,
		commitEnd:   pad + commitW,
		pushStart:   pad + commitW + gapW,
		pushEnd:     pad + leftW,
	}

	if leftW+1+langW <= cw {
		spacer := cw - leftW - langW
		layout.rendered = left + strings.Repeat(" ", spacer) + langBtn
		layout.langStart = pad + leftW + spacer
		layout.langEnd = layout.langStart + langW
	} else {
		layout.rendered = left + " " + langBtn
		layout.langStart = pad + leftW + 1
		layout.langEnd = layout.langStart + langW
	}
	return layout
}

func (m *Model) View() string {
	if m.width < minPanelWidth || m.height < minPanelHeight {
		msg := styleMuted.Render("Resize panel to view ship")
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, msg)
	}

	cw := m.contentWidth()
	innerW := max(4, cw-4) // 2 border cols + 2 inner padding cols
	pad := strings.Repeat(" ", m.padX())

	var rows []string

	// Row 0: Header
	rows = append(rows, pad+m.renderHeader(cw))

	// Row 1: Subtle divider
	rows = append(rows, pad+styleDivider.Render(strings.Repeat("─", cw)))

	// Row 2: Action toolbar (Commit, Push, Lang)
	tb := m.toolbarBounds()
	rows = append(rows, pad+tb.rendered)

	// Row 3: Spacer
	rows = append(rows, "")

	// Row 4: Working Tree header
	wtTitle := styleSectionTitle.Render("Working Tree")
	wtMeta := styleMuted.Render(m.fileCount())
	rows = append(rows, pad+spreadLine(wtTitle, wtMeta, cw))

	// Working Tree card (with optional 1-col scrollbar)
	wtLines := m.statusLines(innerW)
	wtBox := renderCard(wtLines, cw, m.fileRows(), colorBorder)
	for _, line := range strings.Split(wtBox, "\n") {
		rows = append(rows, pad+line)
	}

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

func (m *Model) renderHeader(width int) string {
	left := styleBrand.Render("SHIP") + " " + styleRepo.Render(cleanPanelText(filepath.Base(m.dir)))
	var rightParts []string
	if m.status != nil && m.status.Branch != "" {
		rightParts = append(rightParts, styleBranch.Render(cleanPanelText(m.status.Branch)))
		if m.status.Upstream == "" {
			rightParts = append(rightParts, styleNoUpstream.Render("no upstream"))
		} else if m.status.UpstreamGone {
			rightParts = append(rightParts, styleNoUpstream.Render("gone"))
		} else {
			if m.status.Ahead > 0 {
				rightParts = append(rightParts, styleAhead.Render(fmt.Sprintf("↑%d", m.status.Ahead)))
			}
			if m.status.Behind > 0 {
				rightParts = append(rightParts, styleBehind.Render(fmt.Sprintf("↓%d", m.status.Behind)))
			}
		}
	}
	right := strings.Join(rightParts, " ")
	return spreadLine(left, right, width)
}

func (m *Model) renderActivityBadge() string {
	var parts []string
	if m.isBusy() {
		if m.activeActor() == state.ActorAgent {
			parts = append(parts, styleAgentBadge.Render("AGENT"))
		}
		label := "Running"
		switch m.activeAction() {
		case "commit":
			label = "Committing"
		case "push":
			label = "Pushing"
		}
		parts = append(parts, styleRunning.Render(spinnerFrames[m.spinnerIdx]+" "+label))
		return strings.Join(parts, " ")
	}

	ev := m.latestEvent()
	if ev == nil {
		return styleMuted.Render("Ready")
	}

	switch {
	case ev.Failed && ev.Committed:
		parts = append(parts, styleSuccess.Render("✓ Committed"), styleError.Render("✗ Push failed"))
	case ev.Failed:
		parts = append(parts, styleError.Render("✗ Failed"))
	case ev.Pushed:
		parts = append(parts, styleSuccess.Render("✓ Pushed"))
	case ev.Amended:
		parts = append(parts, styleSuccess.Render("✓ Amended"))
	default:
		parts = append(parts, styleSuccess.Render("✓ Committed"))
	}

	if ev.Actor == state.ActorAgent {
		parts = append(parts, styleAgentBadge.Render("AGENT"))
	} else if ev.Model != "" {
		model := strings.Join(strings.Fields(cleanPanelText(ev.Model)), " ")
		parts = append(parts, styleModelBadge.Render(model))
	}
	return strings.Join(parts, " ")
}

func (m *Model) activityBorderColor() lipgloss.AdaptiveColor {
	if m.isBusy() {
		return colorAccent
	}
	ev := m.latestEvent()
	if ev == nil {
		return colorBorder
	}
	if ev.Failed {
		return colorError
	}
	return colorSuccess
}

func (m *Model) renderFooter(width int) string {
	commitKey := styleKey.Render("c") + styleMuted.Render(" commit")
	if !m.canCommit() {
		commitKey = styleKeyDisabled.Render("c commit")
	}
	pushKey := styleKey.Render("p") + styleMuted.Render(" push")
	if !m.canPush() {
		pushKey = styleKeyDisabled.Render("p push")
	}
	langKey := styleKey.Render("l") + styleMuted.Render(" lang")
	scrollKey := styleKey.Render("↑/↓") + styleMuted.Render(" scroll")
	quitKey := styleKey.Render("q") + styleMuted.Render(" quit")
	sep := styleMuted.Render(" · ")

	full := commitKey + sep + pushKey + sep + langKey + sep + scrollKey + sep + quitKey
	if lipgloss.Width(full) <= width {
		return full
	}
	medium := commitKey + sep + pushKey + sep + langKey + sep + quitKey
	if lipgloss.Width(medium) <= width {
		return medium
	}
	return commitKey + sep + pushKey + sep + quitKey
}

func (m *Model) statusLines(width int) []string {
	switch {
	case m.status == nil && m.statusErr == "":
		return []string{styleMuted.Render("Checking working tree…")}
	case m.statusErr != "":
		msg := strings.ReplaceAll(cleanPanelText(m.statusErr), "\n", " ")
		return []string{styleError.Render("Status error: ") + ansi.Truncate(msg, max(1, width-14), "…")}
	case len(m.status.Files) == 0:
		switch {
		case m.status.Ahead > 0:
			noun := "commits"
			if m.status.Ahead == 1 {
				noun = "commit"
			}
			return []string{styleSuccess.Render("✓ ") + styleMuted.Render(fmt.Sprintf("Working tree clean · %d %s ready to push", m.status.Ahead, noun))}
		case m.status.Upstream != "" && !m.status.UpstreamGone:
			return []string{styleSuccess.Render("✓ ") + styleMuted.Render("Working tree clean · up to date")}
		default:
			return []string{styleSuccess.Render("✓ ") + styleMuted.Render("Working tree clean")}
		}
	default:
		total := len(m.status.Files)
		viewH := m.fileRows()
		showBar := total > viewH && width > 4
		textW := width
		if showBar {
			textW = width - 2 // 1 space + 1 scrollbar column
		}

		thumbStart, thumbEnd := scrollbarThumb(m.offset, viewH, total)
		end := min(m.offset+viewH, total)
		out := make([]string, 0, end-m.offset)
		for rowIdx, f := range m.status.Files[m.offset:end] {
			line := ansi.Truncate(f.Colored, textW, "…")
			if showBar {
				padW := max(0, textW-lipgloss.Width(line))
				bar := styleScrollTrack.Render("│")
				if rowIdx >= thumbStart && rowIdx < thumbEnd {
					bar = styleScrollThumb.Render("┃")
				}
				line = line + strings.Repeat(" ", padW) + " " + bar
			}
			out = append(out, line)
		}
		return out
	}
}

func scrollbarThumb(offset, viewH, total int) (start, end int) {
	if total <= viewH || viewH <= 0 {
		return 0, 0
	}
	thumbH := max(1, (viewH*viewH+total/2)/total)
	if thumbH > viewH {
		thumbH = viewH
	}
	maxOff := total - viewH
	maxStart := viewH - thumbH
	if maxOff <= 0 || maxStart <= 0 {
		return 0, thumbH
	}
	start = (offset*maxStart + maxOff/2) / maxOff
	if start < 0 {
		start = 0
	}
	if start > maxStart {
		start = maxStart
	}
	return start, start + thumbH
}

func (m *Model) fileCount() string {
	if m.status == nil || len(m.status.Files) == 0 {
		return ""
	}
	total := len(m.status.Files)
	if total <= m.fileRows() {
		if total == 1 {
			return "1 file"
		}
		return fmt.Sprintf("%d files", total)
	}
	return fmt.Sprintf("%d–%d of %d", m.offset+1, min(total, m.offset+m.fileRows()), total)
}

func (m *Model) activityLines(width int) []string {
	if m.isBusy() {
		phase := m.activePhase()
		if phase == "" {
			if m.activeAction() == "push" {
				phase = "Pushing…"
			} else {
				phase = "Committing…"
			}
		}
		prefix := ""
		if m.activeActor() == state.ActorAgent {
			prefix = "Agent: "
		}
		return []string{styleRunning.Render(spinnerFrames[m.spinnerIdx]) + " " + styleText.Render(prefix+phase)}
	}

	ev := m.latestEvent()
	if ev == nil {
		var lines []string
		if m.head.Hash != "" {
			headLine := styleMuted.Render("HEAD "+m.head.Hash+" ") + styleText.Render(cleanPanelText(m.head.Subject))
			if m.head.RelTime != "" {
				headLine += styleMuted.Render(" · " + m.head.RelTime)
			}
			lines = append(lines, ansi.Truncate(headLine, width, "…"))
		}
		lines = append(lines, ansi.Truncate(styleMuted.Render("Click Commit/Push or press c/p · l language"), width, "…"))
		return lines
	}

	limit := m.outputRows()
	var rows []string

	if !ev.Failed {
		if ev.UsedFallback && limit > 2 {
			rows = append(rows, styleWarning.Render("Fallback provider used"))
		}
		if ev.Subject != "" {
			hashPrefix := ""
			if ev.Hash != "" {
				hashPrefix = styleSuccess.Render(ev.Hash) + " "
			}
			subj := cleanPanelText(ev.Subject)
			rows = append(rows, ansi.Truncate(hashPrefix+styleBoldText.Render(subj), width, "…"))
		}
		var detail []string
		if ev.Pushed {
			if ev.Upstream != "" {
				detail = append(detail, "pushed -> "+ev.Upstream)
			} else {
				detail = append(detail, "pushed")
			}
		} else if ev.Amended {
			if ev.Branch != "" {
				detail = append(detail, "amended on "+ev.Branch)
			} else {
				detail = append(detail, "amended")
			}
		} else if ev.Committed {
			if ev.Branch != "" {
				detail = append(detail, "committed on "+ev.Branch)
			} else {
				detail = append(detail, "committed")
			}
		}
		if ev.Language != "" && ev.Actor != state.ActorAgent {
			detail = append(detail, llm.LanguageLabel(ev.Language))
		}
		if !ev.FinishedAt.IsZero() {
			detail = append(detail, relativeTime(ev.FinishedAt))
		}
		if len(detail) > 0 {
			rows = append(rows, ansi.Truncate(styleMuted.Render(strings.Join(detail, " · ")), width, "…"))
		}
		if len(rows) > limit {
			rows = rows[:limit]
		}
		return rows
	}

	// Failed event: surface the primary error clearly plus any commit context.
	if ev.Committed && ev.Subject != "" && limit > 1 {
		rows = append(rows, ansi.Truncate(styleSuccess.Render("✓ "+ev.Hash)+" "+styleText.Render(cleanPanelText(ev.Subject)), width, "…"))
	}
	errText := strings.TrimSpace(ev.Error)
	if errText == "" {
		errText = strings.TrimSpace(ev.Output)
	}
	if errText == "" {
		errText = "Action failed"
	}
	for _, raw := range cleanLines(errText) {
		if len(rows) >= limit {
			break
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		wrapped := strings.Split(ansi.Wrap(trimmed, max(4, width), ""), "\n")
		for _, part := range wrapped {
			if len(rows) >= limit {
				break
			}
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			rows = append(rows, ansi.Truncate(styleError.Render(part), width, "…"))
		}
	}
	if len(rows) == 0 {
		rows = append(rows, styleError.Render("Action failed"))
	}
	return rows
}

func relativeTime(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < 10*time.Second:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func renderCard(lines []string, totalWidth, innerHeight int, borderColor lipgloss.AdaptiveColor) string {
	innerWidth := max(2, totalWidth-2)
	textWidth := max(1, innerWidth-2)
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

func cleanLines(s string) []string {
	stripped := ansi.Strip(s)
	rawLines := strings.Split(stripped, "\n")
	out := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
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
