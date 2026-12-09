package render

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestSkillBundleUpgradesLegacyBundleWithoutOwnershipManifest(t *testing.T) {
	t.Run("with owned skill directory", func(t *testing.T) {
		chdirWithGoMod(t)
		testutil.NoError(t, os.MkdirAll("skills/demo/references", 0o755))
		testutil.NoError(t, os.WriteFile("skills/demo/.lathe-skill", []byte("generated\n"), 0o644))
		testutil.NoError(t, os.WriteFile("skills/demo/SKILL.md", []byte("skill\n"), 0o644))
		testutil.NoError(t, os.WriteFile("skills/demo/references/api.md", []byte("api\n"), 0o644))

		testutil.NoError(t, os.MkdirAll(filepath.Join(SkillBundleDir, "demo/references"), 0o755))
		testutil.NoError(t, os.WriteFile(filepath.Join(SkillBundleDir, "skillbundle_gen.go"), []byte(generatedMarker+"\n\npackage skillbundle\n\nconst Root = \"demo\"\n"), 0o644))
		testutil.NoError(t, os.WriteFile(filepath.Join(SkillBundleDir, "demo/SKILL.md"), []byte("skill\n"), 0o644))
		testutil.NoError(t, os.WriteFile(filepath.Join(SkillBundleDir, "demo/references/api.md"), []byte("api\n"), 0o644))

		extra := filepath.Join(SkillBundleDir, "demo/references/user.md")
		testutil.NoError(t, os.WriteFile(extra, []byte("user\n"), 0o644))
		if err := RenderSkillBundlePackage("skills/demo", "demo"); err == nil || !strings.Contains(err.Error(), "user.md") {
			t.Fatalf("legacy extra file accepted: %v", err)
		}
		testutil.NoError(t, os.Remove(extra))

		edited := filepath.Join(SkillBundleDir, "demo/SKILL.md")
		testutil.NoError(t, os.WriteFile(edited, []byte("edited\n"), 0o644))
		if err := RenderSkillBundlePackage("skills/demo", "demo"); err == nil || !strings.Contains(err.Error(), "SKILL.md") {
			t.Fatalf("legacy edited file accepted: %v", err)
		}
		testutil.NoError(t, os.WriteFile(edited, []byte("skill\n"), 0o644))

		testutil.NoError(t, RenderSkillBundlePackage("skills/demo", "demo"))
		if _, err := os.Stat(filepath.Join(SkillBundleDir, "demo", bundleOwnerFile)); err != nil {
			t.Fatalf("missing ownership manifest after upgrade: %v", err)
		}
	})

	t.Run("without skill directory on disk", func(t *testing.T) {
		chdirWithGoMod(t)
		testutil.NoError(t, os.MkdirAll(filepath.Join(SkillBundleDir, "demo/references"), 0o755))
		testutil.NoError(t, os.WriteFile(filepath.Join(SkillBundleDir, "skillbundle_gen.go"), []byte(generatedMarker+"\n\npackage skillbundle\n\nconst Root = \"demo\"\n"), 0o644))
		testutil.NoError(t, os.WriteFile(filepath.Join(SkillBundleDir, "demo/SKILL.md"), []byte("skill\n"), 0o644))
		testutil.NoError(t, os.WriteFile(filepath.Join(SkillBundleDir, "demo/references/api.md"), []byte("api\n"), 0o644))

		bad := filepath.Join(SkillBundleDir, "demo/user.go")
		testutil.NoError(t, os.WriteFile(bad, []byte("package user\n"), 0o644))
		if err := RemoveSkillBundlePackage(); err == nil || !strings.Contains(err.Error(), "user.go") {
			t.Fatalf("legacy non-skill file accepted: %v", err)
		}
		testutil.NoError(t, os.Remove(bad))
		testutil.NoError(t, RemoveSkillBundlePackage())
	})

	t.Run("fails closed when existing skill directory is not lathe-owned", func(t *testing.T) {
		chdirWithGoMod(t)
		testutil.NoError(t, os.MkdirAll("skills/demo", 0o755))
		testutil.NoError(t, os.WriteFile("skills/demo/SKILL.md", []byte("skill\n"), 0o644))
		testutil.NoError(t, os.MkdirAll(filepath.Join(SkillBundleDir, "demo"), 0o755))
		testutil.NoError(t, os.WriteFile(filepath.Join(SkillBundleDir, "skillbundle_gen.go"), []byte(generatedMarker+"\n\npackage skillbundle\n\nconst Root = \"demo\"\n"), 0o644))
		testutil.NoError(t, os.WriteFile(filepath.Join(SkillBundleDir, "demo/SKILL.md"), []byte("user edited\n"), 0o644))

		if err := RenderSkillBundlePackage("skills/demo", "demo"); err == nil || !strings.Contains(err.Error(), "SKILL.md") {
			t.Fatalf("non-owned skill directory downgraded to wildcard removal: %v", err)
		}
	})
}
