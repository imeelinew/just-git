package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
)

const diffBudget = 24 * 1024

// Drain Git's stdout while retaining only the prefix needed for the prompt.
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

func stagedDiff(ctx context.Context, dir string, stderr io.Writer) (string, error) {
	diff := func(out io.Writer, args ...string) error {
		base := []string{"--literal-pathspecs", "diff", "--cached", "--no-ext-diff", "--no-textconv", "--no-color"}
		return git(ctx, dir, nil, out, stderr, append(base, args...)...)
	}
	full := diffPrefix{limit: diffBudget}
	if err := diff(&full, "--stat", "--patch"); err != nil {
		return "", err
	}
	if !full.clipped {
		return full.excerpt(), nil
	}

	var names bytes.Buffer
	if err := diff(&names, "--name-only", "-z"); err != nil {
		return "", err
	}
	files := strings.Split(strings.TrimSuffix(names.String(), "\x00"), "\x00")
	overview := diffPrefix{limit: diffBudget / 3}
	if err := diff(&overview, "--compact-summary"); err != nil {
		return "", err
	}
	if overview.clipped {
		overview = diffPrefix{limit: diffBudget / 3}
		if err := diff(&overview, "--dirstat=files,0", "--shortstat"); err != nil {
			return "", err
		}
	}
	var result strings.Builder
	fmt.Fprintf(&result, "%d changed files. Overview and selected patch excerpts (details may be omitted):\n%s\n", len(files), overview.excerpt())
	for _, file := range sampleOrder(files) {
		const marker = "\n[excerpt truncated]\n"
		limit := min(3072, diffBudget-result.Len()-len(marker)-1)
		if limit < 256 {
			break
		}
		patch := diffPrefix{limit: limit}
		if err := diff(&patch, "--patch", "--", file); err != nil {
			return "", err
		}
		result.WriteByte('\n')
		result.WriteString(patch.excerpt())
		if patch.clipped {
			result.WriteString(marker)
		}
	}
	return result.String(), nil
}

// Preserve Git order within each priority group, visiting one file per
// directory before taking further examples from the same directory.
func sampleOrder(files []string) []string {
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
