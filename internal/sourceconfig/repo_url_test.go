package sourceconfig

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestPublicRepoURL(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{raw: "https://user:secret@example.com/acme.git?token=x#frag", want: "https://example.com/acme.git"},
		{raw: "ssh://git@host/org/repo.git", want: "ssh://git@host/org/repo.git"},
		{raw: "ssh://git:secret@host/org/repo.git", want: "ssh://git@host/org/repo.git"},
		{raw: "github.com:org/repo.git", want: "github.com:org/repo.git"},
		{raw: "git@github.com:org/repo.git", want: "git@github.com:org/repo.git"},
		{raw: "/abs/upstream", want: ""},
		{raw: "file:///abs/upstream", want: ""},
		{raw: `C:\repo`, want: ""},
		{raw: "ftp://h/x", want: ""},
		{raw: "https://example.com/acme.git\n", want: ""},
		{raw: "https://example.com/acme`.git", want: ""},
		{raw: "user@host:path?token=x", want: ""},
		{raw: "/Users/me/repo@x:y", want: ""},
		{raw: "/tmp/a@host:path", want: ""},
		{raw: "https://example.com/acme.git?", want: "https://example.com/acme.git"},
	} {
		got := PublicRepoURL(tc.raw)
		testutil.Require(t, got == tc.want, "PublicRepoURL(%q) = %q, want %q", tc.raw, got, tc.want)
	}
}

func TestRepoIdentityDigest(t *testing.T) {
	testutil.Check(t, RepoIdentityDigest("") == "", "empty repo URL should produce empty digest")

	httpsA := RepoIdentityDigest("https://example.com/acme.git")
	httpsACreds := RepoIdentityDigest("https://user:secret@example.com/acme.git?token=x#frag")
	httpsB := RepoIdentityDigest("https://example.com/other.git")
	testutil.Check(t, strings.HasPrefix(httpsA, "sha256:"), "digest = %q, want sha256 prefix", httpsA)
	testutil.Check(t, httpsA == httpsACreds, "credentials should not change digest")
	testutil.Check(t, httpsA != httpsB, "different remote repos should have different digests")

	dirA := filepath.Join(t.TempDir(), "repo-a")
	dirB := filepath.Join(t.TempDir(), "repo-b")
	slashedA := filepath.ToSlash(dirA)
	if !strings.HasPrefix(slashedA, "/") {
		slashedA = "/" + slashedA
	}
	slashedB := filepath.ToSlash(dirB)
	if !strings.HasPrefix(slashedB, "/") {
		slashedB = "/" + slashedB
	}
	fileA := "file://" + slashedA
	fileALocalhost := "file://localhost" + slashedA
	fileACreds := "file://user:secret@localhost" + slashedA + "?token=x#frag"
	fileB := "file://" + slashedB

	localDigestA := RepoIdentityDigest(dirA)
	localDigestB := RepoIdentityDigest(dirB)
	fileDigestA := RepoIdentityDigest(fileA)
	fileDigestB := RepoIdentityDigest(fileB)

	testutil.Check(t, strings.HasPrefix(localDigestA, "sha256:"), "local digest = %q, want sha256 prefix", localDigestA)
	testutil.Check(t, !strings.Contains(localDigestA, dirA), "digest leaked local path")
	testutil.Check(t, localDigestA != localDigestB, "different local paths should produce different digests")
	testutil.Check(t, fileDigestA != fileDigestB, "different file URLs should produce different digests")
	testutil.Check(t, localDigestA == fileDigestA, "local path and file:// URL for same path should share digest")
	testutil.Check(t, fileDigestA == RepoIdentityDigest(fileALocalhost), "file://localhost should match file:///")
	testutil.Check(t, fileDigestA == RepoIdentityDigest(fileACreds), "file:// credentials/query should not change digest")
	testutil.Check(t, localDigestA != httpsA, "local repo and https repo should produce different digests")
}

func TestValidateRepoURL(t *testing.T) {
	for _, valid := range []string{
		"https://example.com/repo.git",
		"https://user:secret@example.com/repo.git",
		"http://example.com/repo.git",
		"ssh://git@example.com/org/repo.git",
		"git://example.com/org/repo.git",
		"file:///tmp/repo",
		"git@github.com:org/repo.git",
		"/tmp/repo",
		"owner/repo",
	} {
		testutil.Check(t, ValidateRepoURL(valid) == nil, "ValidateRepoURL(%q) rejected valid URL", valid)
	}
	for _, invalid := range []string{
		"--upload-pack=malicious",
		"ext::sh -c id",
		"custom::payload",
		"ftp://example.com/repo",
		"https://example.com/repo\n",
		"ssh://-oProxyCommand=id/repo",
		"https:///missing-host",
	} {
		testutil.Check(t, ValidateRepoURL(invalid) != nil, "ValidateRepoURL(%q) accepted invalid URL", invalid)
	}
}
