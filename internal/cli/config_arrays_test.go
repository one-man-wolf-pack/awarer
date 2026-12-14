package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// jsonData decodes a config JSON envelope's data object, keeping each field raw so
// a test can tell [] from null from an absent field.
func jsonData(t *testing.T, stdout string) map[string]json.RawMessage {
	t.Helper()
	var env struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("decoding %q: %v", stdout, err)
	}
	return env.Data
}

func rawField(t *testing.T, obj map[string]json.RawMessage, path ...string) (json.RawMessage, bool) {
	t.Helper()
	cur := obj
	for i, p := range path {
		raw, ok := cur[p]
		if !ok {
			return nil, false
		}
		if i == len(path)-1 {
			return raw, true
		}
		cur = nil
		if err := json.Unmarshal(raw, &cur); err != nil {
			t.Fatalf("%v: %v", path[:i+1], err)
		}
	}
	return nil, false
}

// TestConfigValidateJSONNoFilesHasEmptyLayers pins the valid no-config-files result:
// layers is the required empty array, not null.
func TestConfigValidateJSONNoFilesHasEmptyLayers(t *testing.T) {
	root := initProject(t)
	code, stdout, stderr := run("config", "validate", "--json", "--root", root)
	if code != int(ExitSuccess) {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	data := jsonData(t, stdout)
	if raw, ok := rawField(t, data, "layers"); !ok || string(raw) != "[]" {
		t.Errorf("layers = %s (present %v), want []", raw, ok)
	}
	if raw, _ := rawField(t, data, "valid"); string(raw) != "true" {
		t.Errorf("valid = %s", raw)
	}
}

// TestConfigEffectiveJSONEmptyListsAreArrays checks that every empty required list
// slot of the effective view is encoded as [], and that populated values keep their
// order and origin.
func TestConfigEffectiveJSONEmptyListsAreArrays(t *testing.T) {
	root := initProject(t)
	code, stdout, stderr := run("config", "effective", "--json", "--root", root)
	if code != int(ExitSuccess) {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	data := jsonData(t, stdout)
	for _, path := range [][]string{
		{"scope", "extra_excludes"},
		{"history", "extra_excludes"},
		{"run", "extra_excludes"},
		{"run", "extra_effect_roots"},
		{"run", "validation"},
		{"run", "required_env"},
	} {
		if raw, ok := rawField(t, data, path...); !ok || string(raw) != "[]" {
			t.Errorf("%v = %s (present %v), want []", path, raw, ok)
		}
	}

	// Explicit empty lists in a layer replace defaults and are still arrays.
	if err := os.WriteFile(filepath.Join(root, "awa.toml"), []byte("[run]\nenv_allowlist = []\ndefault_scope = [\"src\", \"lib\"]\n[checkpoint]\nhash_only_patterns = []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = run("config", "effective", "--json", "--root", root)
	if code != int(ExitSuccess) {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	data = jsonData(t, stdout)
	for _, path := range [][]string{{"run", "env_allowlist"}, {"checkpoint", "hash_only_patterns"}} {
		if raw, ok := rawField(t, data, path...); !ok || string(raw) != "[]" {
			t.Errorf("%v = %s (present %v), want []", path, raw, ok)
		}
	}
	raw, _ := rawField(t, data, "run", "default_scope")
	var scope []string
	if err := json.Unmarshal(raw, &scope); err != nil || !slices.Equal(scope, []string{"src", "lib"}) {
		t.Errorf("populated run.default_scope = %s, want [src lib] in order", raw)
	}
	for key, want := range map[string]string{"run.env_allowlist": `"shared"`, "run.default_scope": `"shared"`, "scope.extra_excludes": `"default"`} {
		if raw, _ := rawField(t, data, "origins", key); string(raw) != want {
			t.Errorf("origin of %s = %s, want %s", key, raw, want)
		}
	}
}

// TestConfigJSONRejectsBadConfigWithoutPayload confirms malformed TOML and an
// unknown key keep their config-error classification and emit no success document.
func TestConfigJSONRejectsBadConfigWithoutPayload(t *testing.T) {
	for name, body := range map[string]string{
		"malformed": "[scope\n",
		"unknown":   "[scope]\nbogus = 1\n",
	} {
		root := initProject(t)
		if err := os.WriteFile(filepath.Join(root, "awa.toml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, sub := range []string{"validate", "effective"} {
			code, stdout, _ := run("config", sub, "--json", "--root", root)
			if code != int(ExitConfigError) || stdout != "" {
				t.Errorf("%s config %s: exit %d stdout %q, want %d and empty stdout", name, sub, code, stdout, ExitConfigError)
			}
		}
	}
}
