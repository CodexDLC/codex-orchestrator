package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const ManagedMarker = "# managed-by: codex-orchestrator"

// Version is overridden by the release build for a tagged version.
var Version = "0.2.1"

var defaultLeadModelPatterns = []string{"sol", "astra", "opus", "pro"}
var defaultWorkerModelPatterns = []string{"luna", "terra", "mini", "flash", "spark"}
var defaultAllowedRootPaths = []string{
	"tasks/active/*.md",
	"tasks/temp-index/*.md",
	"TASK.md",
	"PLAN.md",
	"PLANS.md",
	"*.plan.md",
}

var roleNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

var windowsDeviceNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

var allowedRoleKinds = map[string]struct{}{"coder": {}, "readonly": {}, "reviewer": {}}

type Role struct {
	Model           string `toml:"model"`
	ReasoningEffort string `toml:"reasoning_effort"`
	Kind            string `toml:"kind"`
}

// Config contains the documented orchestrator settings and role assignments.
type Config struct {
	SchemaVersion       int             `toml:"schema_version"`
	Language            string          `toml:"language"`
	DefaultMode         string          `toml:"default_mode"`
	ModelsCache         string          `toml:"models_cache,omitempty"`
	LeadModelPatterns   []string        `toml:"lead_model_patterns"`
	WorkerModelPatterns []string        `toml:"worker_model_patterns"`
	AllowedRootPaths    []string        `toml:"allowed_root_paths"`
	ReviewDiffMaxChars  int             `toml:"review_diff_max_chars"`
	StopGateEnabled     bool            `toml:"stop_gate_enabled"`
	NotifyNewModels     bool            `toml:"notify_new_models"`
	Roles               map[string]Role `toml:"roles"`
}

// DefaultConfig returns schema defaults without inventing role model assignments.
func DefaultConfig() Config {
	return Config{
		SchemaVersion:       1,
		Language:            "en",
		DefaultMode:         "orchestrator",
		LeadModelPatterns:   append([]string(nil), defaultLeadModelPatterns...),
		WorkerModelPatterns: append([]string(nil), defaultWorkerModelPatterns...),
		AllowedRootPaths:    append([]string(nil), defaultAllowedRootPaths...),
		ReviewDiffMaxChars:  6000,
		StopGateEnabled:     true,
		NotifyNewModels:     true,
		Roles: map[string]Role{
			"coder":         {ReasoningEffort: "xhigh", Kind: "coder"},
			"coder_deep":    {ReasoningEffort: "high", Kind: "coder"},
			"coder_expert":  {ReasoningEffort: "medium", Kind: "coder"},
			"explorer":      {ReasoningEffort: "medium", Kind: "readonly"},
			"code_reviewer": {ReasoningEffort: "high", Kind: "reviewer"},
		},
	}
}

// ModelCache returns the configured model-cache path, resolved relative to CODEX_HOME.
func (cfg Config) ModelCache(paths Paths) string {
	if cfg.ModelsCache == "" {
		return paths.Models
	}
	if filepath.IsAbs(cfg.ModelsCache) {
		return filepath.Clean(cfg.ModelsCache)
	}
	return filepath.Join(paths.Home, filepath.Clean(cfg.ModelsCache))
}

// LoadConfig loads and validates the managed TOML configuration.
func LoadConfig(paths Paths) (Config, error) {
	data, err := os.ReadFile(paths.Config)
	if err != nil {
		return Config{}, fmt.Errorf("read orchestrator config %q: %w", paths.Config, err)
	}

	var raw map[string]any
	if err := toml.Unmarshal(data, &raw); err != nil {
		return Config{}, fmt.Errorf("parse orchestrator config %q: %w", paths.Config, err)
	}
	return configFromMap(raw)
}

