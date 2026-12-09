package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestPanelStatusColorsFilenames(t *testing.T) {
	dir := repoTest(t)
	gitTest(t, dir, "config", "color.status.updated", "green")
	gitTest(t, dir, "config", "color.status.changed", "red")
	gitTest(t, dir, "config", "color.status.untracked", "bold blue")
	gitTest(t, dir, "config", "status.branch", "true")
	writeTest(t, filepath.Join(dir, "tracked.txt"), "updated\n")
	gitTest(t, dir, "add", "tracked.txt")
	writeTest(t, filepath.Join(dir, "tracked.txt"), "updated again\n")
	gitTest(t, dir, "rm", "deleted.txt")
	writeTest(t, filepath.Join(dir, "中文.md"), "new\n")

	panel := gitPanel{ctx: context.Background(), dir: dir}
	snapshot := panel.readStatus().(statusSnapshot)
	if snapshot.err != "" {
		t.Fatal(snapshot.err)
	}
	want := []string{
		"\x1b[32mD\x1b[m  \x1b[32mdeleted.txt\x1b[m",
		"\x1b[32mM\x1b[m\x1b[31mM\x1b[m \x1b[31mtracked.txt\x1b[m",
		"\x1b[1;34m??\x1b[m \x1b[1;34m中文.md\x1b[m",
	}
	if !slices.Equal(snapshot.files, want) {
		t.Fatalf("got %q, want %q", snapshot.files, want)
	}
	if snapshot.branch != "main" {
		t.Fatalf("branch = %q, want main", snapshot.branch)
	}
}

func TestParseBranchHeader(t *testing.T) {
	cases := []struct {
		header   string
		branch   string
		upstream string
		ahead    int
		behind   int
		gone     bool
	}{
		{"## main", "main", "", 0, 0, false},
		{"## main...origin/main", "main", "origin/main", 0, 0, false},
		{"## main...origin/main [ahead 2]", "main", "origin/main", 2, 0, false},
		{"## main...origin/main [behind 3]", "main", "origin/main", 0, 3, false},
		{"## main...origin/main [ahead 2, behind 1]", "main", "origin/main", 2, 1, false},
		{"## main...origin/main [gone]", "main", "origin/main", 0, 0, true},
		{"## No commits yet on feat/ui", "feat/ui", "", 0, 0, false},
		{"## HEAD (no branch)", "HEAD (detached)", "", 0, 0, false},
	}
	for _, tc := range cases {
		var s statusSnapshot
		parseBranchHeader(tc.header, &s)
		if s.branch != tc.branch || s.upstream != tc.upstream || s.ahead != tc.ahead || s.behind != tc.behind || s.upstreamGone != tc.gone {
			t.Errorf("%q => %+v, want branch=%q upstream=%q ahead=%d behind=%d gone=%v",
				tc.header, s, tc.branch, tc.upstream, tc.ahead, tc.behind, tc.gone)
		}
	}
}

