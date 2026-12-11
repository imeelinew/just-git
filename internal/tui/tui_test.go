package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/imeelinew/ship/internal/gitx"
	"github.com/imeelinew/ship/internal/llm"
	"github.com/imeelinew/ship/internal/prefs"
)

func TestToolbarLanguageClickAndKeyCycle(t *testing.T) {
	t.Setenv("SHIP_HOME", t.TempDir())
	repo := t.TempDir()

	m := NewModel(context.Background(), repo)
	m.width, m.height = 72, 24
	m.language = llm.LangAuto
	m.languages = []string{llm.LangAuto, llm.LangZH, llm.LangEN}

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
	if got := prefs.GetLanguage(gitx.CanonicalPath(repo)); got != llm.LangZH {
		t.Fatalf("expected persisted language %q, got %q", llm.LangZH, got)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if m.language != llm.LangEN {
		t.Fatalf("expected 'l' to cycle to %q, got %q", llm.LangEN, m.language)
	}
}

func TestMouseWheelScrollAndClamping(t *testing.T) {
	t.Setenv("SHIP_HOME", t.TempDir())
	m := NewModel(context.Background(), t.TempDir())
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
	for i := 0; i < 30; i++ {
		m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown})
	}
	if m.offset != m.maxScroll() {
		t.Fatalf("expected clamped offset %d, got %d", m.maxScroll(), m.offset)
	}
	if !strings.Contains(ansi.Strip(m.View()), "┃") {
		t.Fatalf("expected vertical scrollbar thumb in view")
	}
}

func TestSingleFlightStatusRefresh(t *testing.T) {
	t.Setenv("SHIP_HOME", t.TempDir())
	m := NewModel(context.Background(), t.TempDir())
	if cmd := m.requestStatusRefresh(); cmd == nil {
		t.Fatalf("expected first status refresh command")
	}
	if cmd := m.requestStatusRefresh(); cmd != nil {
		t.Fatalf("expected concurrent refresh to coalesce while in-flight")
	}
	if !m.statusPending {
		t.Fatalf("expected statusPending=true when coalesced")
	}
}
