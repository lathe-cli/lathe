package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/format"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	"github.com/lathe-cli/lathe/internal/overlay"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

const (
	GeneratedRoot  = "internal/generated"
	ModulesGenFile = "internal/generated/modules_gen.go"
	SkillBundleDir = "internal/generated/skillbundle"
	WorkflowsDir   = "internal/generated/workflows"
)

type moduleCtx struct {
	Module        string
	CLIName       string
	RuntimePkg    string
	SchemaVersion int
	Ops           []runtime.CommandSpec
}

type ModuleMount struct {
	Name string
	Flat bool
}

type ModulesGenOptions struct {
	SkillBundle *SkillBundleMount
	Workflows   bool
	Sources     []runtime.SourceProvenance
}

type SkillBundleMount struct {
	Root string
}

type workflowCtx struct {
	SchemaVersion int
	RuntimePkg    string
	Specs         []runtime.WorkflowSpec
}

const RuntimePkg = "github.com/lathe-cli/lathe/pkg/runtime"

func RenderModule(name, cliName string, specs []runtime.CommandSpec, overrides map[string]overlay.Override) error {
	if cliName == "" {
		cliName = name
	}
	mod := overlay.Module{Commands: overrides}
	if err := ValidateOverlayModule(specs, mod); err != nil {
		return err
	}
	merged, err := MergeOverlayModule(specs, mod)
	if err != nil {
		return err
	}
	return renderModuleSpecs(name, cliName, merged)
}

func renderModuleSpecs(name, cliName string, specs []runtime.CommandSpec) error {
	var output Output
	if err := output.Module(name, cliName, specs); err != nil {
		return err
	}
	return output.Write()
}

func RenderModulesGen(modules []ModuleMount) error {
	return RenderModulesGenWithOptions(modules, ModulesGenOptions{})
}

func RenderModulesGenWithOptions(modules []ModuleMount, opts ModulesGenOptions) error {
	var output Output
	if err := output.ModulesGen(modules, opts); err != nil {
		return err
	}
	return output.Write()
}

func RenderWorkflows(specs []runtime.WorkflowSpec) error {
	var output Output
	if err := output.workflows(specs); err != nil {
		return err
	}
	return output.Write()
}

func RemoveWorkflowsPackage() error   { return removeOwnedPackage(WorkflowsDir) }
func RemoveSkillBundlePackage() error { return removeOwnedPackage(SkillBundleDir) }

func RenderSkillBundlePackage(skillDir, cliName string) error {
	files := map[string]skillFile{}
	if err := filepath.WalkDir(skillDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsafe Skill bundle entry %s", path)
		}
		rel, err := filepath.Rel(skillDir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = skillFile{body: data, mode: info.Mode().Perm()}
		return nil
	}); err != nil {
		return err
	}
	var output Output
	if err := output.bundle(files, cliName); err != nil {
		return err
	}
	return output.Write()
}

type Output struct {
	reports    []string
	files      map[string][]byte
	remove     []string
	skillRoot  string
	skillFiles map[string]skillFile
}

func (o *Output) goFile(path string, tmpl *template.Template, data any) error {
	var buf strings.Builder
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("render %s: %w", path, err)
	}
	formatted, err := format.Source([]byte(buf.String()))
	if err != nil {
		return fmt.Errorf("format %s: %w", path, err)
	}
	if o.files == nil {
		o.files = map[string][]byte{}
	}
	o.files[path] = formatted
	return nil
}

func (o *Output) Module(name, cliName string, specs []runtime.CommandSpec) error {
	if !filepath.IsLocal(name) || strings.ContainsAny(name, `/\\`) || name == "." {
		return fmt.Errorf("invalid module output name %q", name)
	}
	if cliName == "" {
		cliName = name
	}
	path := filepath.Join(GeneratedRoot, name, name+"_gen.go")
	if err := o.goFile(path, moduleTmpl, moduleCtx{Module: name, CLIName: cliName, RuntimePkg: RuntimePkg, SchemaVersion: runtime.SchemaVersion, Ops: specs}); err != nil {
		return err
	}
	o.reports = append(o.reports, fmt.Sprintf("wrote %s: %d commands", path, len(specs)))
	return nil
}

