package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/imeelinew/ship/internal/gitx"
	"github.com/imeelinew/ship/internal/llm"
	"github.com/imeelinew/ship/internal/mcp"
	"github.com/imeelinew/ship/internal/ops"
	"github.com/imeelinew/ship/internal/rex"
	"github.com/imeelinew/ship/internal/skill"
	"github.com/imeelinew/ship/internal/state"
	"github.com/imeelinew/ship/internal/tui"
)

const Version = "0.2.0"

const usage = `ship — Agent-native Git commit & push HUD

Usage:
  ship                                                     Open live interactive TUI
  ship open [--split right|below] [--ratio 30]             Open TUI in Rex (auto-stacks below pace)
  ship status [--limit 8] [--json]                         Branch, dirty files, and recent commits
  ship diff [--stat] [--staged] [paths...]                 Budget-capped diff or --stat overview
  ship commit [-m "msg"] [-b "body"] [--amend] [--staged] [--allow-secrets] [--lang=...] [-v] [paths...]
  ship push [-m "msg"] [-b "body"] [-u] [--amend] [--staged] [--allow-secrets] [--lang=...] [-v] [paths...]
  ship lang [auto|简体中文|English|...]                     Show or set repo manual commit language
  ship mcp                                                 Start stdio MCP server
  ship install-skill [dir]                                 Install global agent SKILL.md
  ship version                                             Print version

Config: ~/.ship/config.json   State: ~/.ship/state.json
Env:    SHIP_HOME, SHIP_BASE_URL, SHIP_API_KEY, SHIP_MODEL, SHIP_COMMIT_LANGUAGE
`

func Run(ctx context.Context, dir string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "tui" {
		root, err := gitx.RepoRoot(ctx, dir)
		if err != nil {
			return err
		}
		st, err := state.OpenDefault()
		if err != nil {
			return err
		}
		return tui.Run(ctx, st, root, stdout)
	}

	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return nil
	case "version", "-v", "--version":
		fmt.Fprintf(stdout, "ship %s\n", Version)
		return nil
	case "open":
		return cmdOpen(rest, stdout)
	case "status", "st":
		return cmdStatus(ctx, dir, rest, stdout)
	case "diff":
		return cmdDiff(ctx, dir, rest, stdout, stderr)
	case "commit", "c":
		return cmdCommitOrPush(ctx, dir, "commit", rest, stdin, stdout, stderr)
	case "push", "p":
		return cmdCommitOrPush(ctx, dir, "push", rest, stdin, stdout, stderr)
	case "lang":
		return cmdLang(ctx, dir, rest, stdout)
	case "mcp":
		st, err := state.OpenDefault()
		if err != nil {
			return err
		}
		return mcp.ServeStdio(ctx, st, stdin, stdout)
	case "install-skill":
		target := ""
		if len(rest) > 0 {
			target = rest[0]
		}
		path, err := skill.Install(target)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "installed skill: %s\n", path)
		return nil
	default:
		return fmt.Errorf("unknown command %q\n\n%s", cmd, strings.TrimSpace(usage))
	}
}

func cmdOpen(args []string, stdout io.Writer) error {
	opts := rex.OpenOptions{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--focus":
			opts.Focus = true
		case arg == "--split" && i+1 < len(args):
			i++
			opts.Direction = args[i]
		case strings.HasPrefix(arg, "--split="):
			opts.Direction = strings.TrimPrefix(arg, "--split=")
		case arg == "--ratio" && i+1 < len(args):
			i++
			v, err := strconv.Atoi(args[i])
			if err != nil {
				return fmt.Errorf("invalid --ratio %q", args[i])
			}
			opts.Ratio = v
		case strings.HasPrefix(arg, "--ratio="):
			v, err := strconv.Atoi(strings.TrimPrefix(arg, "--ratio="))
			if err != nil {
				return fmt.Errorf("invalid --ratio %q", arg)
			}
			opts.Ratio = v
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, "Usage: ship open [--split right|left|above|below] [--ratio 15..80] [--focus]")
			return nil
		default:
			return fmt.Errorf("unknown flag %q", arg)
		}
	}
	res, err := rex.OpenPane(opts)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, res.Message)
	return nil
}

func cmdStatus(ctx context.Context, dir string, args []string, stdout io.Writer) error {
	limit := 8
	asJSON := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			asJSON = true
		case (arg == "--limit" || arg == "-n") && i+1 < len(args):
			i++
			v, err := strconv.Atoi(args[i])
			if err != nil || v <= 0 {
				return fmt.Errorf("invalid limit %q", args[i])
			}
			limit = v
		case strings.HasPrefix(arg, "--limit="):
			v, err := strconv.Atoi(strings.TrimPrefix(arg, "--limit="))
			if err != nil || v <= 0 {
				return fmt.Errorf("invalid limit %q", arg)
			}
			limit = v
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, "Usage: ship status [--limit 8] [--json]")
			return nil
		default:
			return fmt.Errorf("unknown flag %q", arg)
		}
	}

	rc, err := gitx.Inspect(ctx, dir, limit)
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rc)
	}
	fmt.Fprintln(stdout, rc.FormatStatusCompact())
	return nil
}

