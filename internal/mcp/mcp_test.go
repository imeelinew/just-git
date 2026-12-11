package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imeelinew/ship/internal/gitx"
	"github.com/imeelinew/ship/internal/state"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	run("config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-m", "feat: bootstrap")
	return gitx.CanonicalPath(dir)
}

func TestMCPStatusAndCommit(t *testing.T) {
	repo := initTestRepo(t)
	shipHome := t.TempDir()
	st, err := state.Open(shipHome)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n// updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	requests := []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "initialize"},
		{"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
		{
			"jsonrpc": "2.0",
			"id":      3,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "ship_status",
				"arguments": map[string]any{"dir": repo},
			},
		},
		{
			"jsonrpc": "2.0",
			"id":      4,
			"method":  "tools/call",
			"params": map[string]any{
				"name": "ship_commit",
				"arguments": map[string]any{
					"dir":     repo,
					"message": "chore: update comment",
				},
			},
		},
	}

	var in bytes.Buffer
	for _, r := range requests {
		b, _ := json.Marshal(r)
		in.Write(b)
		in.WriteByte('\n')
	}

	var out bytes.Buffer
	if err := ServeStdio(context.Background(), st, &in, &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 responses, got %d:\n%s", len(lines), out.String())
	}
	if !strings.Contains(lines[2], "feat: bootstrap") || !strings.Contains(lines[2], "main.go") {
		t.Fatalf("expected recent history and dirty file in ship_status: %s", lines[2])
	}
	if !strings.Contains(lines[3], "committed") || !strings.Contains(lines[3], "chore: update comment") {
		t.Fatalf("expected one-line commit summary in ship_commit: %s", lines[3])
	}

	snap, err := st.RepoSnapshot(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.History) != 1 || snap.History[0].Actor != state.ActorAgent {
		t.Fatalf("expected recorded agent commit event, got %+v", snap)
	}
}
