package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/imeelinew/ship/internal/gitx"
	"github.com/imeelinew/ship/internal/ops"
	"github.com/imeelinew/ship/internal/rex"
	"github.com/imeelinew/ship/internal/state"
)

const (
	protocolVersion = "2024-11-05"
	serverName      = "ship"
	serverVersion   = "0.2.0"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func ServeStdio(ctx context.Context, st *state.Store, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}
		resp := handleRequest(ctx, st, req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func handleRequest(ctx context.Context, st *state.Store, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": protocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    serverName,
					"version": serverVersion,
				},
			},
		}
	case "ping":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}
	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": listTools(),
			},
		}
	case "tools/call":
		return handleToolCall(ctx, st, req.ID, req.Params)
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func listTools() []toolDef {
	return []toolDef{
		{
			Name:        "ship_status",
			Description: "Inspect branch, upstream, dirty files, and recent commit subjects in one call so you can match the repo's commit style and language.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir": map[string]any{
						"type":        "string",
						"description": "Optional repository directory (defaults to current working directory).",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Number of recent commits to include (default 8).",
					},
				},
			},
		},
		{
			Name:        "ship_diff",
			Description: "Return a budget-capped Git diff (or --stat summary) of working-tree or staged changes.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir": map[string]any{
						"type":        "string",
						"description": "Optional repository directory.",
					},
					"staged": map[string]any{
						"type":        "boolean",
						"description": "Show staged diff (--cached) instead of unstaged changes.",
					},
					"stat": map[string]any{
						"type":        "boolean",
						"description": "Return compact --stat overview only.",
					},
					"paths": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional path filter.",
					},
				},
			},
		},
		{
			Name:        "ship_commit",
			Description: "Stage and commit (or amend) changes, updating any open ship TUI in real time. Automatically blocks accidental secret or oversized (>10MB) files unless allow_secrets is true.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir": map[string]any{
						"type":        "string",
						"description": "Optional repository directory.",
					},
					"message": map[string]any{
						"type":        "string",
						"description": "Commit subject chosen by the agent matching repo history convention or conversation language. Omit when amending with --no-edit.",
					},
					"body": map[string]any{
						"type":        "string",
						"description": "Optional commit message body appended after a blank line.",
					},
					"amend": map[string]any{
						"type":        "boolean",
						"description": "Amend the previous commit (uses --no-edit when message is omitted).",
					},
					"paths": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional file paths to stage and commit. Omit to stage all changes.",
					},
					"staged_only": map[string]any{
						"type":        "boolean",
						"description": "Commit only already-staged changes without staging additional files.",
					},
					"allow_secrets": map[string]any{
						"type":        "boolean",
						"description": "Override the secret/oversized-file safety check.",
					},
					"lang": map[string]any{
						"type":        "string",
						"description": "Optional language override if message is omitted.",
					},
				},
			},
		},
		{
			Name:        "ship_push",
			Description: "Stage, commit (if dirty), and push to remote, updating any open ship TUI in real time. Automatically blocks accidental secret or oversized files unless allow_secrets is true.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir": map[string]any{
						"type":        "string",
						"description": "Optional repository directory.",
					},
					"message": map[string]any{
						"type":        "string",
						"description": "Commit subject chosen by the agent (used if there are changes to commit).",
					},
					"body": map[string]any{
						"type":        "string",
						"description": "Optional commit message body appended after a blank line.",
					},
					"amend": map[string]any{
						"type":        "boolean",
						"description": "Amend the previous commit before pushing.",
					},
					"paths": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional file paths to stage and commit before pushing.",
					},
					"staged_only": map[string]any{
						"type":        "boolean",
						"description": "Commit only already-staged changes before pushing.",
					},
					"set_upstream": map[string]any{
						"type":        "boolean",
						"description": "Set upstream automatically (-u) if the branch has no tracking upstream.",
					},
					"allow_secrets": map[string]any{
						"type":        "boolean",
						"description": "Override the secret/oversized-file safety check.",
					},
					"lang": map[string]any{
						"type":        "string",
						"description": "Optional language override if message is omitted.",
					},
				},
			},
		},
		{
			Name:        "ship_open",
			Description: "Idempotently open the live ship TUI HUD in a Rex side pane. Automatically stacks below an existing pace pane when direction is omitted.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"direction": map[string]any{
						"type": "string",
						"enum": []string{"right", "left", "above", "below"},
					},
					"ratio": map[string]any{
						"type":        "integer",
						"description": "Pane size percentage (15-80).",
					},
				},
			},
		},
	}
}

