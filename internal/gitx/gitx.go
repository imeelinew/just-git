package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

const (
	statusSGR           = `\x1b\[[0-9;]*m`
	DefaultMaxFileBytes = 10 * 1024 * 1024 // 10 MiB
)

var (
	shortStatusPrefix = regexp.MustCompile(`^(?:(?:` + statusSGR + `)*[ A-Za-z?!]){2}(?:` + statusSGR + `)* `)
	shortStatusColor  = regexp.MustCompile(`(` + statusSGR + `)[A-Za-z?!]{1,2}` + statusSGR + `$`)
	aheadPattern      = regexp.MustCompile(`ahead (\d+)`)
	behindPattern     = regexp.MustCompile(`behind (\d+)`)

	ErrNoUpstream = errors.New("no configured push destination: pass -u or set an upstream branch")
)

type FileEntry struct {
	Raw       string `json:"-"`
	Colored   string `json:"-"`
	Code      string `json:"code"`
	Path      string `json:"path"`
	Staged    bool   `json:"staged"`
	Unstaged  bool   `json:"unstaged"`
	Untracked bool   `json:"untracked"`
}

type StatusSnapshot struct {
	Branch       string      `json:"branch"`
	Upstream     string      `json:"upstream"`
	UpstreamGone bool        `json:"upstream_gone,omitempty"`
	Ahead        int         `json:"ahead"`
	Behind       int         `json:"behind"`
	Files        []FileEntry `json:"files"`
}

type CommitInfo struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
	RelTime string `json:"rel_time,omitempty"`
}

type RepoContext struct {
	Root   string         `json:"root"`
	Name   string         `json:"name"`
	Status StatusSnapshot `json:"status"`
	Recent []CommitInfo   `json:"recent_commits"`
}

type BlockedFile struct {
	Path   string
	Reason string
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
		x, y := plain[0], plain[1]
		if entry.Code == "??" {
			entry.Untracked = true
		} else {
			entry.Staged = x != ' ' && x != '?'
			entry.Unstaged = y != ' ' && y != '?'
		}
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

// Inspect returns a full repo context snapshot in one call.
func Inspect(ctx context.Context, dir string, logLimit int) (RepoContext, error) {
	root, err := RepoRoot(ctx, dir)
	if err != nil {
		return RepoContext{}, err
	}
	st, err := Status(ctx, root)
	if err != nil {
		return RepoContext{}, err
	}
	recent, err := RecentCommits(ctx, root, logLimit)
	if err != nil {
		return RepoContext{}, err
	}
	if recent == nil {
		recent = []CommitInfo{}
	}
	return RepoContext{
		Root:   root,
		Name:   filepath.Base(root),
		Status: st,
		Recent: recent,
	}, nil
}

// Stage stages files according to paths or stagedOnly mode.
func Stage(ctx context.Context, dir string, paths []string, stagedOnly bool, stdin io.Reader, stdout, stderr io.Writer) error {
	if stagedOnly {
		return nil
	}
	if len(paths) > 0 {
		args := append([]string{"add", "--"}, paths...)
		return Run(ctx, dir, stdin, stdout, stderr, args...)
	}
	return Run(ctx, dir, stdin, stdout, stderr, "add", "-A")
}

// Unstage removes the specified paths from the git index cleanly (including unborn branches).
func Unstage(ctx context.Context, dir string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	args := append([]string{"reset", "-q", "HEAD", "--"}, paths...)
	if err := Run(ctx, dir, nil, io.Discard, io.Discard, args...); err == nil {
		return nil
	}
	rmArgs := append([]string{"rm", "--cached", "-q", "--"}, paths...)
	return Run(ctx, dir, nil, io.Discard, io.Discard, rmArgs...)
}

// CheckStagedSafety scans staged non-deleted files for common secret filenames or oversized blobs.
func CheckStagedSafety(ctx context.Context, dir string, maxBytes int64) ([]BlockedFile, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileBytes
	}
	var out bytes.Buffer
	if err := Run(ctx, dir, nil, &out, io.Discard, "--no-optional-locks", "diff", "--cached", "--name-status", "-z"); err != nil {
		return nil, err
	}
	raw := out.Bytes()
	if len(raw) == 0 {
		return nil, nil
	}

	tokens := bytes.Split(bytes.TrimSuffix(raw, []byte{0}), []byte{0})
	var blocked []BlockedFile
	for i := 0; i < len(tokens); {
		status := string(tokens[i])
		i++
		if status == "" || i >= len(tokens) {
			break
		}
		var filePath string
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			// Rename/Copy has two paths: old, new. Check destination path.
			if i+1 >= len(tokens) {
				break
			}
			filePath = string(tokens[i+1])
			i += 2
		} else {
			filePath = string(tokens[i])
			i++
		}
		if status == "D" {
			// Deleting an accidentally committed secret or large file is always allowed.
			continue
		}
		if reason := matchSensitiveFilename(filePath); reason != "" {
			blocked = append(blocked, BlockedFile{Path: filePath, Reason: reason})
			continue
		}
		if size, ok := stagedFileSize(ctx, dir, filePath); ok && size > maxBytes {
			blocked = append(blocked, BlockedFile{
				Path:   filePath,
				Reason: fmt.Sprintf("file size %.1fMB exceeds %.0fMB limit", float64(size)/(1024*1024), float64(maxBytes)/(1024*1024)),
			})
		}
	}
	return blocked, nil
}

