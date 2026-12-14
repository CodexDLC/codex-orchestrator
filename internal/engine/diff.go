package engine

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// safeRelative rejects traversal and symlink escapes, including when a new file does not exist yet.
func safeRelative(root, raw string) (string, bool) {
	if root == "" {
		return "", false
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	raw = strings.Trim(strings.TrimSpace(raw), `"`)
	for _, part := range strings.Split(strings.ReplaceAll(raw, `\`, "/"), "/") {
		if part == ".." {
			return "", false
		}
	}
	target := raw
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, filepath.FromSlash(strings.ReplaceAll(target, `\`, "/")))
	}
	target, err = filepath.Abs(target)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	probe := target
	for {
		resolved, e := filepath.EvalSymlinks(probe)
		if e == nil {
			inside, e := filepath.Rel(root, resolved)
			if e != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
				return "", false
			}
			break
		}
		if !os.IsNotExist(e) {
			return "", false
		}
		next := filepath.Dir(probe)
		if next == probe {
			return "", false
		}
		probe = next
	}
	return filepath.ToSlash(rel), true
}

func sensitive(rel string) bool {
	parts := strings.Split(strings.ToLower(strings.ReplaceAll(rel, `\`, "/")), "/")
	for _, name := range parts {
		for _, p := range []string{".env", ".env.*", "*.env", "*.key", "*.pem", "*.pfx", "*.p12", "*secret*", "*token*", "auth.json", "credentials*"} {
			if ok, _ := path.Match(p, name); ok {
				return true
			}
		}
	}
	return false
}

func sensitiveTarget(root, rel string) bool {
	if sensitive(rel) {
		return true
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return false
	}
	target, err := filepath.Rel(root, resolved)
	return err == nil && sensitive(target)
}

func git(cwd string, args ...string) ([]byte, error) {
	if cwd == "" {
		return nil, fmt.Errorf("working directory is missing")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = cwd
	return cmd.Output()
}

func gitRoot(cwd string) (string, error) {
	b, err := git(cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return filepath.Clean(strings.TrimSpace(string(b))), nil
}

func snapshot(cwd string) (map[string]string, error) {
	root, err := gitRoot(cwd)
	if err != nil {
		return nil, err
	}
	raw, err := git(root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	parts := strings.Split(string(raw), "\x00")
	out := make(map[string]string)
	for i := 0; i < len(parts); i++ {
		entry := parts[i]
		if len(entry) < 4 {
			continue
		}
		status, file := entry[:2], entry[3:]
		if strings.ContainsAny(status, "RC") && i+1 < len(parts) {
			previous := parts[i+1]
			i++
			if sensitive(previous) {
				continue
			}
		}
		rel, ok := safeRelative(root, file)
		if !ok || sensitiveTarget(root, rel) {
			continue
		}
		filename := filepath.Join(root, filepath.FromSlash(rel))
		info, readErr := os.Stat(filename)
		if os.IsNotExist(readErr) {
			out[rel] = status + ":deleted"
			continue
		}
		if readErr != nil {
			return nil, readErr
		}
		if info.Size() > 512*1024 {
			out[rel] = fmt.Sprintf("%s:large:%d:%d", status, info.Size(), info.ModTime().UnixNano())
			continue
		}
		data, readErr := os.ReadFile(filename)
		if readErr != nil {
			return nil, readErr
		}
		sum := sha256.Sum256(data)
		out[rel] = fmt.Sprintf("%s:%x", status, sum)
	}
	return out, nil
}

func capture(s *state, cwd, raw string) {
	// Build absolute patch paths from the same physical directory as safeRelative.
	// CI workspaces may use /var aliases or Windows short directory names.
	if cwd == "" {
		return
	}
	cwd, err := filepath.Abs(cwd)
	if err != nil {
		return
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return
	}
	root := s.BaselineRoot
	if root == "" {
		root = cwd
	}
	indexes := headers.FindAllStringSubmatchIndex(raw, -1)
	for i := 0; i < len(indexes); i++ {
		m := indexes[i]
		if strings.HasPrefix(raw[m[0]:], "*** Move to:") {
			continue
		}
		name := raw[m[2]:m[3]]
		moveTo := ""
		endIndex := i + 1
		if endIndex < len(indexes) && strings.HasPrefix(raw[indexes[endIndex][0]:], "*** Move to:") {
			move := indexes[endIndex]
			targetName := raw[move[2]:move[3]]
			if _, ok := safeRelative(cwd, targetName); !ok {
				i++
				continue
			}
			targetPath := targetName
			if !filepath.IsAbs(targetPath) {
				targetPath = filepath.Join(cwd, filepath.FromSlash(strings.ReplaceAll(targetName, `\`, "/")))
			}
			var ok bool
			moveTo, ok = safeRelative(root, targetPath)
			if !ok || sensitiveTarget(root, moveTo) {
				i++
				continue
			}
			i++
			endIndex++
		}
		if _, ok := safeRelative(cwd, name); !ok {
			continue
		}
		absolute := name
		if !filepath.IsAbs(absolute) {
			absolute = filepath.Join(cwd, filepath.FromSlash(strings.ReplaceAll(name, `\`, "/")))
		}
		rel, ok := safeRelative(root, absolute)
		if !ok || sensitiveTarget(root, rel) {
			continue
		}
		end := len(raw)
		if endIndex < len(indexes) {
			end = indexes[endIndex][0]
		}
		section := raw[m[0]:end]
		if !contains(s.Files, rel) {
			s.Files = append(s.Files, rel)
		}
		if moveTo != "" && !contains(s.Files, moveTo) {
			s.Files = append(s.Files, moveTo)
		}
		used := 0
		for _, p := range s.Patches {
			used += utf8.RuneCountInString(p.Text)
		}
		if used < 20000 {
			s.Patches = append(s.Patches, patch{File: rel, MoveTo: moveTo, Text: limit(section, 20000-used)})
		}
	}
}

func contains(items []string, name string) bool {
	for _, item := range items {
		if item == name {
			return true
		}
	}
	return false
}
func limit(text string, n int) string {
	r := []rune(text)
	if n < 0 {
		n = 0
	}
	if len(r) > n {
		return string(r[:n])
	}
	return text
}

func reviewContext(cwd string, s *state, max int, language string) string {
	if s == nil || max <= 0 {
		return ""
	}
	files := append([]string(nil), s.Files...)
	root, err := gitRoot(cwd)
	if err == nil && s.BaselineRoot != "" && filepath.Clean(root) != filepath.Clean(s.BaselineRoot) {
		err = fmt.Errorf("working directory belongs to another repository")
	}
	var current map[string]string
	if err == nil {
		current, err = snapshot(root)
	}
	if err == nil && s.Baseline != nil && (s.ShellChanged || len(files) == 0) {
		keys := map[string]bool{}
		for k := range s.Baseline {
			keys[k] = true
		}
		for k := range current {
			keys[k] = true
		}
		var names []string
		for k := range keys {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, name := range names {
			if current[name] != s.Baseline[name] && !contains(files, name) {
				files = append(files, name)
			}
		}
	}
	var sections []string
	if err != nil || s.BaselineError || s.Baseline == nil {
		sections = append(sections, "Git diff unavailable for this working directory.")
	}
	if root == "" {
		root = cwd
	}
	if len(files) > 0 {
		sections = append(sections, "[Task-scoped diff] Changed files: "+strings.Join(files, ", "))
	}
	for _, rel := range files {
		if _, ok := safeRelative(root, rel); !ok || sensitiveTarget(root, rel) {
			continue
		}
		_, dirty := s.Baseline[rel]
		for _, p := range s.Patches {
			if p.MoveTo == rel {
				if _, sourceDirty := s.Baseline[p.File]; sourceDirty {
					dirty = true
				}
			}
		}
		if dirty || s.BaselineError || s.Baseline == nil {
			found := false
			for _, p := range s.Patches {
				if p.File == rel || p.MoveTo == rel {
					sections = append(sections, p.Text)
					found = true
				}
			}
			if !found {
				sections = append(sections, "--- "+rel+" (prior changes; current-round diff unavailable) ---")
			}
			continue
		}
		if err != nil {
			for _, p := range s.Patches {
				if p.File == rel || p.MoveTo == rel {
					sections = append(sections, p.Text)
				}
			}
			continue
		}
		if strings.HasPrefix(current[rel], "??:") {
			f, readErr := os.Open(filepath.Join(root, filepath.FromSlash(rel)))
			var body []byte
			if readErr == nil {
				body, readErr = io.ReadAll(io.LimitReader(f, 8000))
				f.Close()
			}
			if readErr == nil && !strings.ContainsRune(string(body), 0) {
				sections = append(sections, "--- "+rel+" (new file) ---\n"+limit(string(body), 2000))
			}
			continue
		}
		data, diffErr := git(root, "--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "HEAD", "--", rel)
		if diffErr != nil {
			sections = append(sections, "--- "+rel+" (git diff unavailable) ---")
			continue
		}
		if len(data) > 0 {
			sections = append(sections, string(data))
		}
	}
	text := strings.Join(sections, "\n\n")
	if utf8.RuneCountInString(text) > max {
		suffix := "\n... [diff truncated]"
		if language == "ru" {
			suffix = "\n... [дифф обрезан]"
		}
		if utf8.RuneCountInString(suffix) >= max {
			return limit(suffix, max)
		}
		return limit(text, max-utf8.RuneCountInString(suffix)) + suffix
	}
	return text
}
