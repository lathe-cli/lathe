package render

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/lathe-cli/lathe/pkg/config"
)

func TestSkillDirectoryRejectsSymlinks(t *testing.T) {
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "acmectl"}}
	type scenario struct {
		name  string
		root  string
		setup func(t *testing.T, outside string) (canary string, expectEntries int)
	}
	cases := []scenario{
		{
			name: "parent symlink missing child",
			root: filepath.Join("skills", "acmectl"),
			setup: func(t *testing.T, outside string) (string, int) {
				testutil.NoError(t, os.Symlink(outside, "skills"))
				return "", 0
			},
		},
		{
			name: "parent symlink existing owned child",
			root: filepath.Join("skills", "acmectl"),
			setup: func(t *testing.T, outside string) (string, int) {
				child := filepath.Join(outside, "acmectl")
				testutil.NoError(t, os.MkdirAll(child, 0o755))
				testutil.NoError(t, os.WriteFile(filepath.Join(child, skillOwnerFile), []byte("owned\n"), 0o644))
				canary := filepath.Join(child, "canary.txt")
				testutil.NoError(t, os.WriteFile(canary, []byte("keep"), 0o644))
				testutil.NoError(t, os.Symlink(outside, "skills"))
				return canary, 1
			},
		},
		{
			name: "nested top parent symlink",
			root: filepath.Join("custom", "skills", "acmectl"),
			setup: func(t *testing.T, outside string) (string, int) {
				child := filepath.Join(outside, "skills", "acmectl")
				testutil.NoError(t, os.MkdirAll(child, 0o755))
				testutil.NoError(t, os.WriteFile(filepath.Join(child, skillOwnerFile), []byte("owned\n"), 0o644))
				canary := filepath.Join(child, "canary.txt")
				testutil.NoError(t, os.WriteFile(canary, []byte("keep"), 0o644))
				testutil.NoError(t, os.Symlink(outside, "custom"))
				return canary, 1
			},
		},
		{
			name: "nested inner parent symlink",
			root: filepath.Join("custom", "skills", "acmectl"),
			setup: func(t *testing.T, outside string) (string, int) {
				testutil.NoError(t, os.MkdirAll("custom", 0o755))
				testutil.NoError(t, os.Symlink(outside, filepath.Join("custom", "skills")))
				return "", 0
			},
		},
		{
			name: "dangling parent symlink",
			root: filepath.Join("skills", "acmectl"),
			setup: func(t *testing.T, outside string) (string, int) {
				testutil.NoError(t, os.Symlink(filepath.Join(outside, "missing"), "skills"))
				return "", 0
			},
		},
		{
			name: "target directory symlink with owner marker",
			root: filepath.Join("skills", "acmectl"),
			setup: func(t *testing.T, outside string) (string, int) {
				testutil.NoError(t, os.MkdirAll("skills", 0o755))
				testutil.NoError(t, os.WriteFile(filepath.Join(outside, skillOwnerFile), []byte("owned\n"), 0o644))
				canary := filepath.Join(outside, "canary.txt")
				testutil.NoError(t, os.WriteFile(canary, []byte("keep"), 0o644))
				testutil.NoError(t, os.Symlink(outside, filepath.Join("skills", "acmectl")))
				return canary, 2
			},
		},
		{
			name: "dangling target directory symlink",
			root: filepath.Join("skills", "acmectl"),
			setup: func(t *testing.T, outside string) (string, int) {
				testutil.NoError(t, os.MkdirAll("skills", 0o755))
				testutil.NoError(t, os.Symlink(filepath.Join(outside, "missing"), filepath.Join("skills", "acmectl")))
				return "", 0
			},
		},
		{
			name: "owner marker symlink",
			root: filepath.Join("skills", "acmectl"),
			setup: func(t *testing.T, outside string) (string, int) {
				target := filepath.Join("skills", "acmectl")
				testutil.NoError(t, os.MkdirAll(target, 0o755))
				markerTarget := filepath.Join(outside, "marker.txt")
				testutil.NoError(t, os.WriteFile(markerTarget, []byte("external"), 0o644))
				testutil.NoError(t, os.Symlink(markerTarget, filepath.Join(target, skillOwnerFile)))
				localCanary := filepath.Join(target, "local-canary.txt")
				testutil.NoError(t, os.WriteFile(localCanary, []byte("keep"), 0o644))
				return localCanary, 1
			},
		},
		{
			name: "owner marker directory",
			root: filepath.Join("skills", "acmectl"),
			setup: func(t *testing.T, outside string) (string, int) {
				target := filepath.Join("skills", "acmectl")
				testutil.NoError(t, os.MkdirAll(filepath.Join(target, skillOwnerFile), 0o755))
				localCanary := filepath.Join(target, "local-canary.txt")
				testutil.NoError(t, os.WriteFile(localCanary, []byte("keep"), 0o644))
				return localCanary, 0
			},
		},
	}

	entryPoints := []struct {
		name string
		run  func(root string) error
	}{
		{
			name: "ValidateSkillDirectoryWithInclude",
			run: func(root string) error {
				return ValidateSkillDirectoryWithInclude(root, manifest, nil, SkillInclude{})
			},
		},
		{
			name: "RenderSkillDirectory",
			run: func(root string) error {
				return RenderSkillDirectory(root, manifest, nil)
			},
		},
		{
			name: "RenderSkillDirectoryWithInclude",
			run: func(root string) error {
				return RenderSkillDirectoryWithInclude(root, manifest, nil, SkillInclude{})
			},
		},
	}

	for _, tc := range cases {
		for _, ep := range entryPoints {
			t.Run(tc.name+"/"+ep.name, func(t *testing.T) {
				project := t.TempDir()
				outside := t.TempDir()
				t.Chdir(project)
				canary, wantEntries := tc.setup(t, outside)

				err := ep.run(tc.root)
				testutil.Require(t, err != nil, "expected error for %s via %s", tc.name, ep.name)

				entries, readErr := os.ReadDir(outside)
				testutil.NoError(t, readErr)
				testutil.Require(t, len(entries) == wantEntries, "outside directory changed: got %d entries, want %d", len(entries), wantEntries)
				if canary != "" {
					data, readErr := os.ReadFile(canary)
					testutil.NoError(t, readErr)
					testutil.Require(t, string(data) == "keep", "canary changed: %q", string(data))
				}
			})
		}
	}
}

func TestSkillDirectoryRejectsSymlinksAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	child := filepath.Join(outside, "acmectl")
	testutil.NoError(t, os.MkdirAll(child, 0o755))
	testutil.NoError(t, os.WriteFile(filepath.Join(child, skillOwnerFile), []byte("owned\n"), 0o644))
	canary := filepath.Join(child, "canary.txt")
	testutil.NoError(t, os.WriteFile(canary, []byte("keep"), 0o644))
	testutil.NoError(t, os.Symlink(outside, filepath.Join(dir, "skills")))

	err := RenderSkillDirectory(filepath.Join(dir, "skills", "acmectl"), &config.Manifest{CLI: config.CLIInfo{Name: "acmectl"}}, nil)
	testutil.Require(t, err != nil, "expected absolute parent symlink to be rejected")
	data, readErr := os.ReadFile(canary)
	testutil.NoError(t, readErr)
	testutil.Require(t, string(data) == "keep", "canary changed: %q", string(data))
}

func TestWriteSkillDirectoryRejectsSymlinksBeforeMkdirTempOrRemove(t *testing.T) {
	project := t.TempDir()
	outside := t.TempDir()
	t.Chdir(project)

	child := filepath.Join(outside, "acmectl")
	testutil.NoError(t, os.MkdirAll(child, 0o755))
	testutil.NoError(t, os.WriteFile(filepath.Join(child, skillOwnerFile), []byte("owned\n"), 0o644))
	canary := filepath.Join(child, "canary.txt")
	testutil.NoError(t, os.WriteFile(canary, []byte("keep"), 0o644))
	testutil.NoError(t, os.Symlink(outside, "skills"))

	err := writeSkillDirectory(filepath.Join("skills", "acmectl"), map[string]skillFile{
		"SKILL.md": newSkillFile("body\n"),
	})
	testutil.Require(t, err != nil, "expected writeSkillDirectory to reject parent symlink")

	entries, readErr := os.ReadDir(outside)
	testutil.NoError(t, readErr)
	testutil.Require(t, len(entries) == 1, "outside directory modified: %d entries", len(entries))
	data, readErr := os.ReadFile(canary)
	testutil.NoError(t, readErr)
	testutil.Require(t, string(data) == "keep", "canary changed: %q", string(data))
}

