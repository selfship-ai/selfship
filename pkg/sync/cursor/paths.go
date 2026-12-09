package cursor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Paths holds resolved Cursor storage locations.
type Paths struct {
	UserDir          string
	GlobalDB         string
	WorkspaceStorage string
	ProjectsDir      string
}

// DefaultPaths resolves Cursor storage paths for the current OS and user.
func DefaultPaths() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("cursor paths: home dir: %w", err)
	}

	userDir, err := cursorUserDir(home)
	if err != nil {
		return Paths{}, err
	}

	return Paths{
		UserDir:          userDir,
		GlobalDB:         filepath.Join(userDir, "globalStorage", "state.vscdb"),
		WorkspaceStorage: filepath.Join(userDir, "workspaceStorage"),
		ProjectsDir:      filepath.Join(home, ".cursor", "projects"),
	}, nil
}

func cursorUserDir(home string) (string, error) {
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Cursor", "User"), nil
	case "linux":
		return filepath.Join(home, ".config", "Cursor", "User"), nil
	case "windows":
		appData := os.Getenv("APPDATA")
		if appData == "" {
			return "", fmt.Errorf("cursor paths: APPDATA not set")
		}
		return filepath.Join(appData, "Cursor", "User"), nil
	default:
		return "", fmt.Errorf("cursor paths: unsupported GOOS %q", runtime.GOOS)
	}
}

// AgentTranscriptsDir returns the agent-transcripts directory for a workspace path.
func (p Paths) AgentTranscriptsDir(workspacePath string) string {
	sanitized := SanitizeWorkspacePath(workspacePath)
	return filepath.Join(p.ProjectsDir, sanitized, "agent-transcripts")
}

// SanitizeWorkspacePath converts an absolute path to Cursor's project dir name.
// e.g. /Users/rabbit/workspace/selfship.ai/learn → Users-rabbit-workspace-selfship-ai-learn
func SanitizeWorkspacePath(absPath string) string {
	clean := filepath.Clean(absPath)
	clean = strings.TrimPrefix(clean, string(filepath.Separator))
	clean = strings.ReplaceAll(clean, string(filepath.Separator), "-")
	clean = strings.ReplaceAll(clean, ".", "-")
	return clean
}

// WorkspaceEntry maps a workspace storage hash to a project folder path.
type WorkspaceEntry struct {
	Hash   string
	Folder string
}

// ListWorkspaces scans workspaceStorage for workspace.json mappings.
func (p Paths) ListWorkspaces() ([]WorkspaceEntry, error) {
	entries, err := os.ReadDir(p.WorkspaceStorage)
	if err != nil {
		return nil, fmt.Errorf("cursor paths: list workspaces: %w", err)
	}

	var out []WorkspaceEntry
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		wsJSON := filepath.Join(p.WorkspaceStorage, e.Name(), "workspace.json")
		folder, err := parseWorkspaceJSON(wsJSON)
		if err != nil || folder == "" {
			continue
		}
		out = append(out, WorkspaceEntry{Hash: e.Name(), Folder: folder})
	}
	return out, nil
}

type workspaceJSON struct {
	Folder    string `json:"folder"`
	Workspace string `json:"workspace"`
}

func parseWorkspaceJSON(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var ws workspaceJSON
	if err := json.Unmarshal(data, &ws); err != nil {
		return "", err
	}
	uri := ws.Folder
	if uri == "" {
		uri = ws.Workspace
	}
	return fileURIToPath(uri), nil
}

func fileURIToPath(uri string) string {
	if strings.HasPrefix(uri, "file://") {
		p := strings.TrimPrefix(uri, "file://")
		if runtime.GOOS == "windows" && len(p) > 2 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		return filepath.Clean(p)
	}
	return ""
}

// FindWorkspaceHash returns the workspace storage hash for a project path.
func (p Paths) FindWorkspaceHash(projectPath string) (string, error) {
	abs, err := filepath.Abs(projectPath)
	if err != nil {
		return "", err
	}
	workspaces, err := p.ListWorkspaces()
	if err != nil {
		return "", err
	}
	for _, ws := range workspaces {
		if filepath.Clean(ws.Folder) == abs {
			return ws.Hash, nil
		}
	}
	return "", fmt.Errorf("cursor paths: no workspace hash for %q", abs)
}

// WorkspaceDB returns the state.vscdb path for a workspace hash.
func (p Paths) WorkspaceDB(hash string) string {
	return filepath.Join(p.WorkspaceStorage, hash, "state.vscdb")
}
