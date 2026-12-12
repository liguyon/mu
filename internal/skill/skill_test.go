package skill_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/skill"
)

func TestSkillDiscovery(t *testing.T) {
	t.Parallel()
	workspace, user := t.TempDir(), t.TempDir()
	project := filepath.Join(workspace, ".mu", "skills")
	projectGuide := writeSkill(t, project, "guide", "---\ndescription: Project guide\n---\nProject body")
	userGuide := writeSkill(t, user, "guide", "---\ndescription: User guide\n---\nUser body")
	reserved := writeSkill(t, project, "reload", "Reserved command body")
	hidden := writeSkill(t, user, "hidden", "---\ndescription: Private guide\nindex: false\n---\nHidden body")
	writeSkill(t, user, "example", "Plain markdown")

	registry := skill.New(workspace, user)
	entries, warnings, err := registry.Scan()
	if err != nil {
		t.Fatal(err)
	}
	want := []skill.Entry{{Name: "example"}, {Name: "guide", Description: "Project guide"}}
	if !slices.Equal(entries, want) {
		t.Errorf("index = %+v, want %+v", entries, want)
	}
	completions, err := registry.Entries()
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, skill.Entry{Name: "hidden", Description: "Private guide"})
	if !slices.Equal(completions, want) {
		t.Errorf("completion entries = %+v, want %+v", completions, want)
	}
	if len(warnings) != 2 {
		t.Errorf("warnings = %q, want two collisions", warnings)
	}
	for _, parts := range [][]string{{projectGuide, userGuide}, {reserved, "built-in"}} {
		if !slices.ContainsFunc(warnings, func(warning string) bool {
			return strings.Contains(warning, parts[0]) && strings.Contains(warning, parts[1])
		}) {
			t.Errorf("warnings %q lack a collision containing %q", warnings, parts)
		}
	}
	checkBody(t, registry, "guide", projectGuide, "Project body")
	checkBody(t, registry, "hidden", hidden, "Hidden body")
	if _, _, err := registry.SkillBody("reload"); err == nil {
		t.Error("reserved name resolved to a skill")
	}
}

func TestSkillFrontmatter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		frontmatter string
		invalid     bool
	}{
		{name: "100 characters", frontmatter: "description: " + strings.Repeat("é", 100)},
		{name: "101 characters", frontmatter: "description: " + strings.Repeat("é", 101), invalid: true},
		{name: "quoted description", frontmatter: `description: "Run: the example"`},
		{name: "multiline description", frontmatter: "description: |\n  first\n  second", invalid: true},
		{name: "wrong description type", frontmatter: "description: [first, second]", invalid: true},
		{name: "wrong index type", frontmatter: `index: "false"`, invalid: true},
		{name: "wrong resources type", frontmatter: "resources: template.md", invalid: true},
		{name: "resource outside the skill", frontmatter: "resources: [../template.md]", invalid: true},
		{name: "bad syntax", frontmatter: "description: [unfinished", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			workspace, user := t.TempDir(), t.TempDir()
			path := writeSkill(t, user, "example", "---\n"+tc.frontmatter+"\n---\nBody")
			entries, _, err := skill.New(workspace, user).Scan()
			if tc.invalid {
				if err == nil || !strings.Contains(err.Error(), path) {
					t.Errorf("Scan error = %v, want an error naming %s", err, path)
				}
				return
			}
			if err != nil || len(entries) != 1 {
				t.Fatalf("Scan = (%+v, %v), want one entry", entries, err)
			}
			want := strings.Trim(strings.TrimPrefix(tc.frontmatter, "description: "), `"`)
			if entries[0].Description != want {
				t.Errorf("description = %q, want %q", entries[0].Description, want)
			}
		})
	}
}

