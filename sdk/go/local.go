package lelu

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// LocalEngine is a Lelu engine that `npx lelu-mcp start` is running on this
// machine, as recorded in its LELU_HOME (default ~/.lelu).
type LocalEngine struct {
	// BaseURL is the engine's address, e.g. http://127.0.0.1:53124 (the
	// port is random per start).
	BaseURL string
	// APIKey is the per-install agent key from engine.key. Empty when the
	// engine runs without one.
	APIKey string
}

// localEngineRuntime is engine.json, written by lelu-mcp while its engine runs.
type localEngineRuntime struct {
	URL string `json:"url"`
	PID int    `json:"pid"`
}

// leluHome is LELU_HOME, else ~/.lelu, as lelu-mcp resolves it.
func leluHome() string {
	if h := os.Getenv("LELU_HOME"); h != "" {
		return h
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".lelu")
}

// DiscoverLocalEngine finds the engine `npx lelu-mcp start` is running on this
// machine. It reads engine.json and engine.key in LELU_HOME (default ~/.lelu)
// and reports false when no engine is recorded or the recorded process is no
// longer running, since the file survives a crash.
//
// NewClient calls it when ClientConfig.BaseURL is empty, as the TypeScript and
// Python SDKs do.
func DiscoverLocalEngine() (LocalEngine, bool) {
	home := leluHome()
	if home == "" {
		return LocalEngine{}, false
	}
	raw, err := os.ReadFile(filepath.Join(home, "engine.json"))
	if err != nil {
		return LocalEngine{}, false
	}
	var rt localEngineRuntime
	if err := json.Unmarshal(raw, &rt); err != nil {
		return LocalEngine{}, false
	}
	url := strings.TrimSpace(rt.URL)
	if url == "" || rt.PID <= 0 || !processAlive(rt.PID) {
		return LocalEngine{}, false
	}

	info := LocalEngine{BaseURL: url}
	// The engine may run keyless (LELU_DEV_INSECURE), so a missing key file
	// is not an error.
	if key, err := os.ReadFile(filepath.Join(home, "engine.key")); err == nil {
		info.APIKey = strings.TrimSpace(string(key))
	}
	return info, true
}
