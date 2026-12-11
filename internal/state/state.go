package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/imeelinew/ship/internal/llm"
)

const (
	SchemaVersion  = 1
	maxHistory     = 20
	staleOpTimeout = 3 * time.Minute
)

const (
	ActorAgent  = "agent"
	ActorManual = "manual"
)

type State struct {
	Version int                   `json:"version"`
	Repos   map[string]*RepoState `json:"repos"`
}

type RepoState struct {
	Language   string        `json:"language,omitempty"`
	InProgress *ActiveOp     `json:"in_progress,omitempty"`
	History    []ActionEvent `json:"history,omitempty"`
}

type ActiveOp struct {
	ID        string    `json:"id"`
	Actor     string    `json:"actor"`
	Action    string    `json:"action"`
	Phase     string    `json:"phase"`
	StartedAt time.Time `json:"started_at"`
	PID       int       `json:"pid"`
}

type ActionEvent struct {
	ID           string    `json:"id"`
	Actor        string    `json:"actor"`
	Action       string    `json:"action"`
	Branch       string    `json:"branch,omitempty"`
	Upstream     string    `json:"upstream,omitempty"`
	Hash         string    `json:"hash,omitempty"`
	Subject      string    `json:"subject,omitempty"`
	Model        string    `json:"model,omitempty"`
	Language     string    `json:"language,omitempty"`
	Committed    bool      `json:"committed"`
	Amended      bool      `json:"amended,omitempty"`
	Pushed       bool      `json:"pushed"`
	UsedFallback bool      `json:"used_fallback,omitempty"`
	Failed       bool      `json:"failed"`
	Error        string    `json:"error,omitempty"`
	Output       string    `json:"output,omitempty"`
	FinishedAt   time.Time `json:"finished_at"`
}

type Store struct {
	dir      string
	path     string
	lockPath string
}

func OpenDefault() (*Store, error) {
	dir, err := llm.HomeDir()
	if err != nil {
		return nil, err
	}
	return Open(dir)
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create ship dir: %w", err)
	}
	return &Store{
		dir:      dir,
		path:     filepath.Join(dir, "state.json"),
		lockPath: filepath.Join(dir, "state.lock"),
	}, nil
}

func (s *Store) Dir() string  { return s.dir }
func (s *Store) Path() string { return s.path }

func (s *Store) withLock(exclusive bool, fn func() error) error {
	f, err := os.OpenFile(s.lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open lock file: %w", err)
	}
	defer f.Close()

	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(f.Fd()), mode); err != nil {
		return fmt.Errorf("flock: %w", err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()

	return fn()
}

func (s *Store) loadUnlocked() (*State, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return newEmptyState(), nil
		}
		return nil, err
	}
	st := newEmptyState()
	if err := json.Unmarshal(data, st); err != nil {
		return nil, fmt.Errorf("parse %s: %w", s.path, err)
	}
	if st.Repos == nil {
		st.Repos = make(map[string]*RepoState)
	}
	st.Version = SchemaVersion
	return st, nil
}

func (s *Store) saveUnlocked(st *State) error {
	st.Version = SchemaVersion
	if st.Repos == nil {
		st.Repos = make(map[string]*RepoState)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(s.dir, "state-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func newEmptyState() *State {
	return &State{
		Version: SchemaVersion,
		Repos:   make(map[string]*RepoState),
	}
}

func (s *Store) Update(fn func(st *State) error) (*State, error) {
	var out *State
	err := s.withLock(true, func() error {
		st, err := s.loadUnlocked()
		if err != nil {
			return err
		}
		if err := fn(st); err != nil {
			return err
		}
		if err := s.saveUnlocked(st); err != nil {
			return err
		}
		out = st
		return nil
	})
	return out, err
}

// Load reads state.json atomically without touching state.lock.
// Writers use exclusive flock + temp-file rename, so POSIX readers always see a complete snapshot
// and never emit filesystem events in the state directory.
func (s *Store) Load() (*State, error) {
	return s.loadUnlocked()
}

func ensureRepo(st *State, repoRoot string) *RepoState {
	rs, ok := st.Repos[repoRoot]
	if !ok || rs == nil {
		rs = &RepoState{}
		st.Repos[repoRoot] = rs
	}
	return rs
}

// RepoSnapshot returns a copy of the repo's state, dropping stale in-progress entries.
func (s *Store) RepoSnapshot(repoRoot string) (RepoState, error) {
	st, err := s.Load()
	if err != nil {
		return RepoState{}, err
	}
	rs := st.Repos[repoRoot]
	if rs == nil {
		return RepoState{}, nil
	}
	cp := *rs
	if cp.InProgress != nil && time.Since(cp.InProgress.StartedAt) > staleOpTimeout {
		cp.InProgress = nil
	}
	if len(rs.History) > 0 {
		cp.History = append([]ActionEvent(nil), rs.History...)
	}
	return cp, nil
}

func (s *Store) SetLanguage(repoRoot, lang string) error {
	_, err := s.Update(func(st *State) error {
		rs := ensureRepo(st, repoRoot)
		rs.Language = llm.NormalizeLanguage(lang)
		return nil
	})
	return err
}

func (s *Store) StartOp(repoRoot string, op ActiveOp) error {
	if op.StartedAt.IsZero() {
		op.StartedAt = time.Now()
	}
	if op.PID == 0 {
		op.PID = os.Getpid()
	}
	_, err := s.Update(func(st *State) error {
		rs := ensureRepo(st, repoRoot)
		opCopy := op
		rs.InProgress = &opCopy
		return nil
	})
	return err
}

func (s *Store) UpdatePhase(repoRoot, opID, phase string) error {
	_, err := s.Update(func(st *State) error {
		rs := ensureRepo(st, repoRoot)
		if rs.InProgress != nil && (opID == "" || rs.InProgress.ID == opID) {
			rs.InProgress.Phase = phase
		}
		return nil
	})
	return err
}

func (s *Store) FinishOp(repoRoot, opID string, ev ActionEvent) error {
	if ev.FinishedAt.IsZero() {
		ev.FinishedAt = time.Now()
	}
	_, err := s.Update(func(st *State) error {
		rs := ensureRepo(st, repoRoot)
		if rs.InProgress != nil && (opID == "" || rs.InProgress.ID == opID) {
			rs.InProgress = nil
		}
		rs.History = append([]ActionEvent{ev}, rs.History...)
		if len(rs.History) > maxHistory {
			rs.History = rs.History[:maxHistory]
		}
		return nil
	})
	return err
}
