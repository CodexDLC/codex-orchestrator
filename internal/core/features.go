package core

import (
	"errors"
	"fmt"
	"os"

	"github.com/pelletier/go-toml/v2"
)

// ReadFeatures reads effective Codex hook and multi-agent feature settings.
// Codex enables both features by default when their settings are absent.
func ReadFeatures(path string) (hooks, multiAgent bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return true, true, nil
		}
		return false, false, fmt.Errorf("read Codex config %q: %w", path, err)
	}
	var raw map[string]any
	if err := toml.Unmarshal(data, &raw); err != nil {
		return false, false, fmt.Errorf("parse Codex config %q: %w", path, err)
	}

	features, err := nestedTable(raw, "features")
	if err != nil {
		return false, false, fmt.Errorf("Codex features: %w", err)
	}
	hooks = true
	if value, ok := features["hooks"]; ok {
		hooks, err = booleanValue(value, "features.hooks")
	} else if value, ok := features["codex_hooks"]; ok {
		hooks, err = booleanValue(value, "features.codex_hooks")
	}
	if err != nil {
		return false, false, err
	}

	agents, err := nestedTable(raw, "agents")
	if err != nil {
		return false, false, fmt.Errorf("Codex agents: %w", err)
	}
	if value, ok := agents["enabled"]; ok {
		multiAgent, err = booleanValue(value, "agents.enabled")
		if err != nil {
			return false, false, err
		}
		return hooks, multiAgent, nil
	}
	if legacy, exists := features["multi_agent"]; exists {
		multiAgent, err = booleanValue(legacy, "features.multi_agent")
		if err != nil {
			return false, false, err
		}
		if multiAgent {
			return hooks, true, nil
		}
	}
	if legacy, exists := features["multi_agent_v2"]; exists {
		multiAgent, err = booleanValue(legacy, "features.multi_agent_v2")
		if err != nil {
			return false, false, err
		}
		if multiAgent {
			return hooks, true, nil
		}
	}
	if _, multiAgentLegacy := features["multi_agent"]; multiAgentLegacy {
		return hooks, false, nil
	}
	if _, multiAgentV2Legacy := features["multi_agent_v2"]; multiAgentV2Legacy {
		return hooks, false, nil
	}
	return hooks, true, nil
}

func nestedTable(raw map[string]any, name string) (map[string]any, error) {
	value, ok := raw[name]
	if !ok {
		return map[string]any{}, nil
	}
	parsed, valid := value.(map[string]any)
	if !valid {
		return nil, fmt.Errorf("%s must be a table", name)
	}
	return parsed, nil
}

func booleanValue(value any, name string) (bool, error) {
	parsed, valid := value.(bool)
	if !valid {
		return false, fmt.Errorf("%s must be a boolean", name)
	}
	return parsed, nil
}
