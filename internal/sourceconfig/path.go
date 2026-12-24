package sourceconfig

import (
	"fmt"
	"go/token"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

const SyncStateFile = "sync-state.yaml"

func validateSchemaPath(value string) error {
	if ValidateRelPath("openapi3.schema_refs", value) != nil || path.Clean(value) != value || value == "." ||
		strings.ContainsAny(value, `\:`) || strings.ContainsFunc(value, unicode.IsControl) {
		return fmt.Errorf("openapi3.schema_refs requires canonical relative file paths with forward slashes")
	}
	if first, _, _ := strings.Cut(value, "/"); strings.EqualFold(first, SyncStateFile) {
		return fmt.Errorf("openapi3.schema_refs uses a reserved path for the sync state")
	}
	return nil
}

func IsReservedGeneratedName(name string) bool {
	switch name {
	case "workflows", "skillbundle", "cobra", "latheruntime", "lathebundle", "lathegeneratedworkflows", "lathegeneratedskillbundle":
		return true
	default:
		return false
	}
}

func IsReservedSourceID(name string) bool {
	if IsReservedGeneratedName(name) {
		return true
	}
	switch name {
	case "init", "root", "error", "nil", "true", "false":
		return true
	default:
		return false
	}
}

func ValidateSourceID(name string) error {
	return validateSourceID(name)
}

func validateSourceID(name string) error {
	if err := ValidateRelPath("source ID", name); err != nil {
		return err
	}
	if name == "." || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("unsafe path source ID: %q", name)
	}
	if name == "_" || !token.IsIdentifier(name) || strings.ToLower(name) != name || strings.ContainsFunc(name, func(r rune) bool { return r > 127 }) {
		return fmt.Errorf("source ID %q must be a lowercase ASCII Go identifier other than a keyword or underscore", name)
	}
	if IsReservedSourceID(name) {
		return fmt.Errorf("source ID %q is reserved for generated packages or imports", name)
	}
	return nil
}

func validateRelPathList(field string, paths []string) error {
	for _, p := range paths {
		if err := ValidateRelPath(field, p); err != nil {
			return err
		}
	}
	return nil
}

func ValidateRelPath(field, value string) error {
	if value == "" {
		return fmt.Errorf("unsafe path %s: empty path", field)
	}
	if filepath.IsAbs(value) || !filepath.IsLocal(value) {
		return fmt.Errorf("unsafe path %s: %q", field, value)
	}
	for _, part := range strings.Split(strings.ReplaceAll(value, "\\", "/"), "/") {
		if part == "" || part == ".." {
			return fmt.Errorf("unsafe path %s: %q", field, value)
		}
	}
	return nil
}

func resolveLocalPath(baseDir, raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("local_path must not be empty")
	}
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
		if u.Scheme != "file" {
			return "", fmt.Errorf("local_path must be a filesystem path or file:// URL")
		}
		if u.Host != "" && u.Host != "localhost" {
			return "", fmt.Errorf("local_path file:// URL must not include a remote host")
		}
		raw = filepath.FromSlash(u.Path)
		if raw == "" {
			return "", fmt.Errorf("local_path file:// URL must include a path")
		}
	} else if strings.Contains(raw, "://") {
		return "", fmt.Errorf("local_path must be a filesystem path or file:// URL")
	}
	if colon := strings.IndexByte(raw, ':'); colon > 0 && strings.Contains(raw[:colon], "@") && !strings.ContainsAny(raw[:colon], `/\`) {
		return "", fmt.Errorf("local_path must be a filesystem path or file:// URL")
	}
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(baseDir, raw)
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("resolve local_path: %w", err)
	}
	return abs, nil
}

func validateRef(ref string) error {
	if IsCommitSHA(ref) {
		return nil
	}
	switch ref {
	case "HEAD", "main", "master":
		return floatingRefError(ref)
	}
	if strings.HasPrefix(ref, "refs/heads/") || strings.HasPrefix(ref, "refs/remotes/") ||
		strings.HasPrefix(ref, "-") || strings.Contains(ref, "..") || strings.ContainsAny(ref, " \t\r\n~^:?*[\\") {
		return floatingRefError(ref)
	}
	return nil
}

func floatingRefError(ref string) error {
	return fmt.Errorf("pinned_tag %q looks like a floating ref; only immutable tags or 40-char SHAs are accepted", ref)
}

func IsCommitSHA(ref string) bool {
	return len(ref) == 40 && allHex(ref)
}

func allHex(s string) bool {
	return strings.Trim(s, "0123456789abcdefABCDEF") == ""
}

func validateStaging(field string, entries []StagingEntry) error {
	for _, entry := range entries {
		if err := ValidateRelPath(field+".from", entry.From); err != nil {
			return err
		}
		if err := ValidateRelPath(field+".to", entry.To); err != nil {
			return err
		}
	}
	return nil
}