func (o *Output) ModulesGen(modules []ModuleMount, opts ModulesGenOptions) error {
	mp, err := modulePath()
	if err != nil {
		return err
	}
	err = o.goFile(ModulesGenFile, modulesTmpl, struct {
		Prefix      string
		Modules     []ModuleMount
		SkillBundle *SkillBundleMount
		Workflows   bool
		Sources     []runtime.SourceProvenance
	}{mp + "/internal/generated/", modules, opts.SkillBundle, opts.Workflows, opts.Sources})
	if err != nil {
		return err
	}
	o.reports = append(o.reports, fmt.Sprintf("wrote %s: %d modules", ModulesGenFile, len(modules)))
	return nil
}

func (o *Output) Workflows(specs []runtime.WorkflowSpec) error {
	if len(specs) == 0 {
		o.remove = append(o.remove, WorkflowsDir)
		return nil
	}
	return o.workflows(specs)
}

func (o *Output) workflows(specs []runtime.WorkflowSpec) error {
	path := filepath.Join(WorkflowsDir, "workflows_gen.go")
	if err := o.goFile(path, workflowsTmpl, workflowCtx{RuntimePkg: RuntimePkg, Specs: specs, SchemaVersion: runtime.SchemaVersion}); err != nil {
		return err
	}
	o.reports = append(o.reports, fmt.Sprintf("wrote %s: %d workflows", path, len(specs)))
	return nil
}

func (o *Output) Skill(root string, manifest *config.Manifest, modules []SkillModule, include SkillInclude, bundle bool) error {
	if root == "" {
		o.remove = append(o.remove, SkillBundleDir)
		return nil
	}
	files, count, err := prepareSkillDirectory(root, manifest, modules, include)
	if err != nil {
		return err
	}
	o.skillRoot, o.skillFiles = root, files
	o.reports = append(o.reports, fmt.Sprintf("wrote %s: %d modules", filepath.Clean(root), count))
	if !bundle {
		o.remove = append(o.remove, SkillBundleDir)
		return nil
	}
	return o.bundle(files, manifest.CLI.Name)
}

const bundleOwnerFile = ".lathe-bundle.json"
const generatedMarker = "// Code generated by lathe codegen. DO NOT EDIT."

type bundleOwnership struct {
	Marker string            `json:"marker"`
	Files  map[string]string `json:"files"`
}

func (o *Output) bundle(files map[string]skillFile, cliName string) error {
	root := SkillDirName(cliName)
	if err := o.goFile(filepath.Join(SkillBundleDir, "skillbundle_gen.go"), skillBundleTmpl, struct{ Root string }{root}); err != nil {
		return err
	}
	ownership := bundleOwnership{Marker: generatedMarker, Files: map[string]string{}}
	for rel, file := range files {
		if strings.HasPrefix(filepath.Base(rel), ".") {
			continue
		}
		path := rel
		body := file.body
		if filepath.Ext(rel) == ".md" {
			body = normalizeSkillMarkdown(body)
		}
		o.files[filepath.Join(SkillBundleDir, root, path)] = body
		ownership.Files[filepath.ToSlash(path)] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	data, err := json.Marshal(ownership)
	if err != nil {
		return err
	}
	o.files[filepath.Join(SkillBundleDir, root, bundleOwnerFile)] = append(data, '\n')
	o.remove = append(o.remove, filepath.Join(SkillBundleDir, root))
	o.reports = append(o.reports, fmt.Sprintf("wrote %s", SkillBundleDir))
	return nil
}

func validateGeneratedPath(path string) error {
	clean := filepath.Clean(path)
	if !filepath.IsLocal(clean) {
		return fmt.Errorf("generated output must stay inside the project: %s", path)
	}
	current := "."
	for _, component := range strings.Split(clean, string(filepath.Separator)) {
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("generated output contains a symlink: %s", current)
		}
	}
	return nil
}

