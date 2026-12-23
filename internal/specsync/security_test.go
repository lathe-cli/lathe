package specsync

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestSafeJoinRejectsSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	testutil.NoError(t, os.WriteFile(filepath.Join(outside, "api.json"), []byte("synthetic-marker"), 0o644))
	testutil.NoError(t, os.Symlink(outside, filepath.Join(root, "linked")))
	testutil.NoError(t, os.Symlink(filepath.Join(outside, "api.json"), filepath.Join(root, "api.json")))
	for _, rel := range []string{"linked/api.json", "linked/missing/api.json", "api.json"} {
		if _, err := safeJoin(root, rel); err == nil {
			t.Errorf("safeJoin accepted %s", rel)
		}
	}
}

func TestCopyFileRejectsSymlinks(t *testing.T) {
	dir := t.TempDir()
	original := filepath.Join(dir, "original")
	link := filepath.Join(dir, "link")
	testutil.NoError(t, os.WriteFile(original, []byte("synthetic-marker"), 0o644))
	testutil.NoError(t, os.Symlink(original, link))
	if err := copyFile(link, filepath.Join(dir, "copy")); err == nil {
		t.Error("copied symlink source")
	}
	if err := copyFile(original, link); err == nil {
		t.Error("wrote symlink destination")
	}
}

func TestCopyProtoTreeRejectsSymlinks(t *testing.T) {
	for _, directory := range []bool{false, true} {
		t.Run(map[bool]string{false: "file", true: "directory"}[directory], func(t *testing.T) {
			root := t.TempDir()
			outside := t.TempDir()
			file := filepath.Join(outside, "secret.proto")
			testutil.NoError(t, os.WriteFile(file, []byte("synthetic-marker"), 0o644))
			target := file
			if directory {
				target = outside
			}
			linkName := "linked.proto"
			if directory {
				linkName = "linked"
			}
			testutil.NoError(t, os.Symlink(target, filepath.Join(root, linkName)))
			if err := copyProtoTree(root, t.TempDir()); err == nil {
				t.Fatal("staged a symlink")
			}
		})
	}
}

func TestGitSeparatesRepositoryArgument(t *testing.T) {
	bin := t.TempDir()
	script := `#!/bin/sh
case "$1" in clone|ls-remote) ;; *) exit 1;; esac
for arg in "$@"; do
 [ "$arg" = "--" ] && exit 0
done
printf missing-separator > "$LATHE_GIT_ARGUMENT_FAILURE"
exit 1
`
	testutil.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755))
	failure := filepath.Join(t.TempDir(), "failure")
	t.Setenv("LATHE_GIT_ARGUMENT_FAILURE", failure)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, _ = ensureRepo(filepath.Join(t.TempDir(), "checkout"), "--upload-pack=synthetic", "v1.0.0")
	if _, err := os.Stat(failure); err == nil {
		t.Error("git clone did not separate repository argument")
	}
	_ = os.Remove(failure)
	_, _ = remoteRefSHA("--upload-pack=synthetic", "v1.0.0")
	if _, err := os.Stat(failure); err == nil {
		t.Error("git ls-remote did not separate repository argument")
	}
}

func TestGitErrorsDoNotDiscloseCredentials(t *testing.T) {
	bin := t.TempDir()
	testutil.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nprintf '%s\\n' \"$LATHE_TEST_REPO_URL\" >&2\nexit 1\n"), 0o755))
	repo := "https://synthetic-user:synthetic-password@example.com/repo.git?token=synthetic-token"
	t.Setenv("LATHE_TEST_REPO_URL", repo)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	output, err := os.CreateTemp(t.TempDir(), "stderr")
	testutil.NoError(t, err)
	previous := os.Stderr
	os.Stderr = output
	defer func() { os.Stderr = previous; _ = output.Close() }()
	_, cloneErr := ensureRepo(filepath.Join(t.TempDir(), "checkout"), repo, "v1.0.0")
	_, remoteErr := remoteRefSHA(repo, "v1.0.0")
	os.Stderr = previous
	_, err = output.Seek(0, 0)
	testutil.NoError(t, err)
	data, err := io.ReadAll(output)
	testutil.NoError(t, err)
	diagnostic := string(data) + cloneErr.Error() + remoteErr.Error() + dependencyName(sourceconfig.ProtoDependency{Kind: sourceconfig.ProtoDependencyGit, RepoURL: repo, PinnedTag: "v1.0.0"})
	for _, marker := range []string{"synthetic-user", "synthetic-password", "synthetic-token"} {
		if strings.Contains(diagnostic, marker) {
			t.Errorf("diagnostic disclosed %s", marker)
		}
	}
}

