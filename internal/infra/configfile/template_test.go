package configfile

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	toml "github.com/pelletier/go-toml/v2"

	"awarer/internal/domain/config"
	"awarer/internal/domain/configref"
)

// templateAssignments returns, per "section.key", the commented default
// assignment line Template renders for that key (comment marker removed).
func templateAssignments(t *testing.T) map[string]string {
	t.Helper()
	data, err := Template()
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]map[string]bool{}
	for _, s := range configref.Sections() {
		keys[s.Name] = map[string]bool{}
		for _, f := range s.Fields {
			keys[s.Name][f.Key] = true
		}
	}
	out := map[string]string{}
	section := ""
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.Trim(line, "[]")
			continue
		}
		body, ok := strings.CutPrefix(line, "# ")
		if !ok {
			continue
		}
		key, _, ok := strings.Cut(body, " = ")
		if !ok || !keys[section][key] {
			continue
		}
		if prev, dup := out[section+"."+key]; dup {
			t.Fatalf("template renders [%s].%s twice: %q and %q", section, key, prev, body)
		}
		out[section+"."+key] = body
	}
	return out
}

func overlayOf(t *testing.T, layer config.Layer, src string) NamedOverlay {
	t.Helper()
	o, err := DecodeOverlay([]byte(src))
	if err != nil {
		t.Fatalf("decoding %q: %v", src, err)
	}
	return NamedOverlay{Layer: layer, Overlay: o}
}

// TestTemplateDefaultLinesActivateOneAtATime uncomments each default assignment on
// its own, under its section, as a local layer. Each must decode and validate as an
// override of exactly that key, to the documented default value and type. An
// array-of-tables key also keeps an example of its nonempty table form.
func TestTemplateDefaultLinesActivateOneAtATime(t *testing.T) {
	lines := templateAssignments(t)
	for _, s := range configref.Sections() {
		for _, f := range s.Fields {
			name := s.Name + "." + f.Key
			line, rendered := lines[name]
			if f.Default.DeclaredByTables() && !strings.Contains(s.Example, "[["+name+"]]") {
				t.Errorf("array-of-tables [%s].%s has no example block", s.Name, f.Key)
			}
			if !rendered {
				t.Errorf("template has no commented default line for [%s].%s", s.Name, f.Key)
				continue
			}
			src := "[" + s.Name + "]\n" + line + "\n"
			cfg, origins, err := Compose([]NamedOverlay{overlayOf(t, config.LayerLocal, src)})
			if err != nil {
				t.Errorf("activating %q does not load: %v", src, err)
				continue
			}
			for k, l := range config.OriginsFrom(cfg, config.LayerLocal) {
				if l != config.LayerDefault {
					t.Errorf("activating %q changed %s away from its default", src, k)
				}
			}
			for k, l := range origins {
				want := config.LayerDefault
				if k == name {
					want = config.LayerLocal
				}
				if l != want {
					t.Errorf("activating %q: origin of %s = %v, want %v", src, k, l, want)
				}
			}
		}
	}
}

// TestUntouchedTemplateSetsNothing proves the generated scaffold, as written, is a
// layer that sets no key: alone it is the product defaults, and above a populated
// shared layer it overrides nothing.
func TestUntouchedTemplateSetsNothing(t *testing.T) {
	data, err := Template()
	if err != nil {
		t.Fatal(err)
	}
	_, origins, err := Compose([]NamedOverlay{overlayOf(t, config.LayerLocal, string(data))})
	if err != nil {
		t.Fatalf("untouched template does not load: %v", err)
	}
	for k, l := range origins {
		if l != config.LayerDefault {
			t.Errorf("untouched template sets %s (origin %v)", k, l)
		}
	}

	shared := overlayOf(t, config.LayerShared, "[scope]\nextra_excludes = [\"x\"]\n[hashing]\ntrust_mode = \"strict\"\n")
	cfg, origins, err := Compose([]NamedOverlay{shared, overlayOf(t, config.LayerLocal, string(data))})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Scope.ExtraExcludes, []string{"x"}) || origins["scope.extra_excludes"] != config.LayerShared ||
		cfg.Hashing.TrustMode.String() != "strict" || origins["hashing.trust_mode"] != config.LayerShared {
		t.Errorf("untouched local template overrode the shared layer: %v %v", cfg.Scope.ExtraExcludes, origins)
	}
}

