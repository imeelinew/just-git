package gitx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
)

const DiffBudget = 24 * 1024

// diffPrefix drains git stdout while retaining only the prefix within the budget.
type diffPrefix struct {
	data    bytes.Buffer
	limit   int
	clipped bool
}

func (p *diffPrefix) Write(data []byte) (int, error) {
	n := min(len(data), p.limit-p.data.Len())
	p.data.Write(data[:n])
	p.clipped = p.clipped || n < len(data)
	return len(data), nil
}

func (p *diffPrefix) excerpt() string {
	data := p.data.Bytes()
	if p.clipped {
		if end := bytes.LastIndexByte(data, '\n'); end >= len(data)/2 {
			data = data[:end+1]
		}
	}
	return strings.ToValidUTF8(string(data), "?")
}

// StagedDiff returns a budget-capped diff of staged changes suitable for LLM prompts.
func StagedDiff(ctx context.Context, dir string, stderr io.Writer) (string, error) {
	return Diff(ctx, dir, true, nil, stderr)
}

// DiffStat returns a compact --stat overview of staged or working-tree changes.
func DiffStat(ctx context.Context, dir string, staged bool, paths []string, stderr io.Writer) (string, error) {
	args := []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--stat"}
	if staged {
		args = append(args, "--cached")
	}
	if len(paths) > 0 {
		args = append(args, "--")
		args = append(args, paths...)
	}
	var out bytes.Buffer
	if err := Run(ctx, dir, nil, &out, stderr, args...); err != nil {
		return "", err
	}
	return strings.ToValidUTF8(out.String(), "?"), nil
}

// Diff returns a budget-capped diff of either staged or working-tree changes.
func Diff(ctx context.Context, dir string, staged bool, paths []string, stderr io.Writer) (string, error) {
	runDiff := func(out io.Writer, extra ...string) error {
		args := []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--no-color"}
		if staged {
			args = append(args, "--cached")
		}
		args = append(args, extra...)
		if len(paths) > 0 {
			args = append(args, "--")
			args = append(args, paths...)
		}
		return Run(ctx, dir, nil, out, stderr, args...)
	}

	full := diffPrefix{limit: DiffBudget}
	if err := runDiff(&full, "--stat", "--patch"); err != nil {
		return "", err
	}
	if !full.clipped {
		return full.excerpt(), nil
	}

	var names bytes.Buffer
	if err := runDiff(&names, "--name-only", "-z"); err != nil {
		return "", err
	}
	trimmed := strings.TrimSuffix(names.String(), "\x00")
	if trimmed == "" {
		return full.excerpt(), nil
	}
	files := strings.Split(trimmed, "\x00")

	overview := diffPrefix{limit: DiffBudget / 3}
	if err := runDiff(&overview, "--compact-summary"); err != nil {
		return "", err
	}
	if overview.clipped {
		overview = diffPrefix{limit: DiffBudget / 3}
		if err := runDiff(&overview, "--dirstat=files,0", "--shortstat"); err != nil {
			return "", err
		}
	}

	var result strings.Builder
	fmt.Fprintf(&result, "%d changed files. Overview and selected patch excerpts (details may be omitted):\n%s\n", len(files), overview.excerpt())

	const footerReserve = 110
	shown := 0
	for _, file := range SampleOrder(files) {
		const marker = "\n[excerpt truncated]\n"
		limit := min(3072, DiffBudget-footerReserve-result.Len()-len(marker)-1)
		if limit < 256 {
			break
		}
		patch := diffPrefix{limit: limit}
		patchArgs := []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--no-color"}
		if staged {
			patchArgs = append(patchArgs, "--cached")
		}
		patchArgs = append(patchArgs, "--patch", "--", file)
		if err := Run(ctx, dir, nil, &patch, stderr, patchArgs...); err != nil {
			return "", err
		}
		result.WriteByte('\n')
		result.WriteString(patch.excerpt())
		if patch.clipped {
			result.WriteString(marker)
		}
		shown++
	}
	fmt.Fprintf(&result, "\n... [truncated: %d/%d files shown within %dKB budget; run 'ship diff --stat' or pass specific paths]\n",
		shown, len(files), DiffBudget/1024)
	return result.String(), nil
}

// SampleOrder filters out noisy generated/lock files and prioritizes directory diversity.
func SampleOrder(files []string) []string {
	var first, rest []string
	seen := make(map[string]bool)
	for _, file := range files {
		name := path.Base(file)
		if strings.HasSuffix(name, ".lock") || slices.Contains([]string{"package-lock.json", "pnpm-lock.yaml", "go.sum"}, name) ||
			strings.Contains("/"+file, "/vendor/") || strings.Contains("/"+file, "/dist/") ||
			strings.HasSuffix(name, ".min.js") || strings.HasSuffix(name, ".min.css") {
			continue
		}
		dir := path.Dir(file)
		if seen[dir] {
			rest = append(rest, file)
		} else {
			first = append(first, file)
			seen[dir] = true
		}
	}
	return append(first, rest...)
}
