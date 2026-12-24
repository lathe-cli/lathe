package specsync

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/lathe-cli/lathe/internal/sourceconfig"
)

const (
	WorkSubdir = "specs-work"
	SyncSubdir = "specs-sync"
)

type Options struct {
	Context   context.Context
	CacheRoot string
	Filter    string
}

func Sync(cfg *sourceconfig.Config, opts Options) error {
	if opts.Filter != "" {
		if _, ok := cfg.Sources[opts.Filter]; !ok {
			return fmt.Errorf("unknown source %q", opts.Filter)
		}
	}
	workRoot := filepath.Join(opts.CacheRoot, WorkSubdir)
	syncRoot := filepath.Join(opts.CacheRoot, SyncSubdir)
	checkouts := make(map[string]string)
	if err := os.MkdirAll(workRoot, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(syncRoot, 0o755); err != nil {
		return err
	}
	for _, src := range cfg.Ordered() {
		if opts.Filter != "" && src.Name != opts.Filter {
			continue
		}
		syncDir := filepath.Join(syncRoot, src.Name)
		if err := recoverSyncCache(syncDir, src); err != nil {
			return fmt.Errorf("source %q: %w", src.Name, err)
		}
		sourceDir := src.LocalPath
		sha := ""
		if src.LocalPath == "" {
			key := src.RepoURL + "\x00" + src.PinnedTag
			sourceDir = repoWorkDir(workRoot, src.RepoURL, src.PinnedTag)
			if cached, ok := checkouts[key]; ok {
				sha = cached
			} else {
				var err error
				sha, err = ensureRepoContext(opts.Context, sourceDir, src.RepoURL, src.PinnedTag)
				if err != nil {
					return fmt.Errorf("source %q: %w", src.Name, err)
				}
				checkouts[key] = sha
			}
		}
		if err := stageSource(src, sourceDir, syncDir, workRoot, sha); err != nil {
			return fmt.Errorf("source %q: %w", src.Name, err)
		}
	}
	return nil
}

func recoverSyncCache(syncDir string, src *sourceconfig.Source) error {
	backup := filepath.Join(filepath.Dir(syncDir), "."+filepath.Base(syncDir)+".previous")
	if _, err := os.Lstat(backup); err == nil {
		if _, err := os.Lstat(syncDir); os.IsNotExist(err) {
			if err := os.Rename(backup, syncDir); err != nil {
				return fmt.Errorf("restore sync cache: %w", err)
			}
		} else if err != nil {
			return err
		} else {
			state, err := LoadState(syncDir)
			if err != nil {
				return fmt.Errorf("sync cache recovery needs inspection: %w", err)
			}
			if state.Source != src.Name {
				return fmt.Errorf("sync cache recovery source does not match %q", src.Name)
			}
			if err := os.RemoveAll(backup); err != nil {
				return err
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func stageSource(src *sourceconfig.Source, sourceDir, syncDir, workRoot, sha string) error {
	backup := filepath.Join(filepath.Dir(syncDir), "."+filepath.Base(syncDir)+".previous")
	staged, err := os.MkdirTemp(filepath.Dir(syncDir), "."+src.Name+".stage-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(staged) }()
	if err := syncSource(src, sourceDir, staged, workRoot); err != nil {
		return err
	}
	state := &State{
		Source:      src.Name,
		Backend:     src.Backend,
		SyncedFrom:  src.PinnedTag,
		RepoURL:     sourceconfig.PublicRepoURL(src.RepoURL),
		RepoDigest:  sourceconfig.RepoIdentityDigest(src.RepoURL),
		ResolvedSHA: sha,
	}
	if src.LocalPath != "" {
		state.SourceKind = SourceKindLocal
		state.SyncedFrom = src.LocalPath
	}
	if err := SaveState(staged, state); err != nil {
		return fmt.Errorf("write sync-state: %w", err)
	}
	if err := VerifyState(staged, src); err != nil {
		return err
	}
	hadPrevious := false
	if err := os.Rename(syncDir, backup); err == nil {
		hadPrevious = true
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("back up sync cache: %w", err)
	}
	if err := os.Rename(staged, syncDir); err != nil {
		if hadPrevious {
			if restoreErr := os.Rename(backup, syncDir); restoreErr != nil {
				return fmt.Errorf("publish sync cache: %w; restore cache: %w", err, restoreErr)
			}
		}
		return fmt.Errorf("publish sync cache: %w", err)
	}
	if hadPrevious {
		return os.RemoveAll(backup)
	}
	return nil
}

func repoWorkDir(workRoot, repoURL, ref string) string {
	key := repoURL + "\x00" + ref
	return filepath.Join(workRoot, fmt.Sprintf("%x", sha256.Sum256([]byte(key))))
}

func schemaRefFiles(cfg *sourceconfig.OpenAPI3Config) []string {
	return slices.Compact(slices.Sorted(maps.Values(cfg.SchemaRefs)))
}

func syncSource(src *sourceconfig.Source, sourceDir, syncDir, workRoot string) error {
	switch src.Backend {
	case sourceconfig.BackendSwagger:
		return syncFiles(src, src.Swagger.Files, sourceDir, syncDir)
	case sourceconfig.BackendOpenAPI3:
		files := slices.Concat(src.OpenAPI3.Files, schemaRefFiles(src.OpenAPI3))
		return syncFiles(src, files, sourceDir, syncDir)
	case sourceconfig.BackendGraphQL:
		return syncFiles(src, []string{src.GraphQL.Schema}, sourceDir, syncDir)
	case sourceconfig.BackendProto:
		return syncProto(src, sourceDir, syncDir, workRoot)
	default:
		return fmt.Errorf("unsupported backend %q", src.Backend)
	}
}