func TestSkillBodyLoadsAtInvocation(t *testing.T) {
	t.Parallel()
	workspace, user := t.TempDir(), t.TempDir()
	project := filepath.Join(workspace, ".mu", "skills")
	original := writeSkill(t, user, "guide", "---\ndescription: Original\n---\nOriginal body")
	registry := skill.New(workspace, user)
	entries, _, err := registry.Scan()
	if err != nil {
		t.Fatal(err)
	}
	writeSkill(t, user, "guide", "---\ndescription: Edited\n---\nEdited body")
	checkBody(t, registry, "guide", original, "Edited body")
	shadow := writeSkill(t, project, "guide", "Project body")
	checkBody(t, registry, "guide", shadow, "Project body")
	added := writeSkill(t, user, "fresh", "New body")
	checkBody(t, registry, "fresh", added, "New body")
	if want := []skill.Entry{{Name: "guide", Description: "Original"}}; !slices.Equal(entries, want) {
		t.Errorf("original index = %+v, want %+v", entries, want)
	}
}

func TestSkillBodyStaysWithinItsRoot(t *testing.T) {
	t.Parallel()
	workspace, parent := t.TempDir(), t.TempDir()
	user := filepath.Join(parent, "skills")
	outside := writeSkill(t, parent, "outside", "Unrelated content")
	inside := writeSkill(t, user, "inside", "Skill content")
	link := filepath.Join(user, "link")
	if err := os.Symlink(filepath.Dir(outside), link); err != nil {
		t.Fatal(err)
	}
	registry := skill.New(workspace, user)
	checkBody(t, registry, "inside", inside, "Skill content")
	for _, name := range []string{"missing", "link", "../outside", filepath.Dir(outside)} {
		if _, body, err := registry.SkillBody(name); err == nil || body != "" {
			t.Errorf("SkillBody(%q) = (%q, %v), want an error and no body", name, body, err)
		}
	}
}

func TestSkillResourcesStayWithinTheWinningSkill(t *testing.T) {
	t.Parallel()
	workspace, user := t.TempDir(), t.TempDir()
	const manifest = "---\nresources: [templates/ticket.md, linked.md, missing.md, templates, large.md, binary.md]\n---\nGuide"
	userBody := writeSkill(t, user, "guide", manifest)
	directory := filepath.Dir(userBody)
	templateDir := filepath.Join(directory, "templates")
	if err := os.Mkdir(templateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"templates/ticket.md": "Issue template",
		"private.md":          "Undeclared file",
		"large.md":            strings.Repeat("x", 256*1024+1),
		"binary.md":           "binary\x00content",
	}
	for path, content := range files {
		if err := os.WriteFile(filepath.Join(directory, path), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSkill(t, user, "sibling", "Private sibling content")
	if err := os.Symlink("../sibling/SKILL.md", filepath.Join(directory, "linked.md")); err != nil {
		t.Fatal(err)
	}
	registry := skill.New(workspace, user)
	const resource = "templates/ticket.md"
	if gotDir, got, err := registry.ReadSkill("guide", resource); err != nil || got != files[resource] || gotDir != directory {
		t.Fatalf("ReadSkill = (%q, %q, %v), want the user template", gotDir, got, err)
	}
	for _, path := range []string{
		"linked.md", "missing.md", "private.md", "templates", "large.md", "binary.md",
		"/templates/ticket.md", "./templates/ticket.md", "templates/../private.md", "../sibling/SKILL.md",
	} {
		if _, got, err := registry.ReadSkill("guide", path); err == nil || got != "" {
			t.Errorf("ReadSkill(%q) returned content or no error", path)
		}
	}

	project := filepath.Join(workspace, ".mu", "skills")
	writeSkill(t, project, "guide", manifest)
	if _, got, err := registry.ReadSkill("guide", resource); err == nil || got != "" {
		t.Error("resource missing from project skill fell back to the user skill")
	}
}

func checkBody(t *testing.T, registry *skill.Registry, name, path, want string) {
	t.Helper()
	dir, body, err := registry.SkillBody(name)
	if err != nil || dir != filepath.Dir(path) || body != want {
		t.Errorf("SkillBody(%q) = (%q, %q, %v), want (%q, %q, nil)", name, dir, body, err, filepath.Dir(path), want)
	}
}

func writeSkill(t *testing.T, root, name, contents string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