func configFromMap(raw map[string]any) (Config, error) {
	cfg := DefaultConfig()
	if value, ok := raw["schema_version"]; ok {
		parsed, valid := value.(int64)
		if !valid || parsed < 1 {
			return Config{}, fmt.Errorf("schema_version must be a positive integer")
		}
		cfg.SchemaVersion = int(parsed)
	}
	if err := setString(raw, "language", &cfg.Language); err != nil {
		return Config{}, err
	}
	if cfg.Language != "en" && cfg.Language != "ru" {
		return Config{}, fmt.Errorf("language must be en or ru")
	}
	if err := setString(raw, "default_mode", &cfg.DefaultMode); err != nil {
		return Config{}, err
	}
	if cfg.DefaultMode != "orchestrator" && cfg.DefaultMode != "direct" {
		return Config{}, fmt.Errorf("default_mode must be orchestrator or direct")
	}
	if err := setString(raw, "models_cache", &cfg.ModelsCache); err != nil {
		return Config{}, err
	}
	if err := setStringList(raw, "lead_model_patterns", &cfg.LeadModelPatterns); err != nil {
		return Config{}, err
	}
	if err := setStringList(raw, "worker_model_patterns", &cfg.WorkerModelPatterns); err != nil {
		return Config{}, err
	}
	if err := setStringList(raw, "allowed_root_paths", &cfg.AllowedRootPaths); err != nil {
		return Config{}, err
	}
	if value, ok := raw["review_diff_max_chars"]; ok {
		parsed, valid := value.(int64)
		if !valid || parsed < 1 {
			return Config{}, fmt.Errorf("review_diff_max_chars must be a positive integer")
		}
		cfg.ReviewDiffMaxChars = int(parsed)
	}
	if err := setBool(raw, "stop_gate_enabled", &cfg.StopGateEnabled); err != nil {
		return Config{}, err
	}
	if err := setBool(raw, "notify_new_models", &cfg.NotifyNewModels); err != nil {
		return Config{}, err
	}
	rolesValue, ok := raw["roles"]
	if !ok {
		return Config{}, fmt.Errorf("orchestrator config must define a roles table")
	}
	roles, valid := rolesValue.(map[string]any)
	if !valid || len(roles) == 0 {
		return Config{}, fmt.Errorf("roles must be a non-empty table")
	}
	cfg.Roles = make(map[string]Role, len(roles))
	roleNames := make([]string, 0, len(roles))
	for name := range roles {
		roleNames = append(roleNames, name)
	}
	sort.Strings(roleNames)
	if err := validateRoleNameSet(roleNames); err != nil {
		return Config{}, err
	}
	for _, name := range roleNames {
		roleValue := roles[name]
		if err := ValidateRoleName(name); err != nil {
			return Config{}, err
		}
		roleFields, valid := roleValue.(map[string]any)
		if !valid {
			return Config{}, fmt.Errorf("role %q must be a table", name)
		}
		role := Role{}
		if err := setString(roleFields, "model", &role.Model); err != nil {
			return Config{}, fmt.Errorf("role %q: %w", name, err)
		}
		if err := setString(roleFields, "reasoning_effort", &role.ReasoningEffort); err != nil {
			return Config{}, fmt.Errorf("role %q: %w", name, err)
		}
		if err := setString(roleFields, "kind", &role.Kind); err != nil {
			return Config{}, fmt.Errorf("role %q: %w", name, err)
		}
		if strings.TrimSpace(role.Model) == "" {
			return Config{}, fmt.Errorf("role %q has no model assigned", name)
		}
		if strings.TrimSpace(role.ReasoningEffort) == "" {
			return Config{}, fmt.Errorf("role %q has no reasoning_effort assigned", name)
		}
		if strings.TrimSpace(role.Kind) == "" {
			return Config{}, fmt.Errorf("role %q has no kind assigned", name)
		}
		if _, ok := allowedRoleKinds[role.Kind]; !ok {
			return Config{}, fmt.Errorf("role %q has unsupported kind %q", name, role.Kind)
		}
		cfg.Roles[name] = role
	}
	return cfg, nil
}

// ValidateRoleName rejects role names that are unsafe as cross-platform filenames.
func ValidateRoleName(name string) error {
	if len(name) > 80 || !roleNamePattern.MatchString(name) {
		return fmt.Errorf("invalid role name %q: use 1 to 80 ASCII letters, digits, underscores, or hyphens, beginning with a letter or digit", name)
	}
	deviceBase := strings.ToUpper(strings.SplitN(name, ".", 2)[0])
	if _, reserved := windowsDeviceNames[deviceBase]; reserved {
		return fmt.Errorf("invalid role name %q: it is reserved by Windows", name)
	}
	return nil
}

func validateRoleNameSet(names []string) error {
	seen := make(map[string]string, len(names))
	for _, name := range names {
		if err := ValidateRoleName(name); err != nil {
			return err
		}
		folded := strings.ToLower(name)
		if previous, exists := seen[folded]; exists {
			return fmt.Errorf("role names %q and %q conflict on case-insensitive filesystems", previous, name)
		}
		seen[folded] = name
	}
	return nil
}

func setString(values map[string]any, name string, target *string) error {
	value, ok := values[name]
	if !ok {
		return nil
	}
	parsed, valid := value.(string)
	if !valid {
		return fmt.Errorf("%s must be a string", name)
	}
	*target = parsed
	return nil
}

func setStringList(values map[string]any, name string, target *[]string) error {
	value, ok := values[name]
	if !ok {
		return nil
	}
	switch parsed := value.(type) {
	case []string:
		*target = append([]string(nil), parsed...)
		return nil
	case []any:
		result := make([]string, len(parsed))
		for index, item := range parsed {
			str, valid := item.(string)
			if !valid {
				return fmt.Errorf("%s entries must be strings", name)
			}
			result[index] = str
		}
		*target = result
		return nil
	default:
		return fmt.Errorf("%s must be an array of strings", name)
	}
}

func setBool(values map[string]any, name string, target *bool) error {
	value, ok := values[name]
	if !ok {
		return nil
	}
	parsed, valid := value.(bool)
	if !valid {
		return fmt.Errorf("%s must be a boolean", name)
	}
	*target = parsed
	return nil
}