func TestOutputWriteRejectsSkillSymlinks(t *testing.T) {
	t.Run("parent symlink introduced before Write", func(t *testing.T) {
		chdirWithGoMod(t)
		outside := t.TempDir()
		child := filepath.Join(outside, "demo")
		testutil.NoError(t, os.MkdirAll(child, 0o755))
		testutil.NoError(t, os.WriteFile(filepath.Join(child, skillOwnerFile), []byte("owned\n"), 0o644))
		canary := filepath.Join(child, "canary.txt")
		testutil.NoError(t, os.WriteFile(canary, []byte("keep"), 0o644))

		var output Output
		manifest := &config.Manifest{CLI: config.CLIInfo{Name: "demo"}}
		testutil.NoError(t, output.Module("api", "api", nil))
		testutil.NoError(t, output.Skill(filepath.Join("skills", "demo"), manifest, nil, SkillInclude{}, false))

		testutil.NoError(t, os.Symlink(outside, "skills"))
		err := output.Write()
		testutil.Require(t, err != nil, "Output.Write accepted parent symlink")

		data, readErr := os.ReadFile(canary)
		testutil.NoError(t, readErr)
		testutil.Require(t, string(data) == "keep", "canary changed: %q", string(data))
		entries, readErr := os.ReadDir(outside)
		testutil.NoError(t, readErr)
		testutil.Require(t, len(entries) == 1, "outside directory modified: %d entries", len(entries))
		if _, statErr := os.Stat("internal/generated"); !os.IsNotExist(statErr) {
			t.Fatalf("Output.Write wrote generated files before rejecting skill symlink: %v", statErr)
		}
	})

	t.Run("RenderSkillBundlePackage rejects parent symlink", func(t *testing.T) {
		chdirWithGeneratedRoot(t)
		outside := t.TempDir()
		child := filepath.Join(outside, "demo")
		testutil.NoError(t, os.MkdirAll(child, 0o755))
		testutil.NoError(t, os.WriteFile(filepath.Join(child, "SKILL.md"), []byte("external\n"), 0o644))
		testutil.NoError(t, os.Symlink(outside, "skills"))

		err := RenderSkillBundlePackage(filepath.Join("skills", "demo"), "demo")
		testutil.Require(t, err != nil, "RenderSkillBundlePackage accepted symlinked parent")
	})

	t.Run("legacy bundle cleanup fails closed when skills parent is symlink", func(t *testing.T) {
		chdirWithGoMod(t)
		outside := t.TempDir()
		child := filepath.Join(outside, "demo")
		testutil.NoError(t, os.MkdirAll(child, 0o755))
		testutil.NoError(t, os.WriteFile(filepath.Join(child, skillOwnerFile), []byte("owned\n"), 0o644))
		testutil.NoError(t, os.WriteFile(filepath.Join(child, "SKILL.md"), []byte("user edited\n"), 0o644))
		testutil.NoError(t, os.Symlink(outside, "skills"))

		testutil.NoError(t, os.MkdirAll(filepath.Join(SkillBundleDir, "demo"), 0o755))
		testutil.NoError(t, os.WriteFile(filepath.Join(SkillBundleDir, "skillbundle_gen.go"), []byte(generatedMarker+"\n\npackage skillbundle\n\nconst Root = \"demo\"\n"), 0o644))
		testutil.NoError(t, os.WriteFile(filepath.Join(SkillBundleDir, "demo/SKILL.md"), []byte("user edited\n"), 0o644))

		err := RemoveSkillBundlePackage()
		testutil.Require(t, err != nil, "legacy bundle removal trusted symlinked skills directory")
		data, readErr := os.ReadFile(filepath.Join(SkillBundleDir, "demo/SKILL.md"))
		testutil.NoError(t, readErr)
		testutil.Require(t, string(data) == "user edited\n", "user edited bundle file was deleted")
	})
}
