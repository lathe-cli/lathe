package specsync

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestSyncSchemaRefsTransaction(t *testing.T) {
	root := t.TempDir()
	local := filepath.Join(root, "local")
	testutil.NoError(t, os.MkdirAll(filepath.Join(local, "schemas"), 0o755))
	src := &sourceconfig.Source{
		Name: "demo", LocalPath: local, Backend: sourceconfig.BackendOpenAPI3,
		OpenAPI3: &sourceconfig.OpenAPI3Config{
			Files: []string{"api.yaml"},
			SchemaRefs: map[string]string{
				"https://example.net/v1":     "schemas/root.json",
				"https://example.net/alias":  "schemas/root.json",
				"https://example.net/common": "schemas/common.json",
			},
		},
	}
	cfg := &sourceconfig.Config{Sources: map[string]*sourceconfig.Source{src.Name: src}}
	opts := Options{CacheRoot: filepath.Join(root, "cache")}
	dir := filepath.Join(opts.CacheRoot, SyncSubdir, src.Name)
	if !slices.Equal(schemaRefFiles(src.OpenAPI3), []string{"schemas/common.json", "schemas/root.json"}) {
		t.Fatal("schema files must be unique and sorted")
	}
	for _, file := range []string{"api.yaml", "schemas/common.json", "schemas/root.json"} {
		testutil.NoError(t, os.WriteFile(filepath.Join(local, file), []byte(file), 0o644))
	}
	testutil.NoError(t, Sync(cfg, opts))
	testutil.NoError(t, VerifyState(dir, src))

	testutil.NoError(t, os.WriteFile(filepath.Join(local, "api.yaml"), []byte("updated"), 0o644))
	target := filepath.Join(local, "schemas/root.json")
	testutil.NoError(t, os.Remove(target))
	if err := Sync(cfg, opts); err == nil {
		t.Fatal("accepted a missing mapped file")
	}
	testutil.NoError(t, os.Symlink("common.json", target))
	if err := Sync(cfg, opts); err == nil {
		t.Fatal("accepted a mapped symlink")
	}
	testutil.NoError(t, VerifyState(dir, src))
	for _, file := range []string{"api.yaml", "schemas/common.json", "schemas/root.json"} {
		got, err := os.ReadFile(filepath.Join(dir, file))
		testutil.NoError(t, err)
		if string(got) != file {
			t.Fatalf("failed sync changed %s", file)
		}
	}
}

func TestVerifyStateChecksMappedFiles(t *testing.T) {
	dir := t.TempDir()
	src := &sourceconfig.Source{
		Name: "demo", Backend: sourceconfig.BackendOpenAPI3, PinnedTag: "v1.0.0",
		OpenAPI3: &sourceconfig.OpenAPI3Config{SchemaRefs: map[string]string{"https://example.net/root": "schemas/root.json"}},
	}
	testutil.NoError(t, SaveState(dir, &State{Source: src.Name, Backend: src.Backend, SyncedFrom: src.PinnedTag, ResolvedSHA: "abc"}))
	folder := filepath.Join(dir, "schemas")
	file := filepath.Join(folder, "root.json")
	requireInvalid := func() {
		t.Helper()
		err := VerifyState(dir, src)
		if err == nil || !strings.Contains(err.Error(), "openapi3.schema_refs") || strings.Contains(err.Error(), "example.net") {
			t.Fatal("expected a redacted mapped file diagnostic")
		}
	}
	requireInvalid()
	testutil.NoError(t, os.MkdirAll(file, 0o755))
	requireInvalid()
	testutil.NoError(t, os.Remove(file))
	testutil.NoError(t, os.Symlink(filepath.Join(dir, StateFile), file))
	requireInvalid()
	testutil.NoError(t, os.Remove(file))
	testutil.NoError(t, os.WriteFile(file, []byte("{}"), 0o644))
	testutil.NoError(t, VerifyState(dir, src))
	testutil.NoError(t, os.Rename(folder, filepath.Join(dir, "renamed")))
	testutil.NoError(t, os.Symlink("renamed", folder))
	requireInvalid()
}
