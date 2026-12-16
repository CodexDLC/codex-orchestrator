package core

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

type Model struct {
	Slug          string
	DisplayName   string
	Visibility    string
	DefaultEffort string
	Efforts       []string
}

type modelCache struct {
	Models []map[string]any `json:"models"`
}

var versionPattern = regexp.MustCompile(`\d+(?:\.\d+)*`)

var effortPreference = []string{"ultra", "max", "xhigh", "high", "medium", "low"}

// LoadModels reads model metadata from the explicitly selected cache path.
func LoadModels(path string) ([]Model, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read model cache %q: %w", path, err)
	}

	var root any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("parse model cache %q: %w", path, err)
	}
	var entries []any
	switch parsed := root.(type) {
	case []any:
		entries = parsed
	case map[string]any:
		modelsValue, ok := parsed["models"]
		if !ok {
			return nil, fmt.Errorf("model cache %q must contain a models array", path)
		}
		var valid bool
		entries, valid = modelsValue.([]any)
		if !valid {
			return nil, fmt.Errorf("models in cache %q must be an array", path)
		}
	default:
		return nil, fmt.Errorf("model cache %q must be an object or array", path)
	}

	models := make([]Model, 0, len(entries))
	for index, entry := range entries {
		fields, valid := entry.(map[string]any)
		if !valid {
			return nil, fmt.Errorf("model cache entry %d must be an object", index)
		}
		slug, err := stringAlias(fields, "slug", "id")
		if err != nil {
			return nil, fmt.Errorf("model cache entry %d: %w", index, err)
		}
		if strings.TrimSpace(slug) == "" {
			return nil, fmt.Errorf("model cache entry %d has no slug or id", index)
		}
		displayName, err := stringAlias(fields, "display_name", "name")
		if err != nil {
			return nil, fmt.Errorf("model %q: %w", slug, err)
		}
		visibility, err := optionalString(fields, "visibility")
		if err != nil {
			return nil, fmt.Errorf("model %q: %w", slug, err)
		}
		defaultEffort, err := stringAlias(fields, "default_reasoning_level")
		if err != nil {
			return nil, fmt.Errorf("model %q: %w", slug, err)
		}
		efforts, err := supportedEfforts(fields)
		if err != nil {
			return nil, fmt.Errorf("model %q: %w", slug, err)
		}
		models = append(models, Model{
			Slug:          slug,
			DisplayName:   displayName,
			Visibility:    visibility,
			DefaultEffort: defaultEffort,
			Efforts:       efforts,
		})
	}
	return models, nil
}

func stringAlias(fields map[string]any, names ...string) (string, error) {
	for _, name := range names {
		value, ok := fields[name]
		if !ok {
			continue
		}
		parsed, valid := value.(string)
		if !valid {
			return "", fmt.Errorf("%s must be a string", name)
		}
		if strings.TrimSpace(parsed) != "" {
			return strings.TrimSpace(parsed), nil
		}
	}
	return "", nil
}

func optionalString(fields map[string]any, name string) (string, error) {
	value, ok := fields[name]
	if !ok {
		return "", nil
	}
	parsed, valid := value.(string)
	if !valid {
		return "", fmt.Errorf("%s must be a string", name)
	}
	return strings.TrimSpace(parsed), nil
}

