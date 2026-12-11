package config

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestExamples(t *testing.T) {
	t.Parallel()

	configExample, allowExample, err := Examples()
	if err != nil {
		t.Fatal(err)
	}
	defaults := Defaults()
	checkExampleKeys(t, configExample, defaults)
	checkExampleKeys(t, allowExample, ApprovalAdditions{})

	var decoded Config
	if _, err = toml.Decode(configExample, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, defaults) {
		t.Errorf("decoded example = %#v, want %#v", decoded, defaults)
	}

	dir := t.TempDir()
	wantSettings, wantAdditions, err := LoadApproval(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "config.toml"), []byte(configExample), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "allow.toml"), []byte(allowExample), 0o600); err != nil {
		t.Fatal(err)
	}
	settings, additions, err := LoadApproval(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(settings, wantSettings) ||
		!slices.Equal(additions.BashAllowlist, wantAdditions.BashAllowlist) ||
		!slices.EqualFunc(additions.BashExactApprovals, wantAdditions.BashExactApprovals, slices.Equal[[]string]) {
		t.Errorf("loaded approval settings = %+v, %+v, want %+v, %+v", settings, additions, wantSettings, wantAdditions)
	}
}

func checkExampleKeys(t *testing.T, example string, defaults any) {
	t.Helper()

	assignment := regexp.MustCompile(`^(# )?([a-z_]+) = (.+)$`)
	lines := strings.Split(example, "\n")
	found := make(map[string]bool)
	for i, line := range lines {
		match := assignment.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		key := match[2]
		if _, exists := found[key]; exists {
			t.Errorf("duplicate assignment for %s", key)
		}
		found[key] = match[1] != ""
		if i == 0 || !strings.HasPrefix(lines[i-1], "# ") || assignment.MatchString(lines[i-1]) {
			t.Errorf("missing comment above %s", key)
		}
	}
	defaultsValue := reflect.ValueOf(defaults)
	for i := range defaultsValue.NumField() {
		field := defaultsValue.Type().Field(i)
		key, _, _ := strings.Cut(field.Tag.Get("toml"), ",")
		commented, exists := found[key]
		value := defaultsValue.Field(i)
		wantCommented := value.Kind() == reflect.Pointer && value.IsNil()
		if !exists || commented != wantCommented {
			t.Errorf("%s assignment present = %t, commented = %t, want present and commented = %t", key, exists, commented, wantCommented)
		}
		delete(found, key)
	}
	if len(found) != 0 {
		t.Errorf("unexpected example keys: %v", found)
	}
}
