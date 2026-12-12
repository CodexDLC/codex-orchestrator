package engine

import (
	"path"
	"regexp"
	"strings"

	"codex-orchestrator/internal/core"
)

var headers = regexp.MustCompile(`(?m)^\*\*\*\s+(?:Add File|Update File|Delete File|Move to):\s*(.*?)\s*$`)

var mutations = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[;|&({\r\n])\s*(set-content|add-content|out-file|new-item|remove-item|move-item|copy-item|rename-item|clear-content|sc|ac|ni|ri|rm|del|erase|mkdir|md|rmdir|rd|mv|cp|ren)(\s|$|;)`),
	regexp.MustCompile(`(?i)(write_text\s*\(|write_bytes\s*\(|\bopen\s*\([^)]*['"][wax+][^'"]*['"]|\bshutil\.(copy|copy2|copytree|move|rmtree)\b|\bos\.(remove|unlink|replace|rename|mkdir|makedirs)\b|\.unlink\s*\(|\bfs\.(writeFile|writeFileSync|rm|rmSync|unlink|unlinkSync)\b)`),
	regexp.MustCompile(`(?i)(^|[;|&({\r\n])\s*(sed\s+-i|touch|chmod|chown|apply_patch)(\s|$)`),
	regexp.MustCompile(`(?i)\|\s*tee(\s|$)`),
	regexp.MustCompile(`(?i)\bgit\s+(commit|add|checkout|switch|reset|revert|merge|rebase|cherry-pick|apply|am|push|clean|stash\s+(pop|apply|drop|push)|rm|mv)\b`),
	regexp.MustCompile(`(?i)\b(pip|uv\s+pip|npm|pnpm|yarn)\s+(install|uninstall|add|remove|upgrade)\b`),
}
var safeRedirect = regexp.MustCompile(`(?i)([12]>&[12]|[12]?>\s*\$null\b|[12]?>\s*/dev/null\b|[12]?>\s*NUL\b|->|=>|>=|<=)`)
var searchPrefix = regexp.MustCompile(`(?i)^\s*(rg|grep|select-string|findstr)\b`)

func shellMutates(cmd string) bool {
	var out strings.Builder
	var quote rune
	escaped := false
	for _, r := range cmd {
		if quote != 0 {
			if escaped {
				escaped = false
			} else if r == '\\' && quote == '"' {
				escaped = true
			} else if r == quote {
				quote = 0
			}
			out.WriteByte(' ')
		} else if r == '\'' || r == '"' {
			quote = r
			out.WriteByte(' ')
		} else {
			out.WriteRune(r)
		}
	}
	clean := safeRedirect.ReplaceAllString(out.String(), " ")
	redirect := strings.Contains(clean, ">")
	if searchPrefix.MatchString(cmd) && !strings.ContainsAny(cmd, ";\r\n") && !strings.Contains(cmd, "&&") && !strings.Contains(cmd, "||") && !redirect {
		return false
	}
	if redirect {
		return true
	}
	for _, re := range mutations {
		if re.MatchString(cmd) {
			return true
		}
	}
	return false
}

func allowedPatch(raw, cwd string, cfg core.Config) bool {
	all := headers.FindAllStringSubmatch(raw, -1)
	if len(all) == 0 {
		return false
	}
	for _, match := range all {
		rel, ok := safeRelative(cwd, match[1])
		if !ok {
			return false
		}
		matched := false
		for _, pattern := range cfg.AllowedRootPaths {
			pattern = strings.ToLower(strings.ReplaceAll(pattern, `\`, "/"))
			name := strings.ToLower(rel)
			if !strings.Contains(pattern, "/") {
				name = path.Base(name)
			}
			if ok, _ := path.Match(pattern, name); ok {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func command(input any) string {
	switch v := input.(type) {
	case string:
		return v
	case map[string]any:
		if s, ok := v["command"].(string); ok {
			return s
		}
		if s, ok := v["cmd"].(string); ok {
			return s
		}
	}
	return ""
}

func matches(model string, patterns []string) bool {
	model = strings.ToLower(model)
	for _, p := range patterns {
		if p != "" && strings.Contains(model, strings.ToLower(p)) {
			return true
		}
	}
	return false
}

func roleKind(name string, cfg core.Config) string {
	switch name {
	case "coder", "coder_deep":
		return "coder"
	case "explorer":
		return "readonly"
	case "code_reviewer", "task_reviewer", "task-reviewer", "reviewer":
		return "reviewer"
	}
	return cfg.Roles[name].Kind
}
