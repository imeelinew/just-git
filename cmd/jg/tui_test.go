package main

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

func TestPanelStatusColorsFilenames(t *testing.T) {
	dir := repoTest(t)
	gitTest(t, dir, "config", "color.status.updated", "green")
	gitTest(t, dir, "config", "color.status.changed", "red")
	gitTest(t, dir, "config", "color.status.untracked", "bold blue")
	gitTest(t, dir, "config", "status.branch", "true")
	writeTest(t, filepath.Join(dir, "tracked.txt"), "updated\n")
	gitTest(t, dir, "add", "tracked.txt")
	writeTest(t, filepath.Join(dir, "tracked.txt"), "updated again\n")
	gitTest(t, dir, "rm", "deleted.txt")
	writeTest(t, filepath.Join(dir, "中文.md"), "new\n")

	panel := gitPanel{ctx: context.Background(), dir: dir}
	snapshot := panel.readStatus().(statusSnapshot)
	if snapshot.err != "" {
		t.Fatal(snapshot.err)
	}
	want := []string{
		"\x1b[32mD\x1b[m  \x1b[32mdeleted.txt\x1b[m",
		"\x1b[32mM\x1b[m\x1b[31mM\x1b[m \x1b[31mtracked.txt\x1b[m",
		"\x1b[1;34m??\x1b[m \x1b[1;34m中文.md\x1b[m",
	}
	if !slices.Equal(snapshot.files, want) {
		t.Fatalf("got %q, want %q", snapshot.files, want)
	}
}