func supportedEfforts(fields map[string]any) ([]string, error) {
	value, ok := fields["supported_reasoning_levels"]
	if !ok || value == nil {
		return nil, nil
	}
	entries, valid := value.([]any)
	if !valid {
		return nil, fmt.Errorf("supported_reasoning_levels must be an array")
	}
	efforts := make([]string, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for index, entry := range entries {
		var effort string
		switch parsed := entry.(type) {
		case string:
			effort = strings.TrimSpace(parsed)
		case map[string]any:
			value, ok := parsed["effort"]
			if !ok {
				return nil, fmt.Errorf("supported_reasoning_levels entry %d must contain effort", index)
			}
			parsedEffort, valid := value.(string)
			if !valid {
				return nil, fmt.Errorf("supported_reasoning_levels entry %d effort must be a string", index)
			}
			effort = strings.TrimSpace(parsedEffort)
		default:
			return nil, fmt.Errorf("supported_reasoning_levels entry %d must be a string or object", index)
		}
		if effort == "" {
			continue
		}
		if _, ok := seen[effort]; !ok {
			seen[effort] = struct{}{}
			efforts = append(efforts, effort)
		}
	}
	return efforts, nil
}

// VisibleModels returns only models explicitly marked visible by Codex.
func VisibleModels(models []Model) []Model {
	visible := make([]Model, 0, len(models))
	for _, model := range models {
		if model.Visibility == "list" {
			visible = append(visible, model)
		}
	}
	return visible
}

// RecommendRoles chooses a model only from the documented model families and efforts.
func RecommendRoles(models []Model) (map[string]Role, error) {
	visible := VisibleModels(models)
	if len(visible) == 0 {
		return nil, fmt.Errorf("no visible models are present in the model cache")
	}

	executorModel, err := bestByFamilies(visible, "executor", []string{"luna", "mini", "spark", "flash"})
	if err != nil {
		return nil, err
	}
	specialistModel, err := bestByFamilies(visible, "specialist", []string{"terra"})
	if err != nil {
		specialistModel, err = bestByFamilies(visible, "specialist", []string{"sol", "astra"})
	}
	if err != nil {
		return nil, err
	}
	reviewerModel, err := bestByFamilies(visible, "reviewer", []string{"sol", "astra", "opus", "pro"})
	if err != nil {
		return nil, err
	}

	executorEffort, err := chooseEffort(executorModel, "xhigh")
	if err != nil {
		return nil, fmt.Errorf("role executor: %w", err)
	}
	specialistEffort, err := chooseEffort(specialistModel, "high")
	if err != nil {
		return nil, fmt.Errorf("role specialist: %w", err)
	}
	researcherEffort, err := chooseEffort(executorModel, "medium")
	if err != nil {
		return nil, fmt.Errorf("role researcher: %w", err)
	}
	reviewerEffort, err := chooseEffort(reviewerModel, "high")
	if err != nil {
		return nil, fmt.Errorf("role reviewer: %w", err)
	}

	roles := map[string]Role{
		"executor":   {Model: executorModel.Slug, ReasoningEffort: executorEffort, Kind: "coder"},
		"specialist": {Model: specialistModel.Slug, ReasoningEffort: specialistEffort, Kind: "coder"},
		"researcher": {Model: executorModel.Slug, ReasoningEffort: researcherEffort, Kind: "readonly"},
		"reviewer":   {Model: reviewerModel.Slug, ReasoningEffort: reviewerEffort, Kind: "reviewer"},
	}
	AddExpertIfAvailable(roles, visible)
	return roles, nil
}

// AddExpertIfAvailable preserves explicit assignments, including custom profiles.
func AddExpertIfAvailable(roles map[string]Role, models []Model) {
	for name := range roles {
		if strings.EqualFold(name, "expert") || strings.EqualFold(name, "coder_expert") {
			return
		}
	}
	for _, m := range models {
		if m.Visibility == "list" && m.Slug == "gpt-6.3-astra" && slices.Contains(m.Efforts, "medium") {
			roles["expert"] = Role{Model: m.Slug, ReasoningEffort: "medium", Kind: "coder"}
			return
		}
	}
}

func bestByFamilies(models []Model, roleName string, families []string) (Model, error) {
	for _, family := range families {
		var candidates []Model
		for _, model := range models {
			if (roleName == "reviewer" || roleName == "code_reviewer") && model.Slug == "gpt-6.1-sol" && family == "sol" {
				return model, nil
			}
			if strings.Contains(strings.ToLower(model.Slug), family) {
				candidates = append(candidates, model)
			}
		}
		if len(candidates) == 0 {
			continue
		}
		sort.Slice(candidates, func(i, j int) bool {
			left := versionParts(candidates[i].Slug)
			right := versionParts(candidates[j].Slug)
			if comparison := compareVersions(left, right); comparison != 0 {
				return comparison > 0
			}
			return candidates[i].Slug > candidates[j].Slug
		})
		return candidates[0], nil
	}
	return Model{}, fmt.Errorf("role %s has no visible model in supported families %s", roleName, strings.Join(families, ", "))
}

func versionParts(slug string) []uint64 {
	match := versionPattern.FindString(slug)
	if match == "" {
		return []uint64{0}
	}
	parts := strings.Split(match, ".")
	versions := make([]uint64, len(parts))
	for index, part := range parts {
		var value uint64
		for _, digit := range part {
			value = value*10 + uint64(digit-'0')
		}
		versions[index] = value
	}
	for len(versions) < 3 {
		versions = append(versions, 0)
	}
	return versions
}

func compareVersions(left, right []uint64) int {
	length := len(left)
	if len(right) > length {
		length = len(right)
	}
	for index := 0; index < length; index++ {
		var leftPart, rightPart uint64
		if index < len(left) {
			leftPart = left[index]
		}
		if index < len(right) {
			rightPart = right[index]
		}
		if leftPart > rightPart {
			return 1
		}
		if leftPart < rightPart {
			return -1
		}
	}
	return 0
}

func chooseEffort(model Model, desired string) (string, error) {
	if len(model.Efforts) == 0 {
		return "", fmt.Errorf("model %s has no supported reasoning effort metadata", model.Slug)
	}
	available := make(map[string]struct{}, len(model.Efforts))
	for _, effort := range model.Efforts {
		available[effort] = struct{}{}
	}
	preferred := effortOrder(desired)
	for _, effort := range preferred {
		if _, ok := available[effort]; ok {
			return effort, nil
		}
	}
	if _, ok := available[model.DefaultEffort]; model.DefaultEffort != "" && ok {
		return model.DefaultEffort, nil
	}
	return "", fmt.Errorf("model %s supports none of the ranked effort values and has no supported default", model.Slug)
}

func effortOrder(desired string) []string {
	index := -1
	for candidateIndex, effort := range effortPreference {
		if effort == desired {
			index = candidateIndex
			break
		}
	}
	if index < 0 {
		return append([]string(nil), effortPreference...)
	}
	order := []string{desired}
	for candidateIndex := index + 1; candidateIndex < len(effortPreference); candidateIndex++ {
		order = append(order, effortPreference[candidateIndex])
	}
	for candidateIndex := index - 1; candidateIndex >= 0; candidateIndex-- {
		order = append(order, effortPreference[candidateIndex])
	}
	return order
}

// ModelChanges compares visible models with the prior snapshot and role assignments.
func ModelChanges(models []Model, known []string, roles map[string]Role) (newModels, missingModels []string) {
	visible := VisibleModels(models)
	current := make(map[string]struct{}, len(visible))
	for _, model := range visible {
		current[model.Slug] = struct{}{}
	}
	if known != nil {
		knownSet := make(map[string]struct{}, len(known))
		for _, slug := range known {
			knownSet[slug] = struct{}{}
		}
		for slug := range current {
			if _, ok := knownSet[slug]; !ok {
				newModels = append(newModels, slug)
			}
		}
	}
	for roleName, role := range roles {
		if role.Model == "" {
			continue
		}
		if _, ok := current[role.Model]; !ok {
			missingModels = append(missingModels, roleName+":"+role.Model)
		}
	}
	sort.Strings(newModels)
	sort.Strings(missingModels)
	return newModels, missingModels
}

type knownModelsFile struct {
	UpdatedAt    string   `json:"updated_at"`
	VisibleSlugs []string `json:"visible_slugs"`
}

// LoadKnownModels returns nil for a missing baseline and errors for malformed snapshots.
func LoadKnownModels(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read known-model snapshot %q: %w", path, err)
	}
	var snapshot knownModelsFile
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("parse known-model snapshot %q: %w", path, err)
	}
	if snapshot.VisibleSlugs == nil {
		return nil, fmt.Errorf("known-model snapshot %q has no visible_slugs array", path)
	}
	return snapshot.VisibleSlugs, nil
}

// KnownModelsJSON returns a stable JSON snapshot of the supplied visible models.
func KnownModelsJSON(models []Model) ([]byte, error) {
	slugs := make([]string, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, model := range models {
		if _, ok := seen[model.Slug]; ok {
			continue
		}
		seen[model.Slug] = struct{}{}
		slugs = append(slugs, model.Slug)
	}
	sort.Strings(slugs)
	data, err := json.MarshalIndent(knownModelsFile{
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339Nano),
		VisibleSlugs: slugs,
	}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode known-model snapshot: %w", err)
	}
	return append(data, '\n'), nil
}
