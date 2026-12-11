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

func TestBuildPromptRespectsExplicitLanguageWithoutHistoryPollution(t *testing.T) {
	history := []string{"修复侧栏滚动边界", "重构 TUI 界面"}

	pAuto := BuildPrompt(LangAuto, history)
	if !strings.Contains(pAuto, "Recent repository commits") || !strings.Contains(pAuto, "修复侧栏滚动边界") {
		t.Fatalf("expected history in auto prompt, got:\n%s", pAuto)
	}

	pEN := BuildPrompt(LangEN, history)
	if !strings.Contains(pEN, "strictly in English") {
		t.Fatalf("expected strict English directive, got:\n%s", pEN)
	}
	if strings.Contains(pEN, "修复侧栏滚动边界") || strings.Contains(pEN, "Recent repository commits") {
		t.Fatalf("explicit English prompt must NOT include Chinese history examples, got:\n%s", pEN)
	}

	pZH := BuildPrompt(LangZH, []string{"Add feature"})
	if !strings.Contains(pZH, "strictly in 简体中文") || strings.Contains(pZH, "Add feature") {
		t.Fatalf("explicit Chinese prompt must NOT include English history examples, got:\n%s", pZH)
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
		if !strings.Contains(body.Messages[0]["content"], "strictly in 简体中文") {
			t.Errorf("expected explicit Chinese directive in prompt, got %q", body.Messages[0]["content"])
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