func cmdDiff(ctx context.Context, dir string, args []string, stdout, stderr io.Writer) error {
	staged := false
	statOnly := false
	var paths []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--staged" || arg == "--cached":
			staged = true
		case arg == "--stat":
			statOnly = true
		case arg == "--":
			paths = append(paths, args[i+1:]...)
			i = len(args)
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, "Usage: ship diff [--stat] [--staged] [paths...]")
			return nil
		case strings.HasPrefix(arg, "-"):
			return fmt.Errorf("unknown flag %q", arg)
		default:
			paths = append(paths, arg)
		}
	}
	root, err := gitx.RepoRoot(ctx, dir)
	if err != nil {
		return err
	}
	var errBuf bytes.Buffer
	var diff string
	if statOnly {
		diff, err = gitx.DiffStat(ctx, root, staged, paths, &errBuf)
	} else {
		diff, err = gitx.Diff(ctx, root, staged, paths, &errBuf)
	}
	if err != nil {
		if msg := strings.TrimSpace(errBuf.String()); msg != "" {
			fmt.Fprintln(stderr, msg)
		}
		return err
	}
	if diff != "" {
		fmt.Fprint(stdout, diff)
		if !strings.HasSuffix(diff, "\n") {
			fmt.Fprintln(stdout)
		}
	}
	return nil
}

func cmdCommitOrPush(ctx context.Context, dir, action string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	var (
		messages     []string
		body         string
		paths        []string
		stagedOnly   bool
		amend        bool
		allowSecrets bool
		setUpstream  bool
		verbose      bool
		lang         string
		actor        string
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case (arg == "-m" || arg == "--message") && i+1 < len(args):
			i++
			messages = append(messages, args[i])
		case strings.HasPrefix(arg, "-m="):
			messages = append(messages, strings.TrimPrefix(arg, "-m="))
		case strings.HasPrefix(arg, "--message="):
			messages = append(messages, strings.TrimPrefix(arg, "--message="))
		case (arg == "-b" || arg == "--body") && i+1 < len(args):
			i++
			body = args[i]
		case strings.HasPrefix(arg, "-b="):
			body = strings.TrimPrefix(arg, "-b=")
		case strings.HasPrefix(arg, "--body="):
			body = strings.TrimPrefix(arg, "--body=")
		case arg == "--amend":
			amend = true
		case arg == "--allow-secrets" || arg == "--force":
			allowSecrets = true
		case arg == "--staged" || arg == "--cached":
			stagedOnly = true
		case arg == "-u" || arg == "--set-upstream":
			setUpstream = true
		case arg == "-v" || arg == "--verbose":
			verbose = true
		case arg == "--lang" && i+1 < len(args):
			i++
			lang = args[i]
		case strings.HasPrefix(arg, "--lang="):
			lang = strings.TrimPrefix(arg, "--lang=")
		case arg == "--agent":
			actor = state.ActorAgent
		case arg == "--manual":
			actor = state.ActorManual
		case arg == "--":
			paths = append(paths, args[i+1:]...)
			i = len(args)
		case arg == "-h" || arg == "--help":
			fmt.Fprintf(stdout, "Usage: ship %s [-m \"subject\"] [-b \"body\"] [--amend] [-u] [--staged] [--allow-secrets] [--lang=...] [-v] [paths...]\n", action)
			return nil
		case strings.HasPrefix(arg, "-"):
			return fmt.Errorf("unknown flag %q", arg)
		default:
			paths = append(paths, arg)
		}
	}

	if strings.TrimSpace(body) != "" {
		messages = append(messages, strings.TrimSpace(body))
	}

	if actor == "" {
		if envActor := strings.TrimSpace(os.Getenv("SHIP_ACTOR")); envActor == state.ActorAgent || envActor == state.ActorManual {
			actor = envActor
		} else if len(messages) > 0 || amend {
			actor = state.ActorAgent
		} else {
			actor = state.ActorManual
		}
	}

	st, err := state.OpenDefault()
	if err != nil {
		return err
	}

	fullMsg := strings.Join(messages, "\n\n")
	out, err := ops.Run(ctx, st, ops.Options{
		Dir:          dir,
		Action:       action,
		Actor:        actor,
		Message:      fullMsg,
		Paths:        paths,
		StagedOnly:   stagedOnly,
		Amend:        amend,
		AllowSecrets: allowSecrets,
		SetUpstream:  setUpstream,
		Language:     lang,
		Stdin:        stdin,
	})
	if err != nil {
		if strings.TrimSpace(out.Output) != "" {
			fmt.Fprintln(stderr, strings.TrimSpace(out.Output))
		}
		return err
	}

	if verbose && strings.TrimSpace(out.Output) != "" {
		fmt.Fprintln(stdout, strings.TrimSpace(out.Output))
	}
	fmt.Fprintln(stdout, out.OneLine())
	return nil
}

func cmdLang(ctx context.Context, dir string, args []string, stdout io.Writer) error {
	root, err := gitx.RepoRoot(ctx, dir)
	if err != nil {
		return err
	}
	st, err := state.OpenDefault()
	if err != nil {
		return err
	}
	cfg, _ := llm.LoadConfig(false)
	avail := llm.AvailableLanguages(cfg)

	if len(args) == 0 {
		snap, err := st.RepoSnapshot(root)
		if err != nil {
			return err
		}
		cur := snap.Language
		if cur == "" {
			cur = cfg.CommitLanguage
		}
		if cur == "" {
			cur = llm.LangAuto
		}
		labels := make([]string, len(avail))
		for i, l := range avail {
			labels[i] = fmt.Sprintf("%s (%s)", llm.LanguageLabel(l), l)
		}
		fmt.Fprintf(stdout, "language: %s (%s)\navailable: %s\n", llm.LanguageLabel(cur), cur, strings.Join(labels, ", "))
		return nil
	}

	next := llm.NormalizeLanguage(strings.Join(args, " "))
	if err := st.SetLanguage(root, next); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "[%s] manual commit language -> %s (%s)\n", gitx.CanonicalPath(root), llm.LanguageLabel(next), next)
	return nil
}
