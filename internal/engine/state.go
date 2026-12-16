package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"codex-orchestrator/internal/core"
)

type agent struct {
	Type           string            `json:"type"`
	Epoch          int               `json:"epoch"`
	ReviewSequence int               `json:"review_sequence"`
	Active         bool              `json:"active"`
	Blocked        bool              `json:"blocked,omitempty"`
	BlockedReason  string            `json:"blocked_reason,omitempty"`
	ReviewSnapshot map[string]string `json:"review_snapshot,omitempty"`
}

type patch struct {
	File   string `json:"file"`
	MoveTo string `json:"move_to,omitempty"`
	Text   string `json:"text"`
}

type state struct {
	Session              string            `json:"session"`
	Mode                 string            `json:"mode"`
	Explicit             string            `json:"explicit,omitempty"`
	DirectTurn           string            `json:"direct_turn,omitempty"`
	MinimalMode          string            `json:"minimal_mode,omitempty"`
	AllowDepsTurn        string            `json:"allow_deps_turn,omitempty"`
	Epoch                int               `json:"epoch"`
	Interrupted          int               `json:"interrupted"`
	InterruptGeneration  uint64            `json:"interrupt_generation"`
	Sequence             int               `json:"sequence"`
	LastMutation         int               `json:"last_mutation"`
	LastReview           int               `json:"last_review"`
	Reminded             int               `json:"reminded"`
	RemindedHash         string            `json:"reminded_hash,omitempty"`
	LastReviewedSnapshot map[string]string `json:"last_reviewed_snapshot,omitempty"`
	PromptSubagents      int               `json:"prompt_subagents"`
	PromptGuardedWaves   int               `json:"prompt_guarded_waves"`
	GuardedWaveActive    bool              `json:"guarded_wave_active"`
	PromptAllowsGuarded  bool              `json:"prompt_allows_guarded"`
	ExtraSubagentBudget  int               `json:"extra_subagent_budget"`
	Agents               map[string]agent  `json:"agents"`
	Baseline             map[string]string `json:"baseline"`
	BaselineError        bool              `json:"baseline_error"`
	BaselineRoot         string            `json:"baseline_root"`
	Files                []string          `json:"files"`
	Patches              []patch           `json:"patches"`
	ShellChanged         bool              `json:"shell_changed"`
}

type interruptMarker struct {
	Generation uint64 `json:"generation"`
}

func readInterrupt(path string) (uint64, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var marker interruptMarker
	if err = json.Unmarshal(b, &marker); err != nil {
		return 0, err
	}
	if marker.Generation == 0 {
		return 0, errors.New("invalid interrupt generation")
	}
	return marker.Generation, nil
}

func writeInterrupt(path string, generation uint64) error {
	b, err := json.Marshal(interruptMarker{Generation: generation})
	if err != nil {
		return err
	}
	return core.AtomicWrite(path, append(b, '\n'), 0600)
}

func statePath(paths core.Paths, id string) string {
	digest := sha256.Sum256([]byte(id))
	return filepath.Join(paths.State, hex.EncodeToString(digest[:])+".json")
}

func loadState(path, id string) (*state, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read session state: %w", err)
	}
	var s state
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("invalid session state: %w", err)
	}
	if s.Session != id || s.Epoch < 1 || s.Agents == nil {
		return nil, errors.New("invalid session state structure")
	}
	return &s, nil
}

func saveState(path string, s *state) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return core.AtomicWrite(path, append(b, '\n'), 0600)
}

func newState(id, model string, cfg core.Config) *state {
	mode := cfg.DefaultMode
	if matches(model, cfg.WorkerModelPatterns) {
		mode = "direct"
	} else if matches(model, cfg.LeadModelPatterns) {
		mode = "orchestrator"
	}
	return &state{Session: id, Mode: mode, Epoch: 1, Agents: map[string]agent{}}
}

func mode(s *state, model string, cfg core.Config) string {
	if s == nil {
		return "direct"
	}
	if s.Explicit != "" {
		return s.Explicit
	}
	if matches(model, cfg.WorkerModelPatterns) {
		return "direct"
	}
	if matches(model, cfg.LeadModelPatterns) {
		return "orchestrator"
	}
	return s.Mode
}
