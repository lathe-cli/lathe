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

	"github.com/lathe-cli/lathe/internal/commandname"
	"github.com/lathe-cli/lathe/internal/overlay"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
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
	Defs          map[string]*runtime.SchemaSpec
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
	Defs          map[string]*runtime.SchemaSpec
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

func skipBundleEntry(entry os.DirEntry) (bool, error) {
	if strings.HasPrefix(entry.Name(), ".") {
		if entry.IsDir() {
			return true, filepath.SkipDir
		}
		return true, nil
	}
	return entry.IsDir(), nil
}

func RenderSkillBundlePackage(skillDir, cliName string) error {
	if err := ValidateSkillOutputPath(skillDir); err != nil {
		return err
	}
	files := map[string]skillFile{}
	if err := filepath.WalkDir(skillDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if skip, err := skipBundleEntry(entry); skip {
			return err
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
	output.legacySkillRoot = skillDir
	if err := output.bundle(files, cliName); err != nil {
		return err
	}
	return output.Write()
}

type Output struct {
	reports         []string
	files           map[string][]byte
	remove          []string
	skillRoot       string
	legacySkillRoot string
	skillFiles      map[string]skillFile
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
	if err := sourceconfig.ValidateSourceID(name); err != nil {
		return fmt.Errorf("invalid module output name %q: %w", name, err)
	}
	if cliName == "" {
		cliName = name
	}
	path := filepath.Join(GeneratedRoot, name, name+"_gen.go")
	ops, defs := collectCommandSchemaDefs(specs)
	if err := o.goFile(path, moduleTmpl, moduleCtx{Module: name, CLIName: cliName, RuntimePkg: RuntimePkg, SchemaVersion: runtime.SchemaVersion, Defs: defs, Ops: ops}); err != nil {
		return err
	}
	o.reports = append(o.reports, fmt.Sprintf("wrote %s: %d commands", path, len(specs)))
	return nil
}

func (o *Output) ModulesGen(modules []ModuleMount, opts ModulesGenOptions) error {
	seen := make(map[string]bool, len(modules))
	for _, m := range modules {
		if err := sourceconfig.ValidateSourceID(m.Name); err != nil {
			return fmt.Errorf("invalid module name %q: %w", m.Name, err)
		}
		if seen[m.Name] {
			return fmt.Errorf("module name %q is mounted more than once", m.Name)
		}
		seen[m.Name] = true
	}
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
	wfSpecs, defs := collectWorkflowSchemaDefs(specs)
	if err := o.goFile(path, workflowsTmpl, workflowCtx{RuntimePkg: RuntimePkg, Defs: defs, Specs: wfSpecs, SchemaVersion: runtime.SchemaVersion}); err != nil {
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
	if err := validateLocalSkillOutputPath(root); err != nil {
		return err
	}
	files, count, err := prepareSkillDirectory(root, manifest, modules, include)
	if err != nil {
		return err
	}
	o.skillRoot, o.skillFiles = filepath.Clean(root), files
	o.reports = append(o.reports, fmt.Sprintf("wrote %s: %d modules", o.skillRoot, count))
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
	root := commandname.SkillDirName(cliName)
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
	return validateNoSymlinks(".", clean, "generated output")
}

func validateNoSymlinks(base, rel, label string) error {
	cleanRel := filepath.Clean(rel)
	if !filepath.IsLocal(cleanRel) {
		return fmt.Errorf("%s must stay inside the project: %s", label, rel)
	}
	if cleanRel == "." {
		return nil
	}
	current := base
	components := strings.Split(cleanRel, string(filepath.Separator))
	for i, component := range components {
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s contains a symlink: %s", label, current)
		}
		if i < len(components)-1 && !info.IsDir() {
			return fmt.Errorf("%s parent is not a directory: %s", label, current)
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
	return validateOwnedPackageWithSkillRoot(root, "")
}

type legacyBundlePolicy struct {
	active bool
	files  map[string][][sha256.Size]byte
}

func loadLegacyBundlePolicy(bundleRoot, skillRoot string) (legacyBundlePolicy, error) {
	genPath := filepath.Join(SkillBundleDir, "skillbundle_gen.go")
	info, err := os.Lstat(genPath)
	if err != nil {
		if os.IsNotExist(err) {
			return legacyBundlePolicy{}, nil
		}
		return legacyBundlePolicy{}, err
	}
	if !info.Mode().IsRegular() {
		return legacyBundlePolicy{}, nil
	}
	genData, err := os.ReadFile(genPath)
	if err != nil {
		return legacyBundlePolicy{}, err
	}
	if !hasGeneratedMarker(genData) || !bytes.Contains(genData, []byte(fmt.Sprintf("\nconst Root = %q\n", filepath.Base(bundleRoot)))) {
		return legacyBundlePolicy{}, nil
	}
	candidates := []string{}
	if skillRoot != "" {
		candidates = append(candidates, skillRoot)
	}
	defaultSkillRoot := filepath.Join("skills", filepath.Base(bundleRoot))
	if defaultSkillRoot != skillRoot {
		candidates = append(candidates, defaultSkillRoot)
	}
	for _, candidate := range candidates {
		if err := ValidateSkillOutputPath(candidate); err != nil {
			return legacyBundlePolicy{}, nil
		}
		info, err := os.Lstat(candidate)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return legacyBundlePolicy{}, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return legacyBundlePolicy{}, nil
		}
		if err := verifySkillDirectoryOwned(candidate); err != nil {
			return legacyBundlePolicy{}, nil
		}
		allowed := map[string][][sha256.Size]byte{}
		if err := filepath.WalkDir(candidate, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == candidate {
				return nil
			}
			if skip, err := skipBundleEntry(entry); skip {
				return err
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(candidate, path)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			slash := filepath.ToSlash(rel)
			digests := [][sha256.Size]byte{sha256.Sum256(data)}
			if filepath.Ext(rel) == ".md" {
				digests = append(digests, sha256.Sum256(normalizeSkillMarkdown(data)))
			}
			allowed[slash] = digests
			return nil
		}); err != nil {
			return legacyBundlePolicy{}, err
		}
		return legacyBundlePolicy{active: true, files: allowed}, nil
	}
	return legacyBundlePolicy{active: true}, nil
}

func isLegacySkillBundleDir(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return false
		}
	}
	switch {
	case rel == "agents", strings.HasPrefix(rel, "agents/"),
		rel == "assets", strings.HasPrefix(rel, "assets/"),
		rel == "references", strings.HasPrefix(rel, "references/"),
		rel == "scripts", strings.HasPrefix(rel, "scripts/"):
		return true
	default:
		return false
	}
}

func validateOwnedPackageWithSkillRoot(root, skillRoot string) error {
	if err := validateGeneratedPath(root); err != nil {
		return err
	}
	ownership := bundleOwnership{}
	legacy := legacyBundlePolicy{}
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
		} else if os.IsNotExist(err) {
			legacy, err = loadLegacyBundlePolicy(root, skillRoot)
			if err != nil {
				return err
			}
		} else {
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
				if err := validateOwnedPackageWithSkillRoot(path, skillRoot); err != nil {
					return err
				}
				return filepath.SkipDir
			}
			for file := range ownership.Files {
				if strings.HasPrefix(file, rel+"/") {
					return nil
				}
			}
			if legacy.active {
				if legacy.files != nil {
					for file := range legacy.files {
						if strings.HasPrefix(file, rel+"/") {
							return nil
						}
					}
				} else if isLegacySkillBundleDir(rel) {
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
		if legacy.active {
			if legacy.files != nil {
				if digests, ok := legacy.files[rel]; ok && slices.Contains(digests, sha256.Sum256(data)) {
					return nil
				}
			} else if _, err := normalizeSkillRel(rel); err == nil {
				return nil
			}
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
	if o.skillRoot != "" {
		if err := validateLocalSkillOutputPath(o.skillRoot); err != nil {
			return err
		}
		if err := verifySkillDirectoryOwned(o.skillRoot); err != nil {
			return err
		}
	}
	legacySkillRoot := o.skillRoot
	if legacySkillRoot == "" {
		legacySkillRoot = o.legacySkillRoot
	}
	for _, root := range o.remove {
		if err := validateOwnedPackageWithSkillRoot(root, legacySkillRoot); err != nil {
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
