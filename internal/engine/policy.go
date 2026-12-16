package engine

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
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
	regexp.MustCompile(`(?i)\b(pip|pip3|uv\s+pip|uv|poetry|npm|pnpm|yarn|bun|cargo|composer|gem)\s+(install|i|uninstall|add|remove|upgrade|require)\b`),
	regexp.MustCompile(`(?i)\bgo\s+get\b`),
	regexp.MustCompile(`(?i)\bdotnet\s+add\b`),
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

func pathMatchesPatterns(rel string, patterns []string) bool {
	rel = strings.ToLower(strings.ReplaceAll(rel, `\`, "/"))
	base := path.Base(rel)
	for _, pattern := range patterns {
		p := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(pattern), `\`, "/"))
		if p == "" {
			continue
		}
		if !strings.Contains(p, "/") {
			if ok, _ := path.Match(p, base); ok {
				return true
			}
			continue
		}
		if strings.HasPrefix(p, "**/") {
			sub := strings.TrimPrefix(p, "**/")
			if ok, _ := path.Match(sub, rel); ok {
				return true
			}
			for i := 0; i < len(rel); i++ {
				if rel[i] == '/' {
					if ok, _ := path.Match(sub, rel[i+1:]); ok {
						return true
					}
				}
			}
			continue
		}
		if ok, _ := path.Match(p, rel); ok {
			return true
		}
	}
	return false
}

func pathAllowedForLead(rel string, cfg core.Config) bool {
	if pathMatchesPatterns(rel, cfg.DeniedRootPaths) {
		return false
	}
	return pathMatchesPatterns(rel, cfg.AllowedRootPaths)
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
		if !pathAllowedForLead(rel, cfg) {
			return false
		}
	}
	return true
}

func tokenizeShell(cmd string) ([]string, bool) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	var quote rune
	escaped := false
	for _, r := range cmd {
		if quote != 0 {
			if escaped {
				cur.WriteRune(r)
				escaped = false
				continue
			}
			if r == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if r == quote {
				quote = 0
				continue
			}
			cur.WriteRune(r)
			continue
		}
		switch r {
		case '\'', '"':
			quote = r
			inToken = true
		case ' ', '\t':
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if quote != 0 || escaped {
		return nil, false
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, true
}

func allowedLeadShell(cmd, cwd string, cfg core.Config) bool {
	if strings.ContainsAny(cmd, ";|><`\r\n") || strings.Contains(cmd, "&&") || strings.Contains(cmd, "||") || strings.Contains(cmd, "$(") {
		return false
	}
	tokens, ok := tokenizeShell(strings.TrimSpace(cmd))
	if !ok || len(tokens) < 2 {
		return false
	}
	verb := strings.ToLower(tokens[0])
	isSinglePathOp := false
	isRename := false
	isNewItem := false
	switch verb {
	case "rm", "remove-item", "ri":
		isSinglePathOp = true
	case "new-item", "ni":
		isSinglePathOp = true
		isNewItem = true
	case "rename-item", "rni":
		isRename = true
	case "mv", "cp", "move-item", "copy-item", "mi", "cpi":
	default:
		return false
	}

	var sources []string
	var dest string
	var newName string
	itemType := ""
	for i := 1; i < len(tokens); i++ {
		tok := tokens[i]
		if strings.HasPrefix(tok, "-") {
			low := strings.ToLower(tok)
			switch low {
			case "-f", "-i", "-v", "-r", "-rf", "-force", "-recurse":
			case "-erroraction", "-ea":
				if i+1 >= len(tokens) {
					return false
				}
				i++
			case "-itemtype":
				if !isNewItem || i+1 >= len(tokens) {
					return false
				}
				i++
				itemType = strings.ToLower(tokens[i])
				if itemType != "file" && itemType != "directory" {
					return false
				}
			case "-path", "-literalpath":
				if i+1 >= len(tokens) {
					return false
				}
				i++
				sources = append(sources, tokens[i])
			case "-destination":
				if isSinglePathOp || isRename || i+1 >= len(tokens) || dest != "" {
					return false
				}
				i++
				dest = tokens[i]
			case "-newname":
				if !isRename || i+1 >= len(tokens) || newName != "" {
					return false
				}
				i++
				newName = tokens[i]
			default:
				return false
			}
			continue
		}
		sources = append(sources, tok)
	}

	if isSinglePathOp {
		if len(sources) == 0 || dest != "" || newName != "" {
			return false
		}
	} else if isRename {
		if newName == "" && len(sources) == 2 {
			newName = sources[1]
			sources = sources[:1]
		}
		if len(sources) != 1 || newName == "" {
			return false
		}
		if !strings.ContainsAny(newName, `/\`) {
			dir := filepath.Dir(filepath.FromSlash(strings.ReplaceAll(sources[0], `\`, "/")))
			if dir != "." && dir != "" {
				dest = filepath.Join(dir, newName)
			} else {
				dest = newName
			}
		} else {
			dest = newName
		}
	} else {
		if dest == "" {
			if len(sources) < 2 {
				return false
			}
			dest = sources[len(sources)-1]
			sources = sources[:len(sources)-1]
		}
		if len(sources) == 0 {
			return false
		}
	}

	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		return false
	}
	absCwd, err = filepath.EvalSymlinks(absCwd)
	if err != nil {
		return false
	}

	errDisallowed := errors.New("disallowed")
	checkDirContents := func(dirAbs string) bool {
		err := filepath.WalkDir(dirAbs, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.Type()&os.ModeSymlink != 0 {
				return errDisallowed
			}
			if d.IsDir() {
				return nil
			}
			rel, ok := safeRelative(absCwd, p)
			if !ok || !pathAllowedForLead(rel, cfg) {
				return errDisallowed
			}
			return nil
		})
		return err == nil
	}

	for _, src := range sources {
		rel, ok := safeRelative(absCwd, src)
		if !ok || pathMatchesPatterns(rel, cfg.DeniedRootPaths) {
			return false
		}
		full := filepath.Join(absCwd, filepath.FromSlash(rel))
		info, statErr := os.Lstat(full)
		if statErr == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return false
			}
			if info.IsDir() {
				if !checkDirContents(full) {
					return false
				}
				continue
			}
			if !pathAllowedForLead(rel, cfg) {
				return false
			}
			continue
		}
		if isNewItem && itemType == "directory" {
			continue
		}
		if !pathAllowedForLead(rel, cfg) {
			return false
		}
	}

	if dest != "" {
		rel, ok := safeRelative(absCwd, dest)
		if !ok || pathMatchesPatterns(rel, cfg.DeniedRootPaths) {
			return false
		}
		full := filepath.Join(absCwd, filepath.FromSlash(rel))
		info, statErr := os.Lstat(full)
		if statErr == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return false
			}
			if !info.IsDir() && !pathAllowedForLead(rel, cfg) {
				return false
			}
		} else {
			// Destination does not exist yet: allow directory move target if single source is an existing dir, otherwise require allowed file path.
			srcIsDir := false
			if len(sources) == 1 {
				if sRel, sOK := safeRelative(absCwd, sources[0]); sOK {
					if sInfo, sErr := os.Lstat(filepath.Join(absCwd, filepath.FromSlash(sRel))); sErr == nil && sInfo.IsDir() {
						srcIsDir = true
					}
				}
			}
			if !srcIsDir && !pathAllowedForLead(rel, cfg) {
				return false
			}
		}
	}
	return true
}

func splitShellSegments(cmd string) []string {
	var segments []string
	var cur strings.Builder
	var quote rune
	escaped := false
	runes := []rune(cmd)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if quote != 0 {
			cur.WriteRune(r)
			if escaped {
				escaped = false
			} else if r == '\\' && quote == '"' {
				escaped = true
			} else if r == quote {
				quote = 0
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			cur.WriteRune(r)
			continue
		}
		if r == ';' || r == '\n' || r == '\r' || r == '|' {
			segments = append(segments, cur.String())
			cur.Reset()
			if r == '|' && i+1 < len(runes) && runes[i+1] == '|' {
				i++
			}
			continue
		}
		if r == '&' && i+1 < len(runes) && runes[i+1] == '&' {
			segments = append(segments, cur.String())
			cur.Reset()
			i++
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		segments = append(segments, cur.String())
	}
	return segments
}

func hasPositionalPackageArg(args []string, valueFlags map[string]bool) bool {
	skipNext := false
	for _, a := range args {
		if skipNext {
			skipNext = false
			continue
		}
		if strings.HasPrefix(a, "-") {
			low := strings.ToLower(a)
			if valueFlags[low] && !strings.Contains(low, "=") {
				skipNext = true
			}
			continue
		}
		return true
	}
	return false
}

func depInstallCommand(cmd string) bool {
	if searchPrefix.MatchString(cmd) && !strings.ContainsAny(cmd, ";|\r\n") && !strings.Contains(cmd, "&&") {
		return false
	}
	pipValueFlags := map[string]bool{
		"-r": true, "--requirement": true, "-c": true, "--constraint": true,
		"-e": true, "--editable": true, "-t": true, "--target": true,
		"-i": true, "--index-url": true, "--extra-index-url": true,
	}
	jsValueFlags := map[string]bool{"--prefix": true, "--cwd": true, "--filter": true, "-f": true}
	for _, seg := range splitShellSegments(cmd) {
		tokens, ok := tokenizeShell(strings.TrimSpace(seg))
		if !ok || len(tokens) == 0 {
			continue
		}
		words := make([]string, len(tokens))
		for i, t := range tokens {
			words[i] = strings.ToLower(t)
		}
		// python -m pip install ...
		if len(words) >= 4 && (words[0] == "python" || words[0] == "python3" || words[0] == "py") && words[1] == "-m" && words[2] == "pip" {
			words = words[2:]
		}
		// uv pip install ...
		if len(words) >= 3 && words[0] == "uv" && words[1] == "pip" {
			words = words[1:]
		}
		switch words[0] {
		case "pip", "pip3":
			if len(words) >= 2 && words[1] == "install" && hasPositionalPackageArg(words[2:], pipValueFlags) {
				return true
			}
		case "uv", "poetry", "cargo":
			if len(words) >= 2 && words[1] == "add" && hasPositionalPackageArg(words[2:], nil) {
				return true
			}
		case "npm", "pnpm", "bun":
			if len(words) >= 2 && (words[1] == "add" || words[1] == "install" || words[1] == "i") {
				if hasPositionalPackageArg(words[2:], jsValueFlags) {
					return true
				}
			}
		case "yarn":
			if len(words) >= 2 && words[1] == "add" && hasPositionalPackageArg(words[2:], jsValueFlags) {
				return true
			}
		case "go":
			if len(words) >= 2 && words[1] == "get" && hasPositionalPackageArg(words[2:], nil) {
				return true
			}
		case "composer":
			if len(words) >= 2 && words[1] == "require" && hasPositionalPackageArg(words[2:], nil) {
				return true
			}
		case "gem":
			if len(words) >= 2 && words[1] == "install" && hasPositionalPackageArg(words[2:], nil) {
				return true
			}
		case "dotnet":
			if len(words) >= 4 && words[1] == "add" {
				for idx := 2; idx < len(words)-1; idx++ {
					if words[idx] == "package" {
						return true
					}
				}
			}
		}
	}
	return false
}

func isGuardedAgent(agentType string, cfg core.Config) bool {
	low := strings.ToLower(strings.TrimSpace(agentType))
	if low == "" {
		return false
	}
	for _, prefix := range cfg.GuardedAgentPrefixes {
		p := strings.ToLower(strings.TrimSpace(prefix))
		if p != "" && strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}

func promptAllowsGuarded(prompt string, cfg core.Config) bool {
	low := strings.ToLower(prompt)
	if strings.Contains(low, "/allow-swarm") {
		return true
	}
	for _, prefix := range cfg.GuardedAgentPrefixes {
		stem := strings.TrimRight(strings.ToLower(strings.TrimSpace(prefix)), "-_:")
		if stem == "" {
			continue
		}
		pat := regexp.MustCompile(`(?i)(^|[^a-zа-яё0-9_])` + regexp.QuoteMeta(stem) + `([^a-zа-яё0-9_]|$)`)
		if pat.MatchString(prompt) {
			return true
		}
	}
	return false
}

func spawnedAgentType(toolName string, input any) string {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "spawn_agent", "invoke_subagent", "agent":
	default:
		return ""
	}
	m, ok := input.(map[string]any)
	if !ok {
		return ""
	}
	for _, key := range []string{"agent_type", "subagent_type", "TypeName", "type_name"} {
		if s, ok := m[key].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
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
	case "executor", "specialist", "expert", "coder", "coder_deep", "coder_expert":
		return "coder"
	case "researcher", "explorer":
		return "readonly"
	case "reviewer", "code_reviewer", "task_reviewer", "task-reviewer":
		return "reviewer"
	}
	if kind := cfg.Roles[name].Kind; kind == "worker" {
		return "coder"
	} else {
		return kind
	}
}
