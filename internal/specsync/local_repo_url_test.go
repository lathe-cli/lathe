package specsync

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/internal/testutil"
)

func createTaggedLocalRepo(t *testing.T, dirName, specBody, tag string) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), dirName)
	testutil.NoError(t, os.MkdirAll(repo, 0o755))
	testutil.NoError(t, os.WriteFile(filepath.Join(repo, "swagger.json"), []byte(specBody), 0o644))
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "--quiet")
	runGit("add", "swagger.json")
	runGit("-c", "user.name=Lathe Test", "-c", "user.email=lathe@example.com", "commit", "--quiet", "-m", "fixture")
	runGit("tag", tag)
	return repo
}

func fileURLForPath(p string) string {
	slashed := filepath.ToSlash(p)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return "file://" + slashed
}

func TestVerifyState_LocalAndFileRepoURLTransitions(t *testing.T) {
	testutil.IsolateGitConfig(t)
	repoA := createTaggedLocalRepo(t, "repo-a", `{"info":{"title":"A"}}`+"\n", "v1.0.0")
	repoB := createTaggedLocalRepo(t, "repo-b", `{"info":{"title":"B"}}`+"\n", "v1.0.0")
	fileA := fileURLForPath(repoA)
	fileB := fileURLForPath(repoB)

	t.Run("local path to local path", func(t *testing.T) {
		cache := t.TempDir()
		src := &sourceconfig.Source{
			Name:      "demo",
			RepoURL:   repoA,
			PinnedTag: "v1.0.0",
			Backend:   sourceconfig.BackendSwagger,
			Swagger:   &sourceconfig.SwaggerConfig{Files: []string{"swagger.json"}},
		}
		cfg := &sourceconfig.Config{Sources: map[string]*sourceconfig.Source{"demo": src}}
		testutil.NoError(t, Sync(cfg, Options{CacheRoot: cache}))

		syncDir := filepath.Join(cache, SyncSubdir, "demo")
		rawState, err := os.ReadFile(filepath.Join(syncDir, StateFile))
		testutil.NoError(t, err)
		testutil.Check(t, !strings.Contains(string(rawState), repoA), "sync-state leaked local repo path: %s", rawState)
		testutil.NoError(t, VerifyState(syncDir, src))

		switched := *src
		switched.RepoURL = repoB
		err = VerifyState(syncDir, &switched)
		testutil.Require(t, err != nil, "VerifyState accepted switched local repo path with same pinned_tag")
		testutil.Check(t, !strings.Contains(err.Error(), repoB), "error leaked local repo path: %v", err)
	})

	t.Run("file URL to file URL", func(t *testing.T) {
		cache := t.TempDir()
		src := &sourceconfig.Source{
			Name:      "demo",
			RepoURL:   fileA,
			PinnedTag: "v1.0.0",
			Backend:   sourceconfig.BackendSwagger,
			Swagger:   &sourceconfig.SwaggerConfig{Files: []string{"swagger.json"}},
		}
		cfg := &sourceconfig.Config{Sources: map[string]*sourceconfig.Source{"demo": src}}
		testutil.NoError(t, Sync(cfg, Options{CacheRoot: cache}))

		syncDir := filepath.Join(cache, SyncSubdir, "demo")
		rawState, err := os.ReadFile(filepath.Join(syncDir, StateFile))
		testutil.NoError(t, err)
		testutil.Check(t, !strings.Contains(string(rawState), repoA), "sync-state leaked file URL path: %s", rawState)
		testutil.NoError(t, VerifyState(syncDir, src))

		switched := *src
		switched.RepoURL = fileB
		err = VerifyState(syncDir, &switched)
		testutil.Require(t, err != nil, "VerifyState accepted switched file:// repo URL with same pinned_tag")
		testutil.Check(t, !strings.Contains(err.Error(), repoB), "error leaked file URL path: %v", err)
	})

	t.Run("local path to https URL", func(t *testing.T) {
		cache := t.TempDir()
		src := &sourceconfig.Source{
			Name:      "demo",
			RepoURL:   repoA,
			PinnedTag: "v1.0.0",
			Backend:   sourceconfig.BackendSwagger,
			Swagger:   &sourceconfig.SwaggerConfig{Files: []string{"swagger.json"}},
		}
		cfg := &sourceconfig.Config{Sources: map[string]*sourceconfig.Source{"demo": src}}
		testutil.NoError(t, Sync(cfg, Options{CacheRoot: cache}))

		syncDir := filepath.Join(cache, SyncSubdir, "demo")
		switched := *src
		switched.RepoURL = "https://example.com/acme.git"
		err := VerifyState(syncDir, &switched)
		testutil.Require(t, err != nil, "VerifyState accepted local -> https transition with same pinned_tag")
	})

	t.Run("https URL to local path and file URL", func(t *testing.T) {
		syncDir := t.TempDir()
		testutil.NoError(t, SaveState(syncDir, &State{
			Source:      "demo",
			Backend:     sourceconfig.BackendSwagger,
			SyncedFrom:  "v1.0.0",
			RepoURL:     "https://example.com/acme.git",
			ResolvedSHA: fakeSHA,
		}))
		for _, targetURL := range []string{repoA, fileA} {
			src := &sourceconfig.Source{
				Name:      "demo",
				RepoURL:   targetURL,
				PinnedTag: "v1.0.0",
				Backend:   sourceconfig.BackendSwagger,
			}
			err := VerifyState(syncDir, src)
			testutil.Require(t, err != nil, "VerifyState accepted https -> %q transition", targetURL)
		}
	})

	t.Run("legacy local state missing repo identity", func(t *testing.T) {
		syncDir := t.TempDir()
		testutil.NoError(t, SaveState(syncDir, &State{
			Source:      "demo",
			Backend:     sourceconfig.BackendSwagger,
			SyncedFrom:  "v1.0.0",
			ResolvedSHA: fakeSHA,
		}))
		for _, targetURL := range []string{repoA, fileA, "https://example.com/acme.git"} {
			src := &sourceconfig.Source{
				Name:      "demo",
				RepoURL:   targetURL,
				PinnedTag: "v1.0.0",
				Backend:   sourceconfig.BackendSwagger,
			}
			err := VerifyState(syncDir, src)
			testutil.Require(t, err != nil, "VerifyState accepted legacy state without repo identity for %q", targetURL)
		}
	})
}
