package skills

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// InstalledSkill is a skill the person already has in an agent's skills folder.
type InstalledSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// skillRoots are the agents' user-level skill folders, relative to home.
var skillRoots = []string{
	".claude/skills",
	".cursor/skills",
	".codex/skills",
	".agents/skills",
	".hermes/skills",
	".config/goose/skills",
	".openhands/skills",
}

const (
	maxInstalled          = 300
	maxInstalledDescRunes = 200
	maxSkillDepth         = 4
)

// Installed reads SKILL.md front matter from the agents' skill folders under
// home. A missing folder is skipped. Names are unique; the first one wins.
func Installed(home string) []InstalledSkill {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []InstalledSkill
	for _, rel := range skillRoots {
		root := filepath.Join(home, rel)
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if path != root && strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				if depth(root, path) > maxSkillDepth {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Name() != "SKILL.md" {
				return nil
			}
			name, desc := readFrontMatter(path)
			if name == "" || seen[name] {
				return nil
			}
			seen[name] = true
			out = append(out, InstalledSkill{Name: name, Description: clip(desc, maxInstalledDescRunes)})
			return nil
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if len(out) > maxInstalled {
		out = out[:maxInstalled]
	}
	return out
}

func depth(root, path string) int {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." {
		return 0
	}
	return strings.Count(rel, string(os.PathSeparator)) + 1
}

// readFrontMatter returns name and description from a SKILL.md header.
// It reads plain values and folded (>, >-) or literal (|) blocks.
func readFrontMatter(path string) (string, string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	if !strings.HasPrefix(s, "---\n") {
		return "", ""
	}
	end := strings.Index(s[4:], "\n---")
	if end < 0 {
		return "", ""
	}
	lines := strings.Split(s[4:4+end], "\n")
	var name, desc string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		key, value, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(line, " ") {
			continue
		}
		value = strings.TrimSpace(value)
		if value == ">" || value == ">-" || value == "|" || value == "|-" || value == "" {
			var parts []string
			for i+1 < len(lines) && (strings.HasPrefix(lines[i+1], " ") || strings.HasPrefix(lines[i+1], "\t")) {
				i++
				parts = append(parts, strings.TrimSpace(lines[i]))
			}
			value = strings.Join(parts, " ")
		}
		value = strings.Trim(value, `"'`)
		switch strings.TrimSpace(key) {
		case "name":
			name = value
		case "description":
			desc = value
		}
	}
	return strings.TrimSpace(name), strings.TrimSpace(desc)
}