func stagedFileSize(ctx context.Context, dir, relPath string) (int64, bool) {
	if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(relPath))); err == nil && !info.IsDir() {
		return info.Size(), true
	}
	var out bytes.Buffer
	if err := Run(ctx, dir, nil, &out, io.Discard, "--no-optional-locks", "cat-file", "-s", ":"+relPath); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(out.String()), 10, 64); err == nil {
			return n, true
		}
	}
	return 0, false
}

func matchSensitiveFilename(relPath string) string {
	base := strings.ToLower(path.Base(relPath))
	if base == "" || base == "." || base == "/" {
		return ""
	}
	// Explicit safe templates
	switch base {
	case ".env.example", ".env.sample", ".env.template", ".env.dist", ".env.defaults":
		return ""
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return "sensitive env file"
	}
	if strings.HasSuffix(base, ".pub") {
		return ""
	}
	switch base {
	case "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa",
		".npmrc", ".netrc", ".pypirc",
		"credentials.json", "secrets.json", "secrets.yaml", "secrets.yml", "master.key":
		return "sensitive credentials/key file"
	}
	if strings.HasPrefix(base, "id_rsa.") || strings.HasPrefix(base, "id_ed25519.") || strings.HasPrefix(base, "service-account") && strings.HasSuffix(base, ".json") {
		return "sensitive key/credential file"
	}
	ext := path.Ext(base)
	switch ext {
	case ".pem", ".key", ".p12", ".pfx", ".jks", ".keystore":
		return "sensitive private key/certificate (" + ext + ")"
	}
	return ""
}

// HasStagedChanges reports whether the git index has staged changes ready to commit.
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

// Commit creates or amends a git commit and returns the resulting HEAD commit info.
func Commit(ctx context.Context, dir, message string, amend bool, stdin io.Reader, stdout, stderr io.Writer) (CommitInfo, error) {
	msg := strings.TrimSpace(message)
	args := []string{"commit"}
	if amend {
		args = append(args, "--amend")
		if msg == "" {
			args = append(args, "--no-edit")
		} else {
			args = append(args, "-m", msg)
		}
	} else {
		if msg == "" {
			return CommitInfo{}, errors.New("commit message cannot be empty")
		}
		args = append(args, "-m", msg)
	}
	if err := Run(ctx, dir, stdin, stdout, stderr, args...); err != nil {
		return CommitInfo{}, err
	}
	head, err := HeadCommit(ctx, dir)
	if err != nil {
		return CommitInfo{Subject: firstLine(msg)}, nil
	}
	return head, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}

// Upstream returns the configured upstream ref (e.g. origin/main), or empty if none.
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

// Push pushes commits to the upstream remote. If no upstream is configured and setUpstream is true,
// pushes with -u to origin (or the first configured remote).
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

// FormatStatusCompact renders a concise, agent-friendly status summary including recent commit history.
func (c RepoContext) FormatStatusCompact() string {
	var b strings.Builder
	fmt.Fprintf(&b, "repo: %s  branch: %s", c.Name, c.Status.Branch)
	if c.Status.Upstream != "" {
		fmt.Fprintf(&b, " -> %s", c.Status.Upstream)
		if c.Status.UpstreamGone {
			b.WriteString(" (gone)")
		} else {
			var deltas []string
			if c.Status.Ahead > 0 {
				deltas = append(deltas, fmt.Sprintf("↑%d", c.Status.Ahead))
			}
			if c.Status.Behind > 0 {
				deltas = append(deltas, fmt.Sprintf("↓%d", c.Status.Behind))
			}
			if len(deltas) > 0 {
				fmt.Fprintf(&b, " (%s)", strings.Join(deltas, " "))
			}
		}
	} else {
		b.WriteString(" (no upstream)")
	}
	b.WriteByte('\n')

	if len(c.Status.Files) == 0 {
		b.WriteString("working tree: clean\n")
	} else {
		fmt.Fprintf(&b, "changes (%d):\n", len(c.Status.Files))
		for _, f := range c.Status.Files {
			fmt.Fprintf(&b, "  %s %s\n", f.Code, f.Path)
		}
	}

	if len(c.Recent) > 0 {
		b.WriteString("recent commits:\n")
		for _, ci := range c.Recent {
			if ci.RelTime != "" {
				fmt.Fprintf(&b, "  %s %s (%s)\n", ci.Hash, ci.Subject, ci.RelTime)
			} else {
				fmt.Fprintf(&b, "  %s %s\n", ci.Hash, ci.Subject)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