func TestActionProgressNotLeakedIntoCompletedLog(t *testing.T) {
	dir := repoTest(t)
	remote := t.TempDir()
	gitTest(t, remote, "init", "--bare", "-b", "main")
	gitTest(t, dir, "remote", "add", "origin", remote)
	gitTest(t, dir, "push", "-u", "origin", "main")
	writeTest(t, filepath.Join(dir, "tracked.txt"), "after\n")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"deepseek-flash","choices":[{"message":{"content":"Update tracked file"}}]}`)
	}))
	defer server.Close()
	configureTest(t, server.URL+"/v1")

	var out bytes.Buffer
	var phases []string
	outcome, err := runActionWithProgress(context.Background(), dir, "push", nil, &out, &out, func(p string) {
		phases = append(phases, p)
	})
	if err != nil {
		t.Fatalf("runActionWithProgress: %v\n%s", err, out.String())
	}
	if !outcome.committed || !outcome.pushed || outcome.model != "deepseek-flash" {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}
	if strings.Contains(out.String(), generatingMessage) {
		t.Fatalf("final output leaked progress line: %q", out.String())
	}
	wantPhases := []string{"Staging changes…", "Generating commit message…", "Committing changes…", "Pushing to remote…"}
	if !slices.Equal(phases, wantPhases) {
		t.Fatalf("phases = %q, want %q", phases, wantPhases)
	}
}

func TestStaleStatusSnapshotIgnoredAfterAction(t *testing.T) {
	m := &gitPanel{
		ctx:       context.Background(),
		dir:       "/tmp/demo",
		width:     60,
		height:    24,
		statusSeq: 1,
		actionSeq: 1,
		busy:      "commit",
		status:    &statusSnapshot{seq: 1, branch: "main", files: []string{" M a.go"}},
	}

	// Action finishes: bumps statusSeq and minStatusSeq to 2.
	_, cmd := m.Update(actionResult{
		seq:           1,
		action:        "commit",
		actionOutcome: actionOutcome{model: "deepseek-flash", committed: true},
		output:        "[main 666f0ad] Update a.go\n 1 file changed\n",
	})
	if cmd == nil {
		t.Fatal("expected immediate status refresh cmd after actionResult")
	}
	if m.busy != "" {
		t.Fatalf("expected busy to be cleared, got %q", m.busy)
	}

	// Simulate an in-flight pre-action statusSnapshot (seq=1) arriving late.
	m.Update(statusSnapshot{seq: 1, branch: "main", files: []string{" M stale.go"}})
	if len(m.status.files) != 1 || m.status.files[0] != " M a.go" {
		t.Fatalf("stale snapshot overwrote status: %+v", m.status.files)
	}

	// Now the fresh post-action snapshot (seq=2) arrives.
	m.Update(statusSnapshot{seq: 2, branch: "main", upstream: "origin/main", ahead: 1})
	if len(m.status.files) != 0 || m.status.ahead != 1 {
		t.Fatalf("fresh snapshot not applied: %+v", m.status)
	}
}

func TestButtonStatesAndMouseHitTest(t *testing.T) {
	m := &gitPanel{
		ctx:    context.Background(),
		dir:    "/tmp/demo",
		width:  60,
		height: 24,
	}

	// Clean & up-to-date: neither button enabled.
	m.status = &statusSnapshot{branch: "main", upstream: "origin/main", ahead: 0}
	if m.canCommit() || m.canPush() {
		t.Fatalf("expected both disabled when clean & up to date: commit=%v push=%v", m.canCommit(), m.canPush())
	}

	// Clean & 1 commit ahead: only Push enabled.
	m.status = &statusSnapshot{branch: "main", upstream: "origin/main", ahead: 1}
	if m.canCommit() || !m.canPush() {
		t.Fatalf("expected commit=false push=true when clean & ahead: commit=%v push=%v", m.canCommit(), m.canPush())
	}

	// Dirty tree: both enabled.
	m.status = &statusSnapshot{branch: "main", upstream: "origin/main", files: []string{" M main.go"}}
	if !m.canCommit() || !m.canPush() {
		t.Fatalf("expected both enabled when dirty: commit=%v push=%v", m.canCommit(), m.canPush())
	}

	cStart, cEnd, pStart, pEnd := m.buttonBounds()
	if !(cStart < cEnd && cEnd < pStart && pStart < pEnd) {
		t.Fatalf("invalid button bounds: commit=[%d,%d) push=[%d,%d)", cStart, cEnd, pStart, pEnd)
	}

	// Click outside buttons does nothing.
	_, cmd := m.Update(tea.MouseMsg{X: pEnd + 5, Y: buttonRow, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if cmd != nil || m.busy != "" {
		t.Fatalf("click outside buttons should not trigger action")
	}
}

func TestViewDimensionsAndCarriageReturnCleaning(t *testing.T) {
	cleaned := cleanLines("Writing objects: 10%\rWriting objects: 100% (3/3), done.\nTo origin\n")
	if cleaned[0] != "Writing objects: 100% (3/3), done." {
		t.Fatalf("carriage return not resolved: %q", cleaned[0])
	}

	m := &gitPanel{
		ctx:    context.Background(),
		dir:    "/Users/eli/Dev/Vitals",
		status: &statusSnapshot{branch: "main", upstream: "origin/main", ahead: 0},
		result: &actionResult{
			action:        "push",
			actionOutcome: actionOutcome{model: "deepseek-flash", committed: true, pushed: true},
			output:        "[main 666f0ad] Replace badge icon and update header\n 1 file changed, 27 insertions(+), 32 deletions(-)\nTo https://github.com/imeelinew/Vitals.git\n   db23745..666f0ad  main -> main\n",
		},
	}

	for _, sz := range [][2]int{{30, 14}, {60, 26}, {100, 35}} {
		m.width, m.height = sz[0], sz[1]
		view := m.View()
		lines := strings.Split(view, "\n")
		if len(lines) > m.height {
			t.Errorf("%dx%d: view has %d lines, exceeds height %d", m.width, m.height, len(lines), m.height)
		}
		for i, line := range lines {
			if w := ansi.StringWidth(line); w > m.width {
				t.Errorf("%dx%d line %d width %d exceeds %d: %q", m.width, m.height, i, w, m.width, ansi.Strip(line))
			}
		}
		plain := ansi.Strip(view)
		if strings.Contains(plain, "Generating commit message") {
			t.Errorf("%dx%d: completed view should not contain stale generating message", m.width, m.height)
		}
		if !strings.Contains(plain, "Done") || !strings.Contains(plain, "deepseek-flash") {
			t.Errorf("%dx%d: completed view missing Done badge or model:\n%s", m.width, m.height, plain)
		}
	}
}
