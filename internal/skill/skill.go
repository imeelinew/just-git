package skill

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const SkillName = "ship"

const SkillMarkdown = `---
name: ship
description: Commit and push Git changes cleanly through the agent-native ship CLI while keeping the user's live ship TUI HUD synced in real time. Use whenever staging, committing, amending, pushing, or checking repo Git status/history before shipping code.
---

# ship — Agent-Native Git Commit & Push HUD

` + "`ship`" + ` is a fast, agent-native Git commit/push tool with a live clickable TUI HUD (` + "`~/.ship/state.json`" + `).
When you commit, amend, or push through ` + "`ship`" + `, the user's live TUI pane updates immediately with an ` + "`AGENT`" + ` badge, commit hash, subject, and push status. All write commands print a 1-line summary by default (pass ` + "`-v`" + ` for full git output).

## Operating Rules

1. **Inspect before shipping (1 call gets everything)**:
   ` + "```sh" + `
   ship status
   ` + "```" + `
   Returns branch/upstream, ahead/behind, dirty files, and the latest 8 commits so you can immediately see the repo's commit convention. Use ` + "`ship diff --stat`" + ` for a quick overview of large changes.

2. **Choose commit format & language yourself — always pass ` + "`-m`" + `**:
   - Inspect the recent commits from ` + "`ship status`" + ` AND the active conversation context.
   - If the repository has an established convention (e.g. Conventional Commits ` + "`feat:`" + `/` + "`fix:`" + `/` + "`refactor:`" + `, plain English imperative, or concise Chinese subjects), **match that convention and language**.
   - If the repository has no commits yet or mixed history, follow the user's conversation language with a crisp, action-oriented subject line.
   - Always pass ` + "`-m \"...\"`" + ` (and optional ` + "`-b \"body\"`" + ` or a second ` + "`-m`" + ` when a body adds value) so ` + "`ship`" + ` commits instantly without calling an external LLM API.

3. **Commit, amend, or push in one command**:
   - Commit all changes:
     ` + "```sh" + `
     ship commit -m "feat: add language selector"
     ` + "```" + `
   - Amend the last commit (keep existing message with no ` + "`-m`" + `, or update it with ` + "`-m`" + `):
     ` + "```sh" + `
     ship commit --amend
     ship commit --amend -m "fix: tighten scroll clamp" internal/tui/tui.go
     ` + "```" + `
   - Commit and push (add ` + "`-u`" + ` on a new branch without upstream):
     ` + "```sh" + `
     ship push -m "修复侧栏滚动边界"
     ship push -u -m "feat: initial branch setup"
     ` + "```" + `
   - Commit/push only specific files (leaves unrelated dirty files untouched):
     ` + "```sh" + `
     ship commit -m "fix: clamp scroll offset" internal/tui/tui.go internal/tui/tui_test.go
     ` + "```" + `
   - Commit/push only already-staged changes: ` + "`ship commit --staged -m \"...\"`" + `
   - Push existing unpushed commits when the working tree is clean: ` + "`ship push`" + `

4. **Built-in safety guardrail**:
   - ` + "`ship`" + ` automatically blocks committing sensitive files (` + "`.env*`" + `, ` + "`*.key`" + `, ` + "`*.pem`" + `, ` + "`id_rsa`" + `, credentials) and blobs >10MB (deletions and ` + "`.env.example`" + ` templates are allowed). Only pass ` + "`--allow-secrets`" + ` / ` + "`--force`" + ` when the user explicitly confirms.

5. **Optional live TUI pane in Rex**:
   - Run ` + "`ship open`" + ` (idempotent, preserves focus). If a ` + "`pace`" + ` pane is already open in the same Rex window, ` + "`ship`" + ` automatically stacks below ` + "`pace`" + ` into a unified dual-pane Agent HUD.

## Command Quick Reference

- ` + "`ship status [--limit 8] [--json]`" + ` — branch, dirty files, and recent commit subjects
- ` + "`ship diff [--stat] [--staged] [paths...]`" + ` — budget-capped diff or ` + "`--stat`" + ` summary
- ` + "`ship commit [-m \"...\"] [-b \"body\"] [--amend] [--staged] [--allow-secrets] [-v] [paths...]`" + `
- ` + "`ship push [-m \"...\"] [-b \"body\"] [-u] [--amend] [--staged] [--allow-secrets] [-v] [paths...]`" + `
- ` + "`ship open [--split right|below] [--ratio 30]`" + ` — open live TUI in Rex (auto-stacks below ` + "`pace`" + `)
- ` + "`ship lang [auto|简体中文|English]`" + ` — inspect or set the repo's manual TUI commit language
`

func DefaultInstallDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".agents", "skills", SkillName), nil
}

func Install(targetDir string) (string, error) {
	if strings.TrimSpace(targetDir) == "" {
		var err error
		targetDir, err = DefaultInstallDir()
		if err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", fmt.Errorf("create skill dir: %w", err)
	}
	path := filepath.Join(targetDir, "SKILL.md")
	if err := os.WriteFile(path, []byte(SkillMarkdown), 0o644); err != nil {
		return "", fmt.Errorf("write skill file: %w", err)
	}
	return path, nil
}