func TestSyncAcceptsUppercaseSHAWithCachedCheckout(t *testing.T) {
	testutil.IsolateGitConfig(t)
	repo := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		testutil.Require(t, err == nil, "git fixture failed: %v", err)
		return strings.TrimSpace(string(out))
	}
	run("init", "--quiet")
	testutil.NoError(t, os.WriteFile(filepath.Join(repo, "api.json"), []byte("{}"), 0o644))
	run("add", ".")
	run("-c", "user.name=Lathe Test", "-c", "user.email=lathe@example.com", "commit", "--quiet", "-m", "fixture")
	sha := strings.ToUpper(run("rev-parse", "HEAD"))
	cfg := &sourceconfig.Config{Sources: map[string]*sourceconfig.Source{"demo": {Name: "demo", RepoURL: repo, PinnedTag: sha, Backend: sourceconfig.BackendSwagger, Swagger: &sourceconfig.SwaggerConfig{Files: []string{"api.json"}}}}}
	cache := t.TempDir()
	testutil.NoError(t, Sync(cfg, Options{CacheRoot: cache}))
	testutil.NoError(t, Sync(cfg, Options{CacheRoot: cache}))
}

func TestLoadStateDoesNotDiscloseContent(t *testing.T) {
	dir := t.TempDir()
	testutil.NoError(t, os.WriteFile(filepath.Join(dir, StateFile), []byte("canary"), 0o644))
	_, err := LoadState(dir)
	testutil.Require(t, err != nil, "invalid state accepted")
	if strings.Contains(err.Error(), "canary") {
		t.Fatal("state parse error disclosed content")
	}
}

func TestGitContextDeadline(t *testing.T) {
	bin := t.TempDir()
	testutil.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec sleep 2\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := ensureRepoContext(ctx, filepath.Join(t.TempDir(), "repo"), "https://example.com/repo", "v1")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("deadline: %v after %s", err, time.Since(start))
	}
}

func TestGitBoundedNonInteractiveDiagnostic(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$GIT_TERMINAL_PROMPT\" = 0 ] && [ \"$GCM_INTERACTIVE\" = never ] || exit 3\nprintf 'remote unavailable\\n' >&2\ni=0; while [ $i -lt 20000 ]; do printf x >&2; i=$((i+1)); done\nexit 1\n"
	testutil.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("GCM_INTERACTIVE", "always")
	_, err := remoteRefSHA("https://example.com/repo", "v1")
	if err == nil || !strings.Contains(err.Error(), "remote unavailable") || len(err.Error()) > 16500 {
		t.Fatalf("diagnostic: %v", err)
	}
}

func TestGitTruncatedCredentialDiagnostics(t *testing.T) {
	for _, fake := range []bool{true, false} {
		name := "git-diagnostic"
		if fake {
			name = "buffer-boundary"
		}
		t.Run(name, func(t *testing.T) {
			testutil.IsolateGitConfig(t)
			token := "CANARY_" + strings.Repeat("Z", 55) + "_END"
			repo := "http://127.0.0.1:9/" + strings.Repeat("a", 4020) + "?token=" + token
			if fake {
				bin := t.TempDir()
				script := "#!/bin/sh\ni=0; while [ $i -lt 16335 ]; do printf x >&2; i=$((i+1)); done\nprintf '%s' \"$LATHE_TEST_TOKEN\" >&2\nexit 1\n"
				testutil.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755))
				t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
				t.Setenv("LATHE_TEST_TOKEN", token)
			}
			_, err := remoteRefSHA(repo, "v1")
			if err == nil {
				t.Fatal("missing Git error")
			}
			if strings.Contains(err.Error(), "CANARY_") {
				t.Fatal("Git diagnostic contains a credential fragment")
			}
		})
	}
}

