package lathecmd

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/render"
	"github.com/lathe-cli/lathe/internal/commandname"
	"github.com/lathe-cli/lathe/pkg/config"
)

type skillFlagOptions struct {
	Root       string
	RootSet    bool
	Include    string
	IncludeSet bool
}

func resolveSkillOutput(manifestPath string, flags skillFlagOptions) (*config.Manifest, string, render.SkillInclude, error) {
	manifest, rootConfig, include, err := loadCodegenManifest(manifestPath)
	if err != nil {
		if os.IsNotExist(err) && flags.RootSet && flags.Root == "" && (!flags.IncludeSet || flags.Include == "") {
			return &config.Manifest{CLI: config.CLIInfo{CommandPath: config.CommandPathAuto}}, "", render.SkillInclude{}, nil
		}
		return nil, "", render.SkillInclude{}, err
	}

	manifestIncludes := skillIncludeConfigured(include)

	root := "skills"
	if rootConfig != nil {
		root = *rootConfig
	}
	if flags.RootSet {
		root = flags.Root
	}

	if flags.IncludeSet {
		include.Path = flags.Include
	}

	if root == "" {
		if manifest.Skill.Bundle {
			return nil, "", render.SkillInclude{}, fmt.Errorf("skill.bundle requires skill generation")
		}
		if skillIncludeConfigured(include) || flags.RootSet && manifestIncludes {
			return nil, "", render.SkillInclude{}, fmt.Errorf("skill include requires skill generation")
		}
		return manifest, "", render.SkillInclude{}, nil
	}

	skillDir, err := skillOutputDir(root, manifest.CLI.Name)
	if err != nil {
		return nil, "", render.SkillInclude{}, err
	}
	if manifest.Skill.Bundle && len(filepath.Base(skillDir)) > 64 {
		return nil, "", render.SkillInclude{}, fmt.Errorf("bundled skill name exceeds 64 characters after normalization; shorten cli.name or disable skill.bundle")
	}
	if err := render.ValidateSkillIncludeRoot(root, include.Path); err != nil {
		return nil, "", render.SkillInclude{}, err
	}
	return manifest, skillDir, include, nil
}

func tidySkillBundleDependencies(output io.Writer) error {
	gowork, err := exec.Command("go", "env", "GOWORK").Output()
	if err != nil {
		return fmt.Errorf("resolve skill bundle dependencies: %w", err)
	}
	if work := strings.TrimSpace(string(gowork)); work != "" && work != "off" {
		fmt.Fprintf(output, "skipping go mod tidy in workspace %s\n", work)
		return nil
	}
	fmt.Fprintln(output, "go mod tidy")
	cmd := exec.Command("go", "mod", "tidy")
	cmd.Stdout = output
	cmd.Stderr = output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("resolve skill bundle dependencies (keep github.com/lathe-cli/lathe in go.mod at the generator version): %w", err)
	}
	return nil
}

func skillIncludeConfigured(include render.SkillInclude) bool {
	return include.Path != "" || len(include.Files) > 0
}

func skillFlagsFrom(fs *flag.FlagSet, root, include *string) skillFlagOptions {
	var rootSet, includeSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "skill-root":
			rootSet = true
		case "skill-include":
			includeSet = true
		}
	})
	return skillFlagOptions{
		Root:       *root,
		RootSet:    rootSet,
		Include:    *include,
		IncludeSet: includeSet,
	}
}

func loadCodegenManifest(path string) (*config.Manifest, *string, render.SkillInclude, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, render.SkillInclude{}, err
	}
	manifest, err := config.Load(data)
	if err != nil {
		return nil, nil, render.SkillInclude{}, err
	}
	include := render.SkillInclude{Path: manifest.Skill.Include.Path}
	if files := manifest.Skill.Include.Files; files != nil {
		include.Files = make(map[string]render.SkillFileAction, len(files))
		for name, action := range files {
			include.Files[name] = render.SkillFileAction(action)
		}
	}
	return manifest, manifest.Skill.Root, include, nil
}

func skillOutputDir(root string, cliName string) (string, error) {
	clean := filepath.Clean(root)
	if clean == "." || !filepath.IsLocal(clean) {
		return "", fmt.Errorf("invalid skill root %q", root)
	}
	dir := filepath.Join(clean, commandname.SkillDirName(cliName))
	if err := render.ValidateSkillOutputPath(dir); err != nil {
		return "", err
	}
	return dir, nil
}
