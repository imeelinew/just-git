package gitx

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s (%v)", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

func TestStatusAndStagedDiff(t *testing.T) {
	dir := t.TempDir()
	runGitTest(t, dir, "init", "-b", "main")
	runGitTest(t, dir, "config", "user.name", "Test")
	runGitTest(t, dir, "config", "user.email", "test@example.com")
	runGitTest(t, dir, "config", "commit.gpgsign", "false")

	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, dir, "add", "-A")
	runGitTest(t, dir, "commit", "-m", "Initial commit")

	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := Status(context.Background(), dir)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if snap.Branch != "main" || len(snap.Files) != 1 || snap.Files[0].Path != "hello.txt" {
		t.Fatalf("unexpected status: %+v", snap)
	}

	if err := StageAll(context.Background(), dir, nil, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("StageAll failed: %v", err)
	}
	diff, err := StagedDiff(context.Background(), dir, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("StagedDiff failed: %v", err)
	}
	if !strings.Contains(diff, "+two") {
		t.Fatalf("expected diff to contain +two, got:\n%s", diff)
	}
}