func TestProtoDependencySeparatesSubcommandArguments(t *testing.T) {
	t.Run("go_module", func(t *testing.T) {
		moduleDir := t.TempDir()
		bin := t.TempDir()
		script := `#!/bin/sh
set -eu
if [ "$#" -ne 5 ] || [ "$1" != "mod" ] || [ "$2" != "download" ] || [ "$3" != "-json" ] || [ "$4" != "--" ] || [ "$5" != "-reuse=/nonexistent/synthetic-file@v1.0.0" ]; then
  printf 'unexpected args: %s\n' "$*" >&2
  exit 1
fi
printf '{"Dir":"%s","Sum":"h1:fixture"}\n' "$LATHE_FAKE_GO_MODULE"
`
		testutil.NoError(t, os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0o755))
		t.Setenv("LATHE_FAKE_GO_MODULE", moduleDir)
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		dep := sourceconfig.ProtoDependency{
			Kind:    sourceconfig.ProtoDependencyGoModule,
			Module:  "-reuse=/nonexistent/synthetic-file",
			Version: "v1.0.0",
			Sum:     "h1:fixture",
		}
		got, err := downloadGoModule(dep, t.TempDir())
		testutil.Require(t, err == nil, "downloadGoModule: %v", err)
		testutil.Require(t, got == moduleDir, "module dir = %q, want %q", got, moduleDir)
	})

	t.Run("go_module_real_toolchain", func(t *testing.T) {
		t.Setenv("GOPROXY", "off")
		dep := sourceconfig.ProtoDependency{
			Kind:    sourceconfig.ProtoDependencyGoModule,
			Module:  "-invalid-flag",
			Version: "v1.0.0",
			Sum:     "h1:fixture",
		}
		_, err := downloadGoModule(dep, t.TempDir())
		testutil.Require(t, err != nil, "expected malformed module error")
		if strings.Contains(err.Error(), "flag provided") {
			t.Fatalf("go mod download parsed module argument as flag: %v", err)
		}
	})

	t.Run("buf", func(t *testing.T) {
		bin := t.TempDir()
		script := `#!/bin/sh
set -eu
if [ "$1" = "dep" ]; then
  if [ "$#" -ne 4 ] || [ "$2" != "update" ] || [ "$3" != "--" ]; then
    printf 'unexpected buf dep args: %s\n' "$*" >&2
    exit 1
  fi
  dir=$4
  printf '# Generated by buf. DO NOT EDIT.\nversion: v2\ndeps:\n  - name: --config=/nonexistent/synthetic.yaml\n    commit: 004180b77378443887d3b55cabc00384\n    digest: b5:fixture\n' > "$dir/buf.lock"
  exit 0
fi
if [ "$#" -ne 5 ] || [ "$1" != "export" ] || [ "$2" != "-o" ] || [ "$4" != "--" ] || [ "$5" != "--config=/nonexistent/synthetic.yaml:004180b77378443887d3b55cabc00384" ]; then
  printf 'unexpected buf export args: %s\n' "$*" >&2
  exit 1
fi
mkdir -p "$3/api"
printf 'syntax = "proto3";\n' > "$3/api/service.proto"
`
		testutil.NoError(t, os.WriteFile(filepath.Join(bin, "buf"), []byte(script), 0o755))
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		dep := sourceconfig.ProtoDependency{
			Kind:   sourceconfig.ProtoDependencyBuf,
			Module: "--config=/nonexistent/synthetic.yaml",
			Commit: "004180b77378443887d3b55cabc00384",
			Digest: "b5:fixture",
		}
		root, err := exportBufModule(dep, t.TempDir())
		testutil.Require(t, err == nil, "exportBufModule: %v", err)
		if _, err := os.Stat(filepath.Join(root, "api", "service.proto")); err != nil {
			t.Fatalf("exported proto missing: %v", err)
		}
	})
}
