package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLanguageHelpers(t *testing.T) {
	if got := NormalizeLanguage("zh"); got != LangZH {
		t.Fatalf("expected %q, got %q", LangZH, got)
	}
	if got := NormalizeLanguage("en"); got != LangEN {
		t.Fatalf("expected %q, got %q", LangEN, got)
	}
	if got := NormalizeLanguage(""); got != LangAuto {
		t.Fatalf("expected %q, got %q", LangAuto, got)
	}
	if got := LanguageLabel(LangZH); got != "中文" {
		t.Fatalf("expected 中文, got %q", got)
	}

	avail := AvailableLanguages(Config{CommitLanguage: LangZH})
	if len(avail) != 3 || avail[0] != LangAuto || avail[1] != LangZH || avail[2] != LangEN {
		t.Fatalf("unexpected available languages: %v", avail)
	}
	if got := NextLanguage(LangAuto, avail); got != LangZH {
		t.Fatalf("expected %q, got %q", LangZH, got)
	}
	if got := NextLanguage(LangEN, avail); got != LangAuto {
		t.Fatalf("expected wrap to %q, got %q", LangAuto, got)
	}
}

func TestBuildPromptIncludesHistory(t *testing.T) {
	p := BuildPrompt(LangAuto, []string{"feat: add ship CLI", "fix: clamp scroll"})
	if !strings.Contains(p, "Recent repository commits") || !strings.Contains(p, "feat: add ship CLI") {
		t.Fatalf("expected history in auto prompt, got:\n%s", p)
	}

	pZH := BuildPrompt(LangZH, []string{"feat: add ship CLI"})
	if !strings.Contains(pZH, `"简体中文"`) {
		t.Fatalf("expected requested language in prompt, got:\n%s", pZH)
	}
}

func TestGenerateFallbackOn5xx(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusBadGateway)
	}))
	defer primary.Close()

	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string              `json:"model"`
			Messages []map[string]string `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if !strings.Contains(body.Messages[0]["content"], "feat: prior commit") {
			t.Errorf("expected recent commits in system prompt, got %q", body.Messages[0]["content"])
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "backup-model",
			"choices": []map[string]any{
				{"message": map[string]string{"content": "修复状态栏对齐"}},
			},
		})
	}))
	defer fallback.Close()

	cfg := Config{
		ProviderConfig: ProviderConfig{
			BaseURL: primary.URL,
			Model:   "primary-model",
		},
		Fallback: &ProviderConfig{
			BaseURL: fallback.URL,
			Model:   "backup-model",
		},
	}

	var phases []string
	res, err := Generate(context.Background(), http.DefaultClient, cfg, GenerateRequest{
		Diff:           "diff --git a/a.go b/a.go",
		Language:       LangZH,
		RecentSubjects: []string{"feat: prior commit"},
	}, func(p string) { phases = append(phases, p) })
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	if !res.UsedFallback || res.Model != "backup-model" || res.Subject != "修复状态栏对齐" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(phases) == 0 {
		t.Fatalf("expected fallback phase notification")
	}
}
