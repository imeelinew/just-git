package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/imeelinew/ship/internal/gitx"
	"github.com/imeelinew/ship/internal/llm"
	"github.com/imeelinew/ship/internal/state"
)

func TestToolbarLanguageClickAndKeyCycle(t *testing.T) {
	shipHome := t.TempDir()
	t.Setenv("SHIP_HOME", shipHome)
	st, err := state.Open(shipHome)
	if err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	m := NewModel(context.Background(), st, repo)
	m.width, m.height = 72, 24
	m.language = llm.LangAuto
	m.languages = []string{llm.LangAuto, llm.LangZH, llm.LangEN}

	// Click directly on the language pill
	tb := m.toolbarBounds()
	m.Update(tea.MouseMsg{
		X:      tb.langStart + 1,
		Y:      toolbarRow,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	if m.language != llm.LangZH {
		t.Fatalf("expected click to cycle to %q, got %q", llm.LangZH, m.language)
	}

	// Verify persisted to state store
	snap, err := st.RepoSnapshot(gitx.CanonicalPath(repo))
	if err != nil {
		t.Fatal(err)
	}
	if snap.Language != llm.LangZH {
		t.Fatalf("expected persisted language %q, got %q", llm.LangZH, snap.Language)
	}

	// Press 'l' to cycle to English
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if m.language != llm.LangEN {
		t.Fatalf("expected 'l' to cycle to %q, got %q", llm.LangEN, m.language)
	}
}

func TestMouseWheelScrollAndClamping(t *testing.T) {
	m := NewModel(context.Background(), nil, t.TempDir())
	m.width, m.height = 60, 18
	files := make([]gitx.FileEntry, 20)
	for i := range files {
		name := fmt.Sprintf("file_%02d.go", i+1)
		files[i] = gitx.FileEntry{Code: " M", Path: name, Colored: " M " + name}
	}
	m.status = &gitx.StatusSnapshot{Branch: "main", Files: files}

	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown})
	if m.offset != mouseScrollLines {
		t.Fatalf("expected offset %d, got %d", mouseScrollLines, m.offset)
	}

	// Overshoot scroll down must clamp tightly at maxScroll
	for i := 0; i < 30; i++ {
		m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown})
	}
	if m.offset != m.maxScroll() {
		t.Fatalf("expected clamped offset %d, got %d", m.maxScroll(), m.offset)
	}

	// Rendered view should include scrollbar characters
	plain := ansi.Strip(m.View())
	if !strings.Contains(plain, "┃") {
		t.Fatalf("expected vertical scrollbar thumb in view:\n%s", plain)
	}
}

func TestLiveAgentActivitySyncRendering(t *testing.T) {
	m := NewModel(context.Background(), nil, t.TempDir())
	m.width, m.height = 76, 22
	m.status = &gitx.StatusSnapshot{Branch: "main", Upstream: "origin/main"}

	// Simulate external agent in progress
	m.Update(stateMsg{repo: state.RepoState{
		InProgress: &state.ActiveOp{
			ID:        "1",
			Actor:     state.ActorAgent,
			Action:    "push",
			Phase:     "Pushing to remote…",
			StartedAt: time.Now(),
		},
	}})
	if !m.isBusy() {
		t.Fatalf("expected busy while external agent is running")
	}
	viewBusy := ansi.Strip(m.View())
	if !strings.Contains(viewBusy, "AGENT") || !strings.Contains(viewBusy, "Agent: Pushing to remote…") {
		t.Fatalf("expected live agent status in view:\n%s", viewBusy)
	}

	// Simulate external agent completed push
	m.Update(stateMsg{repo: state.RepoState{
		History: []state.ActionEvent{
			{
				ID:         "1",
				Actor:      state.ActorAgent,
				Action:     "push",
				Branch:     "main",
				Upstream:   "origin/main",
				Hash:       "a1b2c3d",
				Subject:    "feat: agent-native ship",
				Committed:  true,
				Pushed:     true,
				FinishedAt: time.Now(),
			},
		},
	}})
	if m.isBusy() {
		t.Fatalf("expected idle after agent finished")
	}
	viewDone := ansi.Strip(m.View())
	if !strings.Contains(viewDone, "✓ Pushed") || !strings.Contains(viewDone, "AGENT") || !strings.Contains(viewDone, "feat: agent-native ship") {
		t.Fatalf("expected completed agent event in view:\n%s", viewDone)
	}
}

func TestWatcherIgnoresLockFilesAndNotifiesStateWrite(t *testing.T) {
	shipHome := t.TempDir()
	st, err := state.Open(shipHome)
	if err != nil {
		t.Fatal(err)
	}
	gitDir := t.TempDir()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, closeWatch := startWatcher(ctx, st, gitDir)
	defer closeWatch()

	// Touching state.lock, temp files, or .git/index.lock + calling st.Load() must NOT trigger notifications.
	if err := os.WriteFile(filepath.Join(shipHome, "state.lock"), []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "index.lock"), []byte("lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := st.Load(); err != nil {
			t.Fatal(err)
		}
	}

	select {
	case <-ch:
		t.Fatalf("expected lock/read operations not to trigger fsnotify event")
	case <-time.After(200 * time.Millisecond):
	}

	// Real state.json update must trigger a debounced notification.
	if err := st.SetLanguage("/tmp/repo", llm.LangZH); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("expected state.json update to trigger fsnotify event")
	}

	// Single-flight status refresh must coalesce concurrent requests.
	m := NewModel(ctx, st, t.TempDir())
	if cmd := m.requestStatusRefresh(); cmd == nil {
		t.Fatalf("expected first status refresh command")
	}
	if cmd := m.requestStatusRefresh(); cmd != nil {
		t.Fatalf("expected concurrent refresh to be coalesced while in-flight")
	}
	if !m.statusPending {
		t.Fatalf("expected statusPending=true when coalesced")
	}
}
