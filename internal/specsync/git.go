package specsync

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/lathe-cli/lathe/internal/sourceconfig"
)

func ensureRepo(workDir, repoURL, tag string) (string, error) {
	return ensureRepoContext(context.Background(), workDir, repoURL, tag)
}

func ensureRepoContext(ctx context.Context, workDir, repoURL, tag string) (string, error) {
	gitDir := filepath.Join(workDir, ".git")
	if _, err := os.Stat(gitDir); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(workDir), 0o755); err != nil {
			return "", err
		}
		cloneDir, err := os.MkdirTemp(filepath.Dir(workDir), ".checkout-*")
		if err != nil {
			return "", err
		}
		defer func() { _ = os.RemoveAll(cloneDir) }()
		fmt.Fprintf(os.Stderr, "=> clone %s\n", sourceconfig.PublicRepoURL(repoURL))
		if _, err := runGit(ctx, repoURL, "clone", "--filter=blob:none", "--quiet", "--", repoURL, cloneDir); err != nil {
			return "", fmt.Errorf("git clone: %w", err)
		}
		checkoutRef := tag
		if len(tag) != 40 || !isHex(tag) {
			checkoutRef = qualifiedTagRef(tag)
		}
		if _, err := runGit(ctx, repoURL, "-C", cloneDir, "-c", "advice.detachedHead=false", "checkout", "--quiet", "--detach", checkoutRef, "--"); err != nil {
			return "", fmt.Errorf("git checkout %s: %w", tag, err)
		}
		sha, err := repoSHAContext(ctx, cloneDir)
		if err != nil {
			return "", err
		}
		if err := os.Rename(cloneDir, workDir); err != nil {
			if _, statErr := os.Stat(gitDir); statErr != nil {
				return "", fmt.Errorf("publish git clone: %w", err)
			}
			return verifiedRepoSHAContext(ctx, workDir, repoURL, tag)
		}
		return sha, nil
	} else if err != nil {
		return "", err
	}
	return verifiedRepoSHAContext(ctx, workDir, repoURL, tag)
}

func verifiedRepoSHAContext(ctx context.Context, workDir, repoURL, ref string) (string, error) {
	sha, err := repoSHAContext(ctx, workDir)
	if err != nil {
		return "", err
	}
	want, err := remoteRefSHAContext(ctx, repoURL, ref)
	if err != nil {
		return "", err
	}
	if sha != want {
		return "", fmt.Errorf("configured ref %q changed upstream: cached checkout is %s, remote resolves to %s", ref, sha, want)
	}
	return sha, nil
}

func remoteRefSHA(repoURL, ref string) (string, error) {
	return remoteRefSHAContext(context.Background(), repoURL, ref)
}

func remoteRefSHAContext(ctx context.Context, repoURL, ref string) (string, error) {
	if len(ref) == 40 && isHex(ref) {
		return strings.ToLower(ref), nil
	}
	tagRef := qualifiedTagRef(ref)
	peeledRef := tagRef + "^{}"
	out, err := runGit(ctx, repoURL, "ls-remote", "--", repoURL, tagRef, peeledRef)
	if err != nil {
		return "", fmt.Errorf("git ls-remote %s: %w", ref, err)
	}
	var direct, peeled string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		switch fields[1] {
		case tagRef:
			direct = fields[0]
		case peeledRef:
			peeled = fields[0]
		}
	}
	sha := peeled
	if sha == "" {
		sha = direct
	}
	if len(sha) != 40 || !isHex(sha) {
		return "", fmt.Errorf("git ref %q not found in remote", ref)
	}
	return sha, nil
}

func qualifiedTagRef(ref string) string {
	if strings.HasPrefix(ref, "refs/tags/") {
		return ref
	}
	return "refs/tags/" + ref
}

func repoSHAContext(ctx context.Context, workDir string) (string, error) {
	out, err := runGit(ctx, "", "-C", workDir, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("git rev-parse: %w", err)
	}
	sha := string(bytes.TrimSpace(out))
	if len(sha) != 40 || !isHex(sha) {
		return "", fmt.Errorf("unexpected rev-parse output %q", sha)
	}
	return sha, nil
}

type boundedBuffer struct {
	buffer    bytes.Buffer
	truncated bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	remaining := 16384 - b.buffer.Len()
	if n > remaining {
		b.truncated = true
	}
	if remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.buffer.Write(p)
	}
	return n, nil
}

var diagnosticURL = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s\x27"<>]+`)

func runGit(ctx context.Context, repoURL string, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.WaitDelay = time.Second
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "GIT_TERMINAL_PROMPT=") && !strings.HasPrefix(value, "GCM_INTERACTIVE=") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never")
	var stdout, stderr boundedBuffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		diagnostic := stderr.buffer.String()
		if stderr.truncated {
			diagnostic = diagnostic[:strings.LastIndexByte(diagnostic, '\n')+1] + "[Git diagnostic truncated]"
		}
		diagnostic = strings.TrimSpace(diagnosticURL.ReplaceAllString(diagnostic, "[repository URL]"))
		if repoURL != "" {
			diagnostic = strings.ReplaceAll(diagnostic, repoURL, sourceconfig.PublicRepoURL(repoURL))
			if u, parseErr := url.Parse(repoURL); parseErr == nil {
				var secrets []string
				if u.User != nil {
					secrets = append(secrets, u.User.Username())
					if password, ok := u.User.Password(); ok {
						secrets = append(secrets, password)
					}
				}
				for _, values := range u.Query() {
					secrets = append(secrets, values...)
				}
				for _, secret := range secrets {
					if secret != "" {
						for _, encoded := range []string{secret, url.QueryEscape(secret), url.PathEscape(secret)} {
							diagnostic = strings.ReplaceAll(diagnostic, encoded, "[redacted]")
						}
					}
				}
			}
		}
		if diagnostic == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", err, diagnostic)
	}
	return stdout.buffer.Bytes(), nil
}

func isHex(s string) bool {
	return strings.Trim(s, "0123456789abcdefABCDEF") == ""
}
