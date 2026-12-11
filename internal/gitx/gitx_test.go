package gitx

import (
	"bytes"
	"context"
	"encoding/json"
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

func TestInspectJSONExplicitEmptyFields(t *testing.T) {
	dir := t.TempDir()
	runGitTest(t, dir, "init", "-b", "main")
	runGitTest(t, dir, "config", "user.name", "Test")
	runGitTest(t, dir, "config", "user.email", "test@example.com")
	runGitTest(t, dir, "config", "commit.gpgsign", "false")

	rc, err := Inspect(context.Background(), dir, 8)
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	raw, err := json.Marshal(rc)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	text := string(raw)
	for _, want := range []string{`"files":[]`, `"recent_commits":[]`, `"upstream":""`, `"ahead":0`, `"behind":0`} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %s in JSON, got %s", want, text)
		}
	}
}

func TestCheckStagedSafety(t *testing.T) {
	dir := t.TempDir()
	runGitTest(t, dir, "init", "-b", "main")
	runGitTest(t, dir, "config", "user.name", "Test")
	runGitTest(t, dir, "config", "user.email", "test@example.com")
	runGitTest(t, dir, "config", "commit.gpgsign", "false")

	// Commit an accidental .env first so we can verify deleting it is allowed later.
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, dir, "add", ".env")
	runGitTest(t, dir, "commit", "-m", "initial")

	// Deleting .env + adding safe .env.example + id_rsa.pub should pass
	if err := os.Remove(filepath.Join(dir, ".env")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env.example"), []byte("SECRET=\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "id_rsa.pub"), []byte("ssh-rsa AAA\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, dir, "add", "-A")
	blocked, err := CheckStagedSafety(context.Background(), dir, 1024)
	if err != nil {
		t.Fatalf("CheckStagedSafety failed: %v", err)
	}
	if len(blocked) != 0 {
		t.Fatalf("expected 0 blocked files, got %+v", blocked)
	}

	// Now stage a secret .key and an oversized file (>1024 bytes)
	if err := os.WriteFile(filepath.Join(dir, "server.key"), []byte("PRIVATE KEY\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), bytes.Repeat([]byte("x"), 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, dir, "add", "server.key", "blob.bin")

	blocked, err = CheckStagedSafety(context.Background(), dir, 1024)
	if err != nil {
		t.Fatalf("CheckStagedSafety failed: %v", err)
	}
	if len(blocked) != 2 {
		t.Fatalf("expected 2 blocked files, got %+v", blocked)
	}
}

func TestDiffStatAndTruncationFooter(t *testing.T) {
	dir := t.TempDir()
	runGitTest(t, dir, "init", "-b", "main")
	runGitTest(t, dir, "config", "user.name", "Test")
	runGitTest(t, dir, "config", "user.email", "test@example.com")
	runGitTest(t, dir, "config", "commit.gpgsign", "false")

	for i := 0; i < 12; i++ {
		name := filepath.Join(dir, "file_"+string(rune('a'+i))+".txt")
		if err := os.WriteFile(name, []byte("base\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGitTest(t, dir, "add", "-A")
	runGitTest(t, dir, "commit", "-m", "base")

	bigLine := strings.Repeat("0123456789abcdef", 200) + "\n"
	for i := 0; i < 12; i++ {
		name := filepath.Join(dir, "file_"+string(rune('a'+i))+".txt")
		if err := os.WriteFile(name, []byte(strings.Repeat(bigLine, 2)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	stat, err := DiffStat(context.Background(), dir, false, nil, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("DiffStat failed: %v", err)
	}
	if !strings.Contains(stat, "12 files changed") {
		t.Fatalf("expected stat summary, got:\n%s", stat)
	}

	diff, err := Diff(context.Background(), dir, false, nil, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("Diff failed: %v", err)
	}
	if !strings.Contains(diff, "... [truncated:") || !strings.Contains(diff, "ship diff --stat") {
		t.Fatalf("expected truncation footer in diff, got tail:\n%s", diff[max(0, len(diff)-300):])
	}
}
