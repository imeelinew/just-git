package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

const statusSGR = `\x1b\[[0-9;]*m`

var (
	shortStatusPrefix = regexp.MustCompile(`^(?:(?:` + statusSGR + `)*[ A-Za-z?!]){2}(?:` + statusSGR + `)* `)
	shortStatusColor  = regexp.MustCompile(`(` + statusSGR + `)[A-Za-z?!]{1,2}` + statusSGR + `$`)
	aheadPattern      = regexp.MustCompile(`ahead (\d+)`)
	behindPattern     = regexp.MustCompile(`behind (\d+)`)

	ErrNoUpstream = errors.New("no configured push destination: pass -u or set an upstream branch")
)

type FileEntry struct {
	Raw     string
	Colored string
	Code    string
	Path    string
}

type StatusSnapshot struct {
	Branch       string
	Upstream     string
	UpstreamGone bool
	Ahead        int
	Behind       int
	Files        []FileEntry
}

type CommitInfo struct {
	Hash    string
	Subject string
	RelTime string
}

// Run executes git with core.quotePath=false so UTF-8 filenames stay readable.
func Run(ctx context.Context, dir string, stdin io.Reader, stdout, stderr io.Writer, args ...string) error {
	fullArgs := append([]string{"-c", "core.quotePath=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Dir = dir
	cmd.Stdin = stdin
	if stdin == nil {
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

// RepoRoot returns the canonical top-level directory of the enclosing git repository.
func RepoRoot(ctx context.Context, dir string) (string, error) {
	var out, errBuf bytes.Buffer
	if err := Run(ctx, dir, nil, &out, &errBuf, "rev-parse", "--show-toplevel"); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	root := strings.TrimSpace(out.String())
	if root == "" {
		return "", errors.New("not a git repository")
	}
	return CanonicalPath(root), nil
}

// GitDir returns the absolute path to the repository's .git directory.
func GitDir(ctx context.Context, dir string) (string, error) {
	var out, errBuf bytes.Buffer
	if err := Run(ctx, dir, nil, &out, &errBuf, "rev-parse", "--git-dir"); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	gd := strings.TrimSpace(out.String())
	if !filepath.IsAbs(gd) {
		base := dir
		if base == "" {
			base, _ = os.Getwd()
		}
		gd = filepath.Join(base, gd)
	}
	return CanonicalPath(gd), nil
}

func CanonicalPath(p string) string {
	cleaned := filepath.Clean(p)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return resolved
	}
	return cleaned
}

// Status reads branch, upstream, ahead/behind, and working tree files.
func Status(ctx context.Context, dir string) (StatusSnapshot, error) {
	var out, errBuf bytes.Buffer
	err := Run(ctx, dir, nil, &out, &errBuf,
		"--no-optional-locks", "-c", "color.status=always",
		"status", "--short", "--branch", "--no-show-stash", "--untracked-files=all")
	if err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg != "" {
			return StatusSnapshot{}, errors.New(msg)
		}
		return StatusSnapshot{}, err
	}

	snap := StatusSnapshot{Files: []FileEntry{}}
	raw := strings.TrimSuffix(out.String(), "\n")
	if raw == "" {
		return snap, nil
	}
	lines := strings.Split(raw, "\n")
	if len(lines) > 0 && strings.HasPrefix(ansi.Strip(lines[0]), "## ") {
		parseBranchHeader(ansi.Strip(lines[0]), &snap)
		lines = lines[1:]
	}
	for _, line := range lines {
		if strings.TrimSpace(ansi.Strip(line)) == "" {
			continue
		}
		snap.Files = append(snap.Files, parseFileLine(line))
	}
	return snap, nil
}

func parseBranchHeader(header string, s *StatusSnapshot) {
	body := strings.TrimSpace(strings.TrimPrefix(header, "## "))
	switch {
	case strings.HasPrefix(body, "No commits yet on "):
		s.Branch = strings.TrimPrefix(body, "No commits yet on ")
		return
	case strings.HasPrefix(body, "Initial commit on "):
		s.Branch = strings.TrimPrefix(body, "Initial commit on ")
		return
	case strings.HasPrefix(body, "HEAD (no branch)"):
		s.Branch = "HEAD (detached)"
		return
	}
	branchPart, rest, hasUpstream := strings.Cut(body, "...")
	s.Branch = strings.TrimSpace(branchPart)
	if !hasUpstream {
		return
	}
	upstreamPart, bracketPart, hasBrackets := strings.Cut(rest, " [")
	s.Upstream = strings.TrimSpace(upstreamPart)
	if !hasBrackets {
		return
	}
	bracketPart = strings.TrimSuffix(bracketPart, "]")
	if strings.Contains(bracketPart, "gone") {
		s.UpstreamGone = true
	}
	if m := aheadPattern.FindStringSubmatch(bracketPart); m != nil {
		s.Ahead, _ = strconv.Atoi(m[1])
	}
	if m := behindPattern.FindStringSubmatch(bracketPart); m != nil {
		s.Behind, _ = strconv.Atoi(m[1])
	}
}

func parseFileLine(line string) FileEntry {
	plain := cleanText(line)
	entry := FileEntry{
		Raw:     line,
		Colored: colorStatusFilename(line),
	}
	if len(plain) >= 3 {
		entry.Code = plain[:2]
		entry.Path = strings.TrimSpace(plain[3:])
	} else {
		entry.Path = strings.TrimSpace(plain)
	}
	return entry
}

func colorStatusFilename(line string) string {
	end := shortStatusPrefix.FindStringIndex(line)
	if end == nil {
		return cleanText(line)
	}
	prefix, name := line[:end[1]], cleanText(line[end[1]:])
	if color := shortStatusColor.FindStringSubmatch(strings.TrimRight(prefix, " ")); color != nil {
		name = color[1] + name + "\x1b[m"
	}
	return prefix + name
}

func cleanText(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case r != '\n' && unicode.IsControl(r):
			return -1
		default:
			return r
		}
	}, ansi.Strip(s))
}

