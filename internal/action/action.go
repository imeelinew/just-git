package action

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/imeelinew/ship/internal/gitx"
	"github.com/imeelinew/ship/internal/llm"
	"github.com/imeelinew/ship/internal/prefs"
)

type Options struct {
	Dir         string
	Action      string // "commit" or "push"
	Language    string
	SetUpstream bool
	Stdin       io.Reader
	HTTPClient  *http.Client
	OnPhase     func(string)
}

type Outcome struct {
	Branch       string
	Upstream     string
	Hash         string
	Subject      string
	Model        string
	Language     string
	Committed    bool
	Pushed       bool
	UsedFallback bool
	Output       string
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func Run(ctx context.Context, opts Options) (Outcome, error) {
	root, err := gitx.RepoRoot(ctx, opts.Dir)
	if err != nil {
		return Outcome{}, err
	}

	var (
		out Outcome
		buf syncBuffer
	)
	emit := func(phase string) {
		if opts.OnPhase != nil {
			opts.OnPhase(phase)
		}
	}

	if snap, err := gitx.Status(ctx, root); err == nil {
		out.Branch = snap.Branch
		out.Upstream = snap.Upstream
	}

	emit("Staging changes…")
	if err := gitx.StageAll(ctx, root, opts.Stdin, &buf, &buf); err != nil {
		out.Output = buf.String()
		return out, err
	}

	hasStaged, err := gitx.HasStagedChanges(ctx, root)
	if err != nil {
		out.Output = buf.String()
		return out, err
	}

	if !hasStaged {
		if opts.Action == "push" {
			emit("Pushing to remote…")
			upstream, err := gitx.Push(ctx, root, opts.SetUpstream, opts.Stdin, &buf, &buf)
			out.Output = buf.String()
			if err != nil {
				return out, err
			}
			out.Pushed = true
			out.Upstream = upstream
			if head, err := gitx.HeadCommit(ctx, root); err == nil {
				out.Hash = head.Hash
				out.Subject = head.Subject
			}
			return out, nil
		}
		out.Output = buf.String()
		return out, errors.New("nothing to commit (working tree clean)")
	}

	diff, err := gitx.StagedDiff(ctx, root, &buf)
	if err != nil {
		out.Output = buf.String()
		return out, err
	}
	cfg, err := llm.LoadConfig(true)
	if err != nil {
		out.Output = buf.String()
		return out, err
	}

	lang := resolveLanguage(root, opts.Language, cfg)
	var subjects []string
	if lang == llm.LangAuto {
		recent, _ := gitx.RecentCommits(ctx, root, 8)
		subjects = make([]string, 0, len(recent))
		for _, c := range recent {
			subjects = append(subjects, c.Subject)
		}
	}

	emit("Generating commit message…")
	genRes, err := llm.Generate(ctx, opts.HTTPClient, cfg, llm.GenerateRequest{
		Diff:           diff,
		Language:       lang,
		RecentSubjects: subjects,
	}, emit)
	if err != nil {
		out.Output = buf.String()
		return out, err
	}
	out.Model = genRes.Model
	out.Language = genRes.Language
	out.UsedFallback = genRes.UsedFallback

	emit("Committing changes…")
	ci, err := gitx.Commit(ctx, root, genRes.Subject, opts.Stdin, &buf, &buf)
	if err != nil {
		out.Output = buf.String()
		return out, err
	}
	out.Committed = true
	out.Hash = ci.Hash
	out.Subject = ci.Subject

	if opts.Action == "push" {
		emit("Pushing to remote…")
		upstream, err := gitx.Push(ctx, root, opts.SetUpstream, opts.Stdin, &buf, &buf)
		if err != nil {
			out.Output = buf.String()
			return out, err
		}
		out.Pushed = true
		out.Upstream = upstream
	}

	out.Output = buf.String()
	return out, nil
}

func resolveLanguage(root, explicit string, cfg llm.Config) string {
	if strings.TrimSpace(explicit) != "" {
		return llm.NormalizeLanguage(explicit)
	}
	if saved := strings.TrimSpace(prefs.GetLanguage(root)); saved != "" {
		return llm.NormalizeLanguage(saved)
	}
	if strings.TrimSpace(cfg.CommitLanguage) != "" {
		return llm.NormalizeLanguage(cfg.CommitLanguage)
	}
	return llm.LangAuto
}
