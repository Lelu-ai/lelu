package server

import (
	"reflect"
	"strings"
	"testing"
)

func TestExpandSafeArgs(t *testing.T) {
	policy := func() map[string]interface{} {
		return map[string]interface{}{
			"path":      "/tmp/lelu-sandbox/{original}",
			"sandboxed": true,
			"nested":    map[string]interface{}{"files": []interface{}{"a/{original}", 1}},
		}
	}
	safe := policy()
	got := expandSafeArgs(safe, map[string]interface{}{"path": "conf/app.yaml"}, nil, "write_config_prod")
	want := map[string]interface{}{
		"path":      "/tmp/lelu-sandbox/conf_app.yaml",
		"sandboxed": true,
		"nested":    map[string]interface{}{"files": []interface{}{"a/conf_app.yaml", 1}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if !reflect.DeepEqual(safe, policy()) {
		t.Errorf("the policy's safe_args were modified: %v", safe)
	}
	if expandSafeArgs(nil, nil, nil, "x") != nil {
		t.Error("nil safe_args should stay nil")
	}
}

func TestOriginalName(t *testing.T) {
	cases := []struct {
		name     string
		args     map[string]interface{}
		resource map[string]string
		action   string
		want     string
	}{
		{"argument wins over resource", map[string]interface{}{"path": "a.txt"}, map[string]string{"id": "b.txt"}, "w", "a.txt"},
		{"resource id", nil, map[string]string{"id": "app.yaml"}, "w", "app.yaml"},
		{"falls back to the action", nil, nil, "write_config_prod", "write_config_prod"},
		{"a non-string argument is skipped", map[string]interface{}{"path": 7}, nil, "w", "w"},
		{"cannot climb out", map[string]interface{}{"path": "../../etc/passwd"}, nil, "w", "etc_passwd"},
		{"cannot climb out on Windows", map[string]interface{}{"path": `..\..\Windows\x`}, nil, "w", "Windows_x"},
		{"dots alone name nothing", map[string]interface{}{"path": ".."}, nil, "w", "w"},
		{"no control characters", map[string]interface{}{"path": "a\x00b\nc"}, nil, "w", "a_b_c"},
		{"nothing usable", nil, nil, "..", "unnamed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := originalName(c.args, c.resource, c.action); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
	long := originalName(map[string]interface{}{"path": strings.Repeat("d/", 500) + "end.txt"}, nil, "w")
	if len(long) > maxOriginalNameLen || !strings.HasSuffix(long, "end.txt") {
		t.Errorf("long name: %d bytes, %q", len(long), long)
	}
}
