package sourceconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestLoad_RejectsReservedSourceIDs(t *testing.T) {
	reserved := []string{
		"workflows",
		"skillbundle",
		"cobra",
		"latheruntime",
		"lathebundle",
		"lathegeneratedworkflows",
		"lathegeneratedskillbundle",
		"init",
		"main",
		"root",
		"error",
		"nil",
		"true",
		"false",
	}
	for _, id := range reserved {
		t.Run(id, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sources.yaml")
			body := fmt.Sprintf("sources:\n  %s:\n    repo_url: https://example.com/api.git\n    pinned_tag: v1.0.0\n    backend: swagger\n    swagger:\n      files: [swagger.json]\n", id)
			testutil.NoError(t, os.WriteFile(path, []byte(body), 0o644))
			_, err := Load(path)
			testutil.Require(t, err != nil && strings.Contains(err.Error(), "reserved"), "source ID %q should be rejected as reserved, got %v", id, err)
		})
	}
}

func TestLoad_AcceptsNonReservedSourceID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sources.yaml")
	body := "sources:\n  billing:\n    repo_url: https://example.com/api.git\n    pinned_tag: v1.0.0\n    backend: swagger\n    swagger:\n      files: [swagger.json]\n"
	testutil.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	cfg, err := Load(path)
	testutil.NoError(t, err)
	testutil.Require(t, cfg.Sources["billing"] != nil, "missing billing source")
}
