package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/imeelinew/ship/internal/gitx"
	"github.com/imeelinew/ship/internal/llm"
	"github.com/imeelinew/ship/internal/state"
)

type Options struct {
	Dir          string
	Action       string // "commit" or "push"
	Actor        string // "agent" or "manual"
	Message      string // If set, skips LLM generation completely
	Paths        []string
	StagedOnly   bool
	Amend        bool
	AllowSecrets bool
	SetUpstream  bool
	Language     string
	Stdin        io.Reader
	HTTPClient   *http.Client
	OnPhase      func(string)
}

type Outcome struct {
	RepoRoot     string
	RepoName     string
	Branch       string
	Upstream     string
	Actor        string
	Action       string
	Hash         string
	Subject      string
	Model        string
	Language     string
	Committed    bool
	Amended      bool
	Pushed       bool
	UsedFallback bool
	AheadAfter   int
	DirtyAfter   int
	Output       string
	Event        state.ActionEvent
}

// DiagnosticError carries real git/hook stderr output alongside the underlying exit error
// so MCP, CLI, and TUI all surface actionable diagnostics instead of bare "exit status 1".
type DiagnosticError struct {
	Err    error
	Output string
}

func (e *DiagnosticError) Error() string {
	if strings.TrimSpace(e.Output) != "" {
		return strings.TrimSpace(e.Output)
	}
	return e.Err.Error()
}

func (e *DiagnosticError) Unwrap() error { return e.Err }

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

// Run executes commit or push, updating the shared state store at every phase so any open TUI
// reflects both agent and manual activity in real time.
func Run(ctx context.Context, st *state.Store, opts Options) (Outcome, error) {
	action := opts.Action
	if action != "commit" && action != "push" {
		return Outcome{}, fmt.Errorf("unsupported action %q", action)
	}
	actor := opts.Actor
	if actor == "" {
		if strings.TrimSpace(opts.Message) != "" || opts.Amend {
			actor = state.ActorAgent
		} else {
			actor = state.ActorManual
		}
	}

	root, err := gitx.RepoRoot(ctx, opts.Dir)
	if err != nil {
		return Outcome{}, err
	}

	opID := fmt.Sprintf("%d", time.Now().UnixNano())
	out := Outcome{
		RepoRoot: root,
		RepoName: filepath.Base(root),
		Actor:    actor,
		Action:   action,
	}

	if snap, err := gitx.Status(ctx, root); err == nil {
		out.Branch = snap.Branch
		out.Upstream = snap.Upstream
	}

	emit := func(phase string) {
		if opts.OnPhase != nil {
			opts.OnPhase(phase)
		}
		if st != nil {
			_ = st.UpdatePhase(root, opID, phase)
		}
	}

	if st != nil {
		_ = st.StartOp(root, state.ActiveOp{
			ID:        opID,
			Actor:     actor,
			Action:    action,
			Phase:     "Staging changes…",
			StartedAt: time.Now(),
		})
	}

	var buf syncBuffer
	runErr := executePipeline(ctx, st, root, opts, &out, &buf, emit)
	out.Output = buf.String()

	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) && strings.TrimSpace(out.Output) != "" {
			runErr = &DiagnosticError{Err: runErr, Output: strings.TrimSpace(out.Output)}
		}
	}

	if snap, err := gitx.Status(ctx, root); err == nil {
		if snap.Branch != "" {
			out.Branch = snap.Branch
		}
		if snap.Upstream != "" {
			out.Upstream = snap.Upstream
		}
		out.AheadAfter = snap.Ahead
		out.DirtyAfter = len(snap.Files)
	}

	ev := state.ActionEvent{
		ID:           opID,
		Actor:        actor,
		Action:       action,
		Branch:       out.Branch,
		Upstream:     out.Upstream,
		Hash:         out.Hash,
		Subject:      out.Subject,
		Model:        out.Model,
		Language:     out.Language,
		Committed:    out.Committed,
		Amended:      out.Amended,
		Pushed:       out.Pushed,
		UsedFallback: out.UsedFallback,
		Failed:       runErr != nil,
		Output:       strings.TrimSpace(out.Output),
		FinishedAt:   time.Now(),
	}
	if runErr != nil {
		ev.Error = strings.TrimSpace(runErr.Error())
	}
	out.Event = ev

	if st != nil {
		_ = st.FinishOp(root, opID, ev)
	}
	return out, runErr
}

