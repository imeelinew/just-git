package ops

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imeelinew/ship/internal/gitx"
	"github.com/imeelinew/ship/internal/llm"
	"github.com/imeelinew/ship/internal/state"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s (%v)", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

func setupRepoWithRemote(t *testing.T) (repo string, remote string) {
	t.Helper()
	remote = filepath.Join(t.TempDir(), "remote.git")
	runGit(t, filepath.Dir(remote), "init", "--bare", remote)

	repo = filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "config", "user.name", "Test")
	runGit(t, repo, "config", "user.email", "test@example.com")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	runGit(t, repo, "remote", "add", "origin", remote)

	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "feat: initial commit")
	return gitx.CanonicalPath(repo), remote
}

func TestAgentPartialCommitAndPushWithUpstream(t *testing.T) {
	repo, _ := setupRepoWithRemote(t)
	shipHome := t.TempDir()
	t.Setenv("SHIP_HOME", shipHome)
	st, err := state.Open(shipHome)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "b.txt"), []byte("keep dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Commit only a.txt as agent (0 external LLM calls)
	out, err := Run(context.Background(), st, Options{
		Dir:     repo,
		Action:  "commit",
		Actor:   state.ActorAgent,
		Message: "fix: update a.txt only",
		Paths:   []string{"a.txt"},
	})
	if err != nil {
		t.Fatalf("commit failed: %v", err)
	}
	if !out.Committed || out.Subject != "fix: update a.txt only" || out.DirtyAfter != 1 {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	if !strings.Contains(out.OneLine(), "committed") || !strings.Contains(out.OneLine(), "1 dirty") {
		t.Fatalf("unexpected one-line: %q", out.OneLine())
	}

	// Verify state store recorded agent event
	snap, err := st.RepoSnapshot(repo)
	if err != nil {
		t.Fatal(err)
	}
	if snap.InProgress != nil || len(snap.History) != 1 || snap.History[0].Actor != state.ActorAgent {
		t.Fatalf("unexpected repo state: %+v", snap)
	}

	// Push remaining b.txt with -u on a branch without upstream
	pushOut, err := Run(context.Background(), st, Options{
		Dir:         repo,
		Action:      "push",
		Actor:       state.ActorAgent,
		Message:     "feat: add b.txt",
		SetUpstream: true,
	})
	if err != nil {
		t.Fatalf("push -u failed: %v", err)
	}
	if !pushOut.Pushed || pushOut.Upstream != "origin/main" || pushOut.DirtyAfter != 0 {
		t.Fatalf("unexpected push outcome: %+v", pushOut)
	}
}

func TestManualCommitUsesSavedRepoLanguage(t *testing.T) {
	repo, _ := setupRepoWithRemote(t)
	shipHome := t.TempDir()
	t.Setenv("SHIP_HOME", shipHome)
	st, err := state.Open(shipHome)
	if err != nil {
		t.Fatal(err)
	}

	var gotSystemPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []map[string]string `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body.Messages) > 0 {
			gotSystemPrompt = body.Messages[0]["content"]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "test-llm",
			"choices": []map[string]any{
				{"message": map[string]string{"content": "更新配置文件"}},
			},
		})
	}))
	defer srv.Close()

	cfgBytes, _ := json.Marshal(llm.Config{
		ProviderConfig: llm.ProviderConfig{
			BaseURL: srv.URL,
			Model:   "test-llm",
		},
		CommitLanguage: llm.LangEN,
	})
	if err := os.WriteFile(filepath.Join(shipHome, "config.json"), cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Override this repo's language to Chinese via state store
	if err := st.SetLanguage(repo, llm.LangZH); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("manual edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := Run(context.Background(), st, Options{
		Dir:        repo,
		Action:     "commit",
		Actor:      state.ActorManual,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("manual commit failed: %v", err)
	}
	if out.Model != "test-llm" || out.Language != llm.LangZH || out.Subject != "更新配置文件" {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	if !strings.Contains(gotSystemPrompt, `"简体中文"`) || !strings.Contains(gotSystemPrompt, "feat: initial commit") {
		t.Fatalf("expected repo language and history in prompt, got:\n%s", gotSystemPrompt)
	}
}