func handleToolCall(ctx context.Context, st *state.Store, id json.RawMessage, rawParams json.RawMessage) rpcResponse {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &rpcError{Code: -32602, Message: "invalid tool call params"},
		}
	}

	text, err := dispatchTool(ctx, st, params.Name, params.Arguments)
	if err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result: map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
			},
		}
	}
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
		},
	}
}

func combineMessage(subject, body string) string {
	s := strings.TrimSpace(subject)
	b := strings.TrimSpace(body)
	if s != "" && b != "" {
		return s + "\n\n" + b
	}
	if s != "" {
		return s
	}
	return b
}

func dispatchTool(ctx context.Context, st *state.Store, name string, rawArgs json.RawMessage) (string, error) {
	switch name {
	case "ship_status":
		var args struct {
			Dir   string `json:"dir"`
			Limit int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		if args.Limit <= 0 {
			args.Limit = 8
		}
		rc, err := gitx.Inspect(ctx, args.Dir, args.Limit)
		if err != nil {
			return "", err
		}
		return rc.FormatStatusCompact(), nil

	case "ship_diff":
		var args struct {
			Dir    string   `json:"dir"`
			Staged bool     `json:"staged"`
			Stat   bool     `json:"stat"`
			Paths  []string `json:"paths"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		root, err := gitx.RepoRoot(ctx, args.Dir)
		if err != nil {
			return "", err
		}
		var errBuf bytes.Buffer
		var diff string
		if args.Stat {
			diff, err = gitx.DiffStat(ctx, root, args.Staged, args.Paths, &errBuf)
		} else {
			diff, err = gitx.Diff(ctx, root, args.Staged, args.Paths, &errBuf)
		}
		if err != nil {
			if msg := strings.TrimSpace(errBuf.String()); msg != "" {
				return "", fmt.Errorf("%s", msg)
			}
			return "", err
		}
		if strings.TrimSpace(diff) == "" {
			return "(no diff)", nil
		}
		return diff, nil

	case "ship_commit":
		var args struct {
			Dir          string   `json:"dir"`
			Message      string   `json:"message"`
			Body         string   `json:"body"`
			Amend        bool     `json:"amend"`
			Paths        []string `json:"paths"`
			StagedOnly   bool     `json:"staged_only"`
			AllowSecrets bool     `json:"allow_secrets"`
			Lang         string   `json:"lang"`
		}
		if len(rawArgs) > 0 {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return "", err
			}
		}
		out, err := ops.Run(ctx, st, ops.Options{
			Dir:          args.Dir,
			Action:       "commit",
			Actor:        state.ActorAgent,
			Message:      combineMessage(args.Message, args.Body),
			Amend:        args.Amend,
			Paths:        args.Paths,
			StagedOnly:   args.StagedOnly,
			AllowSecrets: args.AllowSecrets,
			Language:     args.Lang,
		})
		if err != nil {
			return "", err
		}
		return out.OneLine(), nil

	case "ship_push":
		var args struct {
			Dir          string   `json:"dir"`
			Message      string   `json:"message"`
			Body         string   `json:"body"`
			Amend        bool     `json:"amend"`
			Paths        []string `json:"paths"`
			StagedOnly   bool     `json:"staged_only"`
			SetUpstream  bool     `json:"set_upstream"`
			AllowSecrets bool     `json:"allow_secrets"`
			Lang         string   `json:"lang"`
		}
		if len(rawArgs) > 0 {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return "", err
			}
		}
		out, err := ops.Run(ctx, st, ops.Options{
			Dir:          args.Dir,
			Action:       "push",
			Actor:        state.ActorAgent,
			Message:      combineMessage(args.Message, args.Body),
			Amend:        args.Amend,
			Paths:        args.Paths,
			StagedOnly:   args.StagedOnly,
			SetUpstream:  args.SetUpstream,
			AllowSecrets: args.AllowSecrets,
			Language:     args.Lang,
		})
		if err != nil {
			return "", err
		}
		return out.OneLine(), nil

	case "ship_open":
		var args struct {
			Direction string `json:"direction"`
			Ratio     int    `json:"ratio"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		res, err := rex.OpenPane(rex.OpenOptions{
			Direction: args.Direction,
			Ratio:     args.Ratio,
		})
		if err != nil {
			return "", err
		}
		return res.Message, nil

	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}
