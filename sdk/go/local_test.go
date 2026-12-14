package lelu

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// recordEngine writes what `lelu-mcp start` records in LELU_HOME.
func recordEngine(t *testing.T, home, url string, pid int, key string) {
	t.Helper()
	runtime := fmt.Sprintf(`{"url":%q,"pid":%d,"startedAt":"2026-01-01T00:00:00.000Z"}`+"\n", url, pid)
	if err := os.WriteFile(filepath.Join(home, "engine.json"), []byte(runtime), 0o600); err != nil {
		t.Fatal(err)
	}
	if key != "" {
		if err := os.WriteFile(filepath.Join(home, "engine.key"), []byte(key+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// deadPID returns the PID of a process that has exited.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func TestDiscoverLocalEngine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LELU_HOME", home)

	if _, ok := DiscoverLocalEngine(); ok {
		t.Fatal("nothing recorded: want no engine")
	}

	recordEngine(t, home, "http://127.0.0.1:53124", os.Getpid(), "local-key")
	got, ok := DiscoverLocalEngine()
	if !ok || got.BaseURL != "http://127.0.0.1:53124" || got.APIKey != "local-key" {
		t.Fatalf("got %+v, %v", got, ok)
	}

	// Keyless engine (LELU_DEV_INSECURE).
	if err := os.Remove(filepath.Join(home, "engine.key")); err != nil {
		t.Fatal(err)
	}
	got, ok = DiscoverLocalEngine()
	if !ok || got.APIKey != "" {
		t.Fatalf("keyless: got %+v, %v", got, ok)
	}

	// The file survives a crash: a dead PID is no engine.
	recordEngine(t, home, "http://127.0.0.1:53124", deadPID(t), "local-key")
	if got, ok := DiscoverLocalEngine(); ok {
		t.Fatalf("dead engine: got %+v", got)
	}

	for _, bad := range []string{`not json`, `{"url":"","pid":1}`, `{"url":"http://x"}`, `{"url":"http://x","pid":-1}`} {
		if err := os.WriteFile(filepath.Join(home, "engine.json"), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, ok := DiscoverLocalEngine(); ok {
			t.Fatalf("%s: got %+v", bad, got)
		}
	}
}

func TestNewClient_UsesDiscoveredEngine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LELU_HOME", home)
	recordEngine(t, home, "http://127.0.0.1:53124/", os.Getpid(), "local-key")

	c := NewClient(ClientConfig{})
	if c.baseURL != "http://127.0.0.1:53124" || c.apiKey != "local-key" {
		t.Fatalf("zero config: got %s %q", c.baseURL, c.apiKey)
	}

	// An explicit key is kept; only the URL comes from discovery.
	c = NewClient(ClientConfig{APIKey: "mine"})
	if c.baseURL != "http://127.0.0.1:53124" || c.apiKey != "mine" {
		t.Fatalf("explicit key: got %s %q", c.baseURL, c.apiKey)
	}

	// An explicit BaseURL wins, and the discovered key is not attached to it.
	c = NewClient(ClientConfig{BaseURL: "http://custom:9090"})
	if c.baseURL != "http://custom:9090" || c.apiKey != "" {
		t.Fatalf("explicit URL: got %s %q", c.baseURL, c.apiKey)
	}
	c = NewClient(ClientConfig{BaseURL: LeluCloudURL, APIKey: "cloud"})
	if c.baseURL != LeluCloudURL || c.apiKey != "cloud" {
		t.Fatalf("cloud: got %s %q", c.baseURL, c.apiKey)
	}

	// Go reads no LELU_BASE_URL / LELU_API_KEY.
	t.Setenv("LELU_BASE_URL", "http://from-env:1")
	t.Setenv("LELU_API_KEY", "from-env")
	c = NewClient(ClientConfig{})
	if c.baseURL != "http://127.0.0.1:53124" || c.apiKey != "local-key" {
		t.Fatalf("env must not apply: got %s %q", c.baseURL, c.apiKey)
	}

	// No live engine: the local default, never the cloud.
	recordEngine(t, home, "http://127.0.0.1:53124", deadPID(t), "local-key")
	c = NewClient(ClientConfig{APIKey: "k"})
	if c.baseURL != "http://localhost:8080" || c.apiKey != "k" {
		t.Fatalf("no engine: got %s %q", c.baseURL, c.apiKey)
	}
}

// A zero-config client reaches a running engine recorded in LELU_HOME the
// way lelu-mcp records it.
func TestRealEngine_ZeroConfigDiscovery(t *testing.T) {
	e := startEngine(t)
	home := t.TempDir()
	t.Setenv("LELU_HOME", home)
	recordEngine(t, home, e.URL, e.PID, itAgentKey)

	c := NewClient(ClientConfig{})
	if c.baseURL != e.URL {
		t.Fatalf("want the recorded engine %s, got %s", e.URL, c.baseURL)
	}
	d, err := c.Authorize(context.Background(), AuthorizeRequest{Tool: "read_issue", Actor: itActor, Confidence: ptr(0.95)})
	if err != nil {
		t.Fatalf("authorize via discovered engine: %v", err)
	}
	if !d.Allowed() {
		t.Fatalf("want allowed, got %+v", d)
	}
}