func executePipeline(
	ctx context.Context,
	st *state.Store,
	root string,
	opts Options,
	out *Outcome,
	buf *syncBuffer,
	emit func(string),
) error {
	emit("Staging changes…")
	if err := gitx.Stage(ctx, root, opts.Paths, opts.StagedOnly, opts.Stdin, buf, buf); err != nil {
		return err
	}

	hasStaged, err := gitx.HasStagedChanges(ctx, root)
	if err != nil {
		return err
	}

	if hasStaged && !opts.AllowSecrets {
		blocked, err := gitx.CheckStagedSafety(ctx, root, gitx.DefaultMaxFileBytes)
		if err != nil {
			return err
		}
		if len(blocked) > 0 {
			if !opts.StagedOnly {
				paths := make([]string, len(blocked))
				for i, b := range blocked {
					paths[i] = b.Path
				}
				_ = gitx.Unstage(ctx, root, paths)
			}
			var msg strings.Builder
			msg.WriteString("blocked commit — sensitive or oversized files detected:\n")
			for _, b := range blocked {
				fmt.Fprintf(&msg, "  - %s (%s)\n", b.Path, b.Reason)
			}
			msg.WriteString("pass --allow-secrets (or --force) to override")
			return errors.New(msg.String())
		}
	}

	message := strings.TrimSpace(opts.Message)

	if opts.Amend {
		if !hasStaged && message == "" {
			return errors.New("nothing to amend (no staged changes and no -m message)")
		}
		emit("Amending commit…")
		ci, err := gitx.Commit(ctx, root, message, true, opts.Stdin, buf, buf)
		if err != nil {
			return err
		}
		out.Committed = true
		out.Amended = true
		out.Hash = ci.Hash
		out.Subject = ci.Subject
		if opts.Action == "push" {
			emit("Pushing to remote…")
			upstream, err := gitx.Push(ctx, root, opts.SetUpstream, opts.Stdin, buf, buf)
			if err != nil {
				return err
			}
			out.Pushed = true
			out.Upstream = upstream
		}
		return nil
	}

	if !hasStaged {
		if opts.Action == "push" {
			emit("Pushing to remote…")
			upstream, err := gitx.Push(ctx, root, opts.SetUpstream, opts.Stdin, buf, buf)
			if err != nil {
				return err
			}
			out.Pushed = true
			out.Upstream = upstream
			if head, err := gitx.HeadCommit(ctx, root); err == nil {
				out.Hash = head.Hash
				out.Subject = head.Subject
			}
			return nil
		}
		return errors.New("nothing to commit (working tree clean)")
	}

	if message == "" {
		diff, err := gitx.StagedDiff(ctx, root, buf)
		if err != nil {
			return err
		}
		if strings.TrimSpace(diff) == "" {
			return errors.New("nothing staged to commit")
		}
		cfg, err := llm.LoadConfig(true)
		if err != nil {
			return err
		}
		lang := resolveLanguage(st, root, opts.Language, cfg)
		recent, _ := gitx.RecentCommits(ctx, root, 8)
		subjects := make([]string, 0, len(recent))
		for _, c := range recent {
			subjects = append(subjects, c.Subject)
		}

		emit("Generating commit message…")
		genRes, err := llm.Generate(ctx, opts.HTTPClient, cfg, llm.GenerateRequest{
			Diff:           diff,
			Language:       lang,
			RecentSubjects: subjects,
		}, emit)
		if err != nil {
			return err
		}
		message = genRes.Subject
		out.Model = genRes.Model
		out.Language = genRes.Language
		out.UsedFallback = genRes.UsedFallback
	}

	emit("Committing changes…")
	ci, err := gitx.Commit(ctx, root, message, false, opts.Stdin, buf, buf)
	if err != nil {
		return err
	}
	out.Committed = true
	out.Hash = ci.Hash
	out.Subject = ci.Subject

	if opts.Action == "push" {
		emit("Pushing to remote…")
		upstream, err := gitx.Push(ctx, root, opts.SetUpstream, opts.Stdin, buf, buf)
		if err != nil {
			return err
		}
		out.Pushed = true
		out.Upstream = upstream
	}
	return nil
}

func resolveLanguage(st *state.Store, root, explicit string, cfg llm.Config) string {
	if strings.TrimSpace(explicit) != "" {
		return llm.NormalizeLanguage(explicit)
	}
	if st != nil {
		if snap, err := st.RepoSnapshot(root); err == nil && strings.TrimSpace(snap.Language) != "" {
			return llm.NormalizeLanguage(snap.Language)
		}
	}
	if strings.TrimSpace(cfg.CommitLanguage) != "" {
		return llm.NormalizeLanguage(cfg.CommitLanguage)
	}
	return llm.LangAuto
}

// OneLine returns a compact single-line summary for low-friction agent/CLI output.
func (o Outcome) OneLine() string {
	prefix := fmt.Sprintf("[%s/%s]", o.RepoName, o.Branch)
	var tail []string
	if o.AheadAfter > 0 {
		tail = append(tail, fmt.Sprintf("↑%d ahead", o.AheadAfter))
	}
	if o.DirtyAfter > 0 {
		tail = append(tail, fmt.Sprintf("%d dirty", o.DirtyAfter))
	} else {
		tail = append(tail, "clean")
	}
	suffix := strings.Join(tail, " · ")

	subject := ""
	if o.Subject != "" {
		subject = fmt.Sprintf(" %q", o.Subject)
	}
	hash := ""
	if o.Hash != "" {
		hash = " " + o.Hash
	}

	switch {
	case o.Pushed:
		target := ""
		if o.Upstream != "" {
			target = " -> " + o.Upstream
		}
		return fmt.Sprintf("%s pushed%s%s%s · %s", prefix, hash, target, subject, suffix)
	case o.Amended:
		return fmt.Sprintf("%s amended%s%s · %s", prefix, hash, subject, suffix)
	case o.Committed:
		return fmt.Sprintf("%s committed%s%s · %s", prefix, hash, subject, suffix)
	default:
		return fmt.Sprintf("%s done · %s", prefix, suffix)
	}
}