// RecentCommits returns up to limit recent commits. Empty slice on an unborn branch.
func RecentCommits(ctx context.Context, dir string, limit int) ([]CommitInfo, error) {
	if limit <= 0 {
		limit = 8
	}
	var out, errBuf bytes.Buffer
	err := Run(ctx, dir, nil, &out, &errBuf,
		"--no-optional-locks", "log", "-n", strconv.Itoa(limit),
		"--format=%h%x1f%s%x1f%cr")
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 128 {
			return []CommitInfo{}, nil
		}
		return nil, err
	}
	raw := strings.TrimSpace(out.String())
	if raw == "" {
		return []CommitInfo{}, nil
	}
	lines := strings.Split(raw, "\n")
	commits := make([]CommitInfo, 0, len(lines))
	for _, line := range lines {
		parts := strings.SplitN(line, "\x1f", 3)
		if len(parts) < 2 {
			continue
		}
		ci := CommitInfo{
			Hash:    strings.TrimSpace(parts[0]),
			Subject: strings.TrimSpace(parts[1]),
		}
		if len(parts) == 3 {
			ci.RelTime = strings.TrimSpace(parts[2])
		}
		commits = append(commits, ci)
	}
	return commits, nil
}

func HeadCommit(ctx context.Context, dir string) (CommitInfo, error) {
	commits, err := RecentCommits(ctx, dir, 1)
	if err != nil || len(commits) == 0 {
		return CommitInfo{}, err
	}
	return commits[0], nil
}

func StageAll(ctx context.Context, dir string, stdin io.Reader, stdout, stderr io.Writer) error {
	return Run(ctx, dir, stdin, stdout, stderr, "add", "-A")
}

func HasStagedChanges(ctx context.Context, dir string) (bool, error) {
	err := Run(ctx, dir, nil, io.Discard, io.Discard, "--no-optional-locks", "diff", "--cached", "--quiet")
	if err == nil {
		return false, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return true, nil
	}
	return false, err
}

func Commit(ctx context.Context, dir, message string, stdin io.Reader, stdout, stderr io.Writer) (CommitInfo, error) {
	msg := strings.TrimSpace(message)
	if msg == "" {
		return CommitInfo{}, errors.New("commit message cannot be empty")
	}
	if err := Run(ctx, dir, stdin, stdout, stderr, "commit", "-m", msg); err != nil {
		return CommitInfo{}, err
	}
	head, err := HeadCommit(ctx, dir)
	if err != nil {
		return CommitInfo{Subject: msg}, nil
	}
	return head, nil
}

func Upstream(ctx context.Context, dir string) (string, error) {
	var out bytes.Buffer
	err := Run(ctx, dir, nil, &out, io.Discard, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

func Push(ctx context.Context, dir string, setUpstream bool, stdin io.Reader, stdout, stderr io.Writer) (string, error) {
	up, err := Upstream(ctx, dir)
	if err != nil {
		return "", err
	}
	if up != "" {
		if err := Run(ctx, dir, stdin, stdout, stderr, "-c", "push.autoSetupRemote=false", "push"); err != nil {
			return "", err
		}
		return up, nil
	}
	if !setUpstream {
		fmt.Fprintln(stderr, ErrNoUpstream.Error())
		return "", ErrNoUpstream
	}
	remote, err := defaultRemote(ctx, dir)
	if err != nil {
		return "", err
	}
	branch, err := currentBranch(ctx, dir)
	if err != nil {
		return "", err
	}
	if err := Run(ctx, dir, stdin, stdout, stderr, "push", "-u", remote, branch); err != nil {
		return "", err
	}
	return remote + "/" + branch, nil
}

func defaultRemote(ctx context.Context, dir string) (string, error) {
	var out bytes.Buffer
	if err := Run(ctx, dir, nil, &out, io.Discard, "remote"); err != nil {
		return "", err
	}
	remotes := strings.Fields(out.String())
	if len(remotes) == 0 {
		return "", errors.New("no git remote configured")
	}
	for _, r := range remotes {
		if r == "origin" {
			return "origin", nil
		}
	}
	return remotes[0], nil
}

func currentBranch(ctx context.Context, dir string) (string, error) {
	var out bytes.Buffer
	if err := Run(ctx, dir, nil, &out, io.Discard, "rev-parse", "--abbrev-ref", "HEAD"); err != nil {
		return "", err
	}
	branch := strings.TrimSpace(out.String())
	if branch == "" || branch == "HEAD" {
		return "", errors.New("cannot push detached HEAD without an upstream")
	}
	return branch, nil
}
