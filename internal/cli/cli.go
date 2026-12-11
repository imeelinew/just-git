package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/imeelinew/ship/internal/action"
	"github.com/imeelinew/ship/internal/gitx"
	"github.com/imeelinew/ship/internal/llm"
	"github.com/imeelinew/ship/internal/prefs"
	"github.com/imeelinew/ship/internal/tui"
)

const Version = "0.3.0"

const usage = `ship — Live Git commit & push panel

Usage:
  ship                              Open the live Git panel (default)
  ship commit [--lang=...]          Generate a message and commit all changes
  ship push [--lang=...] [-u]       Generate a message, commit all changes, and push
  ship lang [auto|简体中文|English] Show or set this repository's commit language
  ship version                      Print version

Config: ~/.ship/config.json
Env:    SHIP_HOME, SHIP_BASE_URL, SHIP_API_KEY, SHIP_MODEL, SHIP_COMMIT_LANGUAGE
`

func Run(ctx context.Context, dir string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "tui" {
		root, err := gitx.RepoRoot(ctx, dir)
		if err != nil {
			return err
		}
		return tui.Run(ctx, root, stdout)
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
	case "commit":
		return cmdAction(ctx, dir, "commit", rest, stdin, stdout, stderr)
	case "push":
		return cmdAction(ctx, dir, "push", rest, stdin, stdout, stderr)
	case "lang":
		return cmdLang(ctx, dir, rest, stdout)
	default:
		return fmt.Errorf("unknown command %q\n\n%s", cmd, strings.TrimSpace(usage))
	}
}

func cmdAction(ctx context.Context, dir, kind string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	var (
		lang        string
		setUpstream bool
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--lang" && i+1 < len(args):
			i++
			lang = args[i]
		case strings.HasPrefix(arg, "--lang="):
			lang = strings.TrimPrefix(arg, "--lang=")
		case arg == "-u" || arg == "--set-upstream":
			setUpstream = true
		case arg == "-h" || arg == "--help":
			fmt.Fprintf(stdout, "Usage: ship %s [--lang=auto|简体中文|English] [-u]\n", kind)
			return nil
		default:
			return fmt.Errorf("unknown flag %q", arg)
		}
	}

	out, err := action.Run(ctx, action.Options{
		Dir:         dir,
		Action:      kind,
		Language:    lang,
		SetUpstream: setUpstream,
		Stdin:       stdin,
		OnPhase: func(phase string) {
			fmt.Fprintln(stdout, phase)
		},
	})
	if err != nil {
		if strings.TrimSpace(out.Output) != "" {
			fmt.Fprintln(stderr, strings.TrimSpace(out.Output))
		}
		return err
	}
	if strings.TrimSpace(out.Output) != "" {
		fmt.Fprintln(stdout, strings.TrimSpace(out.Output))
	}
	return nil
}

func cmdLang(ctx context.Context, dir string, args []string, stdout io.Writer) error {
	root, err := gitx.RepoRoot(ctx, dir)
	if err != nil {
		return err
	}
	cfg, _ := llm.LoadConfig(false)
	avail := llm.AvailableLanguages(cfg)

	if len(args) == 0 {
		cur := prefs.GetLanguage(root)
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
	if err := prefs.SetLanguage(root, next); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "language -> %s (%s)\n", llm.LanguageLabel(next), next)
	return nil
}
