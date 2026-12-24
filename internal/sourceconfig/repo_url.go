package sourceconfig

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

func PublicRepoURL(raw string) string {
	if strings.ContainsFunc(raw, func(r rune) bool {
		return r == '`' || unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return ""
	}
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		switch strings.ToLower(u.Scheme) {
		case "https", "http", "ssh", "git":
			if u.User != nil && strings.EqualFold(u.Scheme, "ssh") {
				u.User = url.User(u.User.Username())
			} else {
				u.User = nil
			}
			u.RawQuery = ""
			u.ForceQuery = false
			u.Fragment = ""
			return u.String()
		}
	}
	if strings.Contains(raw, "://") || strings.ContainsAny(raw, "?#") {
		return ""
	}
	colon := strings.Index(raw, ":")
	if colon < 0 || strings.Contains(raw[:colon], "/") {
		return ""
	}
	at := strings.LastIndex(raw[:colon], "@")
	host, pathPart := raw[at+1:colon], raw[colon+1:]
	if len(host) < 2 || pathPart == "" {
		return ""
	}
	return raw
}

func RepoIdentityDigest(raw string) string {
	if raw == "" {
		return ""
	}
	var canonical string
	if pub := PublicRepoURL(raw); pub != "" {
		canonical = "public:" + pub
	} else if u, err := url.Parse(raw); err == nil && strings.EqualFold(u.Scheme, "file") {
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			canonical = "file:" + strings.ToLower(u.Host) + ":" + path.Clean(u.Path)
		} else {
			p := u.Path
			if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
				p = p[1:]
			}
			canonical = "local:" + filepath.Clean(filepath.FromSlash(p))
		}
	} else if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil {
			u.Scheme = strings.ToLower(u.Scheme)
			u.Host = strings.ToLower(u.Host)
			u.User = nil
			u.RawQuery = ""
			u.ForceQuery = false
			u.Fragment = ""
			canonical = "url:" + u.String()
		} else {
			canonical = "raw:" + raw
		}
	} else {
		if abs, err := filepath.Abs(raw); err == nil {
			canonical = "local:" + filepath.Clean(abs)
		} else {
			canonical = "local:" + filepath.Clean(raw)
		}
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(canonical)))
}

func ValidateRepoURL(raw string) error {
	colon := strings.IndexByte(raw, ':')
	remoteHelper := colon >= 0 && strings.HasPrefix(raw[colon:], "::")
	if strings.HasPrefix(raw, "-") || remoteHelper || strings.ContainsFunc(raw, unicode.IsControl) {
		return fmt.Errorf("repo_url contains an option, remote helper, or control character")
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return fmt.Errorf("repo_url is not a valid repository URL")
		}
		switch strings.ToLower(u.Scheme) {
		case "https", "http", "ssh", "git":
			if u.Hostname() == "" || strings.HasPrefix(u.Hostname(), "-") {
				return fmt.Errorf("repo_url is not a valid repository URL")
			}
		case "file":
		default:
			return fmt.Errorf("repo_url uses an unsupported scheme")
		}
	}
	return nil
}

func validateRepoURL(raw string) error {
	return ValidateRepoURL(raw)
}
