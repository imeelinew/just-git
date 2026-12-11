package rex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

const (
	BlockLabel     = "ship"
	PaceBlockLabel = "pace"
)

type OpenOptions struct {
	Direction string // right, left, above, below; empty = auto (stack below pace if open, else right)
	Ratio     int    // 15..80; 0 = default (45 when stacking below pace, else 30)
	Focus     bool   // default false so the agent pane stays focused
	Binary    string // path to ship binary; defaults to os.Executable()
}

type OpenResult struct {
	Opened       bool   `json:"opened"`
	AlreadyOpen  bool   `json:"already_open"`
	StackedPace  bool   `json:"stacked_pace,omitempty"`
	BlockID      string `json:"block_id,omitempty"`
	WindowID     string `json:"window_id,omitempty"`
	NotInRex     bool   `json:"not_in_rex,omitempty"`
	Message      string `json:"message"`
}

type whoamiResp struct {
	SessionID string `json:"session_id"`
	WindowID  string `json:"window_id"`
	BlockID   string `json:"block_id"`
}

type blockInfo struct {
	BlockID  string `json:"block_id"`
	Label    string `json:"label"`
	WindowID string `json:"window_id"`
}

type blockListResp struct {
	Blocks []blockInfo `json:"blocks"`
}

type splitResp struct {
	BlockID  string `json:"block_id"`
	WindowID string `json:"window_id"`
}

func runRex(args ...string) ([]byte, error) {
	bin, err := exec.LookPath("rex")
	if err != nil {
		return nil, errors.New("rex CLI not found in PATH")
	}
	cmd := exec.Command(bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("rex %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}

// OpenPane idempotently opens `ship` in a Rex split pane.
// When Direction is omitted and a `pace` pane already exists in the current window,
// `ship` automatically stacks below `pace` to form a unified dual-pane Agent HUD.
func OpenPane(opts OpenOptions) (*OpenResult, error) {
	if _, err := exec.LookPath("rex"); err != nil {
		return &OpenResult{
			NotInRex: true,
			Message:  "rex CLI not found; run `ship` manually in a terminal pane",
		}, nil
	}

	rexBlock := strings.TrimSpace(os.Getenv("REX_BLOCK"))
	whoRaw, err := runRex("whoami", "--json")
	if err != nil {
		if rexBlock == "" {
			return &OpenResult{
				NotInRex: true,
				Message:  "not running inside a Rex session; run `ship` manually in a terminal pane",
			}, nil
		}
		return nil, err
	}

	var who whoamiResp
	if err := json.Unmarshal(whoRaw, &who); err != nil {
		return nil, fmt.Errorf("parse rex whoami: %w", err)
	}

	anchorBlock := rexBlock
	if anchorBlock == "" {
		anchorBlock = who.BlockID
	}
	if anchorBlock == "" {
		return &OpenResult{
			NotInRex: true,
			Message:  "no active Rex block detected; run `ship` manually in a terminal pane",
		}, nil
	}

	// Inspect current window blocks for deduplication and optional pace HUD stacking.
	var paceBlockID string
	if who.WindowID != "" {
		listArgs := []string{"block", "ls", "--json"}
		if who.SessionID != "" {
			listArgs = append([]string{"-s", who.SessionID}, listArgs...)
		}
		if listRaw, err := runRex(listArgs...); err == nil {
			var list blockListResp
			if err := json.Unmarshal(listRaw, &list); err == nil {
				for _, blk := range list.Blocks {
					if blk.WindowID != who.WindowID {
						continue
					}
					if blk.Label == BlockLabel {
						return &OpenResult{
							Opened:      false,
							AlreadyOpen: true,
							BlockID:     blk.BlockID,
							WindowID:    blk.WindowID,
							Message:     "ship pane is already open in this Rex window",
						}, nil
					}
					if blk.Label == PaceBlockLabel && paceBlockID == "" {
						paceBlockID = blk.BlockID
					}
				}
			}
		}
	}

	direction := strings.TrimSpace(opts.Direction)
	ratio := opts.Ratio
	stackedPace := false

	if direction == "" && paceBlockID != "" {
		anchorBlock = paceBlockID
		direction = "below"
		stackedPace = true
		if ratio <= 0 {
			ratio = 45
		}
	} else {
		if direction == "" {
			direction = "right"
		}
		if ratio <= 0 {
			ratio = 30
		}
	}
	if ratio < 15 {
		ratio = 15
	}
	if ratio > 80 {
		ratio = 80
	}

	shipBin := opts.Binary
	if shipBin == "" {
		if exe, err := os.Executable(); err == nil && exe != "" {
			shipBin = exe
		} else {
			shipBin = "ship"
		}
	}

	splitArgs := []string{
		"split",
		"-b", anchorBlock,
		"--split=" + direction,
		"--ratio=" + strconv.Itoa(ratio),
		"--label=" + BlockLabel,
		"--focus=" + strconv.FormatBool(opts.Focus),
		"--shell=none",
		"--json",
	}
	if cwd, err := os.Getwd(); err == nil && cwd != "" {
		splitArgs = append(splitArgs, "-c", cwd)
	}
	splitArgs = append(splitArgs, "--", shipBin)

	out, err := runRex(splitArgs...)
	if err != nil {
		return nil, err
	}

	var res splitResp
	_ = json.Unmarshal(out, &res)

	msg := fmt.Sprintf("opened ship HUD pane (%s, %d%%)", direction, ratio)
	if stackedPace {
		msg = fmt.Sprintf("opened ship HUD stacked below pace (%d%%)", ratio)
	}

	return &OpenResult{
		Opened:      true,
		StackedPace: stackedPace,
		BlockID:     res.BlockID,
		WindowID:    res.WindowID,
		Message:     msg,
	}, nil
}