func validateGeneratedTree() error {
	if err := validateGeneratedPath(GeneratedRoot); err != nil {
		return err
	}
	return filepath.WalkDir(GeneratedRoot, func(path string, entry os.DirEntry, err error) error {
		if os.IsNotExist(err) && path == GeneratedRoot {
			return nil
		}
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("generated output contains a symlink: %s", path)
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected generated entry: %s", path)
		}
		return nil
	})
}

func hasGeneratedMarker(data []byte) bool {
	return bytes.HasPrefix(data, []byte(generatedMarker+"\n")) || bytes.HasPrefix(data, []byte("// Code generated by lathe. DO NOT EDIT.\n"))
}

func validateOwnedPackage(root string) error {
	if err := validateGeneratedPath(root); err != nil {
		return err
	}
	ownership := bundleOwnership{}
	if filepath.Dir(root) == SkillBundleDir {
		path := filepath.Join(root, bundleOwnerFile)
		info, err := os.Lstat(path)
		if err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("unowned generated entry: %s", path)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(data, &ownership); err != nil || ownership.Marker != generatedMarker {
				return fmt.Errorf("invalid Skill bundle ownership file: %s", path)
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if os.IsNotExist(err) && path == root {
			return nil
		}
		if err != nil {
			return err
		}
		if path == root {
			if !entry.IsDir() {
				return fmt.Errorf("generated package is not a directory: %s", root)
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			if root == SkillBundleDir && filepath.Dir(path) == root {
				if err := validateOwnedPackage(path); err != nil {
					return err
				}
				return filepath.SkipDir
			}
			for file := range ownership.Files {
				if strings.HasPrefix(file, rel+"/") {
					return nil
				}
			}
			return fmt.Errorf("unexpected generated directory: %s", path)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unowned generated entry: %s", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if filepath.Dir(root) == SkillBundleDir && rel == bundleOwnerFile {
			return nil
		}
		if hash, ok := ownership.Files[rel]; ok && hash == fmt.Sprintf("%x", sha256.Sum256(data)) {
			return nil
		}
		if filepath.Dir(rel) == "." && hasGeneratedMarker(data) {
			return nil
		}
		return fmt.Errorf("refuse to remove unowned generated file: %s", path)
	})
}

func removeOwnedPackage(root string) error {
	if err := validateOwnedPackage(root); err != nil {
		return err
	}
	return os.RemoveAll(root)
}

func (o *Output) Write() error {
	if err := validateGeneratedTree(); err != nil {
		return err
	}
	for _, root := range o.remove {
		if err := validateOwnedPackage(root); err != nil {
			return err
		}
	}
	paths := slices.Sorted(maps.Keys(o.files))
	for _, path := range paths {
		if err := validateGeneratedPath(path); err != nil {
			return err
		}
		replaced := false
		for _, root := range o.remove {
			if strings.HasPrefix(path, root+string(filepath.Separator)) {
				replaced = true
			}
		}
		if replaced {
			continue
		}
		data, err := os.ReadFile(path)
		if err == nil && !hasGeneratedMarker(data) {
			return fmt.Errorf("refuse to overwrite unowned generated file: %s", path)
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if o.skillRoot != "" {
		if err := writeSkillDirectory(o.skillRoot, o.skillFiles); err != nil {
			return err
		}
	}
	for _, root := range o.remove {
		if err := os.RemoveAll(root); err != nil {
			return err
		}
	}
	for _, path := range paths {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, o.files[path], 0o644); err != nil {
			return err
		}
	}
	for _, report := range o.reports {
		fmt.Fprintln(os.Stderr, report)
	}
	return nil
}

func modulePath() (string, error) {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		return "", fmt.Errorf("read go.mod: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")), nil
		}
	}
	return "", fmt.Errorf("no module directive in go.mod")
}