// EncodeConfig updates known fields while retaining unknown keys and role metadata.
func EncodeConfig(paths Paths, cfg Config) ([]byte, error) {
	raw := map[string]any{}
	data, err := os.ReadFile(paths.Config)
	if err == nil {
		if err := toml.Unmarshal(data, &raw); err != nil {
			return nil, fmt.Errorf("parse existing orchestrator config %q: %w", paths.Config, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read existing orchestrator config %q: %w", paths.Config, err)
	}

	if cfg.SchemaVersion < 1 {
		return nil, fmt.Errorf("schema_version must be a positive integer")
	}
	if cfg.Language != "en" && cfg.Language != "ru" {
		return nil, fmt.Errorf("language must be en or ru")
	}
	if cfg.DefaultMode != "orchestrator" && cfg.DefaultMode != "direct" {
		return nil, fmt.Errorf("default_mode must be orchestrator or direct")
	}
	if cfg.ReviewDiffMaxChars < 1 {
		return nil, fmt.Errorf("review_diff_max_chars must be a positive integer")
	}
	if len(cfg.Roles) == 0 {
		return nil, fmt.Errorf("at least one role assignment is required")
	}

	raw["schema_version"] = cfg.SchemaVersion
	raw["language"] = cfg.Language
	raw["default_mode"] = cfg.DefaultMode
	if cfg.ModelsCache == "" {
		delete(raw, "models_cache")
	} else {
		raw["models_cache"] = cfg.ModelsCache
	}
	raw["lead_model_patterns"] = cfg.LeadModelPatterns
	raw["worker_model_patterns"] = cfg.WorkerModelPatterns
	raw["allowed_root_paths"] = cfg.AllowedRootPaths
	raw["review_diff_max_chars"] = cfg.ReviewDiffMaxChars
	raw["stop_gate_enabled"] = cfg.StopGateEnabled
	raw["notify_new_models"] = cfg.NotifyNewModels

	existingRoles := map[string]any{}
	if value, ok := raw["roles"]; ok {
		parsed, valid := value.(map[string]any)
		if !valid {
			return nil, fmt.Errorf("existing roles value must be a table")
		}
		existingRoles = parsed
	}
	existingRoleNames := make([]string, 0, len(existingRoles))
	for name := range existingRoles {
		existingRoleNames = append(existingRoleNames, name)
	}
	sort.Strings(existingRoleNames)
	if err := validateRoleNameSet(existingRoleNames); err != nil {
		return nil, err
	}
	if _, hasLegacy := existingRoles["task_reviewer"]; hasLegacy {
		if _, hasCurrent := existingRoles["code_reviewer"]; hasCurrent {
			return nil, fmt.Errorf("existing configuration contains both task_reviewer and code_reviewer")
		}
	}
	roleNames := make([]string, 0, len(cfg.Roles))
	for name := range cfg.Roles {
		roleNames = append(roleNames, name)
	}
	sort.Strings(roleNames)
	if err := validateRoleNameSet(roleNames); err != nil {
		return nil, err
	}
	encodedRoles := make(map[string]any, len(cfg.Roles))
	for _, name := range roleNames {
		role := cfg.Roles[name]
		if err := ValidateRoleName(name); err != nil {
			return nil, err
		}
		if strings.TrimSpace(role.Model) == "" {
			return nil, fmt.Errorf("role %q has no model assigned", name)
		}
		if strings.TrimSpace(role.ReasoningEffort) == "" {
			return nil, fmt.Errorf("role %q has no reasoning_effort assigned", name)
		}
		if _, ok := allowedRoleKinds[role.Kind]; !ok {
			return nil, fmt.Errorf("role %q has unsupported kind %q", name, role.Kind)
		}
		roleMap := map[string]any{}
		if existing, ok := existingRoles[name].(map[string]any); ok {
			for key, value := range existing {
				roleMap[key] = value
			}
		} else if name == "code_reviewer" {
			if _, hasLegacy := cfg.Roles["task_reviewer"]; !hasLegacy {
				if legacy, ok := existingRoles["task_reviewer"].(map[string]any); ok {
					for key, value := range legacy {
						roleMap[key] = value
					}
				}
			}
		}
		roleMap["model"] = role.Model
		roleMap["reasoning_effort"] = role.ReasoningEffort
		roleMap["kind"] = role.Kind
		encodedRoles[name] = roleMap
	}
	raw["roles"] = encodedRoles

	encoded, err := toml.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("encode orchestrator config: %w", err)
	}
	return append([]byte(ManagedMarker+"\n"), encoded...), nil
}

// SaveConfig atomically writes configuration while preserving unknown TOML values.
func SaveConfig(paths Paths, cfg Config) error {
	data, err := EncodeConfig(paths, cfg)
	if err != nil {
		return err
	}
	return AtomicWrite(paths.Config, data, 0o600)
}