// TestTemplateEmptyListClearsLowerLayer activates the rendered empty-list default in
// a higher layer: it replaces a populated lower-layer list with [] and is attributed
// to the higher layer, distinct from omitting the key.
func TestTemplateEmptyListClearsLowerLayer(t *testing.T) {
	line := templateAssignments(t)["scope.extra_excludes"]
	if line != "extra_excludes = []" {
		t.Fatalf("scope.extra_excludes template line = %q", line)
	}
	shared := overlayOf(t, config.LayerShared, "[scope]\nextra_excludes = [\"x\", \"y\"]\n")
	cfg, origins, err := Compose([]NamedOverlay{shared, overlayOf(t, config.LayerLocal, "[scope]\n"+line+"\n")})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Scope.ExtraExcludes) != 0 || origins["scope.extra_excludes"] != config.LayerLocal {
		t.Errorf("empty local list did not clear shared list: %v origin %v", cfg.Scope.ExtraExcludes, origins["scope.extra_excludes"])
	}
	cfg, origins, err = Compose([]NamedOverlay{shared, overlayOf(t, config.LayerLocal, "[scope]\n")})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Scope.ExtraExcludes, []string{"x", "y"}) || origins["scope.extra_excludes"] != config.LayerShared {
		t.Errorf("omitted local key changed shared list: %v origin %v", cfg.Scope.ExtraExcludes, origins["scope.extra_excludes"])
	}
}

// TestTemplateEmptyTableListsClearLowerLayer activates the rendered empty
// validation and required_env assignments in a higher layer: each clears populated
// lower-layer tables and is attributed to the higher layer.
func TestTemplateEmptyTableListsClearLowerLayer(t *testing.T) {
	lines := templateAssignments(t)
	shared := overlayOf(t, config.LayerShared, `
[[run.validation]]
name = "check"
argv = ["go", "test"]
cwd = "."
unobserved_dirs = ["target"]

[[run.required_env]]
argv = ["go", "test"]
cwd = "."
names = ["GOFLAGS"]
`)
	base, _, err := Compose([]NamedOverlay{shared})
	if err != nil || len(base.Run.Validation) != 1 || len(base.Run.RequiredEnv) != 1 {
		t.Fatalf("shared fixture: %v %+v", err, base.Run)
	}
	for key, count := range map[string]func(config.Config) int{
		"run.validation":   func(c config.Config) int { return len(c.Run.Validation) },
		"run.required_env": func(c config.Config) int { return len(c.Run.RequiredEnv) },
	} {
		line := lines[key]
		cfg, origins, err := Compose([]NamedOverlay{shared, overlayOf(t, config.LayerLocal, "[run]\n"+line+"\n")})
		if err != nil {
			t.Errorf("activating %q over shared tables: %v", line, err)
			continue
		}
		if count(cfg) != 0 || origins[key] != config.LayerLocal {
			t.Errorf("%q left %d entries, origin %v; want 0 from local", line, count(cfg), origins[key])
		}
	}
}

// TestTemplateDefaultLinesKeepTheirTOMLType decodes representative rendered lines
// as TOML: enum, byte size, duration, and "off" are strings; int, bool, and lists
// keep their own types. It checks the decoded type, not the encoder's quoting style.
func TestTemplateDefaultLinesKeepTheirTOMLType(t *testing.T) {
	lines := templateAssignments(t)
	for key, want := range map[string]any{
		"hashing.trust_mode":               "normal",
		"hashing.max_file_size":            "50MiB",
		"run.ttl":                          "7d",
		"doctor.watched_root_warning_size": "off",
		"scope.symlink_max_depth":          int64(16),
		"scope.use_gitignore":              false,
		"run.env_allowlist":                []any{"CI", "NODE_ENV"},
		"run.extra_effect_roots":           []any{},
		"run.validation":                   []any{},
		"run.required_env":                 []any{},
	} {
		var doc map[string]any
		if err := toml.Unmarshal([]byte(lines[key]), &doc); err != nil {
			t.Errorf("%s template line %q is not TOML: %v", key, lines[key], err)
			continue
		}
		_, leaf, _ := strings.Cut(key, ".")
		if got := doc[leaf]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s template line %q decodes to %#v, want %#v", key, lines[key], got, want)
		}
	}
}
