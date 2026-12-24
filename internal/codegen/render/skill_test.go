package render

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/overlay"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/internal/specsync"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestModuleReference_GroupDescription(t *testing.T) {
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "demo"}}
	module := SkillModule{Source: &sourceconfig.Source{Name: "users"}, Specs: []runtime.CommandSpec{{Group: "Users", GroupShort: "Manage user accounts", Use: "list", Method: "GET"}}}
	got := renderModuleReference(manifest, module, true)
	testutil.Require(t, strings.Contains(got, "## Users\n\n- Description: Manage user accounts\n\n"), "group description missing from reference: %s", got)
}

func TestBodySummary_TemplatedEnvelopeGuidesMergePath(t *testing.T) {
	got := bodySummary(&runtime.RequestBody{
		Required:  true,
		MediaType: "application/json",
		Template:  `{"query":"mutation($name:String!){createApp(name:$name){id}}","variables":{}}`,
		MergePath: "variables",
	})
	testutil.Check(t, strings.Contains(got, "variables") && strings.Contains(got, "--set"), "bodySummary = %q, want merge-path guidance", got)
}

func TestAuthSummary_SecurityRequirements(t *testing.T) {
	got := authSummary(&runtime.SecurityHint{
		Scopes: []string{"users`write"},
		Requirements: []runtime.SecurityRequirement{
			{},
			{Schemes: []runtime.SecurityScheme{
				{Name: "bearer`Auth", Type: "http", Scheme: "bearer"},
				{Name: "tenantKey", Type: "apiKey", In: "header", Param: "X-Tenant-Key"},
			}},
		},
	})
	for _, want := range []string{
		"required; scopes: `users'write`",
		"accepts:",
		"`anonymous`",
		"`bearer'Auth (http bearer)`",
		"`tenantKey (apiKey header X-Tenant-Key)`",
	} {
		testutil.Require(t, strings.Contains(got, want), "authSummary = %q, missing %q", got, want)
	}
}

func TestBodySummary_PlainBodyUnchanged(t *testing.T) {
	got := bodySummary(&runtime.RequestBody{Required: true, MediaType: "application/json"})
	if want := "required; media type `application/json`"; got != want {
		t.Errorf("bodySummary = %q, want %q", got, want)
	}
}

func TestRenderSkillDirectory_GeneratesSkillStructure(t *testing.T) {
	dir := t.TempDir()
	unsafeParamName := "type`\n**INJECT**"
	manifest := &config.Manifest{
		CLI:      config.CLIInfo{Name: "acmectl", Short: "Acme API CLI", HostEnv: "ACMECTL_HOST", ConfigDirEnv: "ACMECTL_CONFIG_DIR"},
		Contexts: map[string]config.ContextInfo{"organization": {Env: "ACMECTL_ORG_ID"}},
	}
	source := &sourceconfig.Source{
		Name:      "users",
		RepoURL:   "https://example.com/acme.git",
		PinnedTag: "v1.0.0",
		Backend:   sourceconfig.BackendOpenAPI3,
		OpenAPI3:  &sourceconfig.OpenAPI3Config{Files: []string{"openapi.yaml"}},
	}
	specs := []runtime.CommandSpec{
		{
			Group:   "Users",
			Use:     "create-user",
			Short:   "Raw summary",
			Method:  "POST",
			PathTpl: "/users",
			Params: []runtime.ParamSpec{
				{Name: unsafeParamName, Flag: "type", In: runtime.InQuery, GoType: "string", Required: true, Help: "Receiver type", Context: "organization"},
			},
			RequestBody: &runtime.RequestBody{Required: true, MediaType: "application/json"},
			Output: runtime.OutputHints{
				ListPath:          "items",
				ResponseMediaType: "application/json",
				Pagination:        &runtime.PaginationHint{Strategy: "cursor", TokenParam: "page_token"},
				Streaming:         &runtime.StreamingHint{Strategy: "sse"},
			},
			Security:   &runtime.SecurityHint{Scopes: []string{"users:write"}},
			SetContext: &runtime.ContextSetHint{Name: "organization", Param: unsafeParamName},
		},
		{Group: "Users", Use: "delete-user", Short: "Delete user", Method: "DELETE", PathTpl: "/users/{id}", Hidden: true},
		{
			Group:   "Reports",
			Use:     "download",
			Short:   "Download report",
			Method:  "GET",
			PathTpl: "/reports/{id}/download",
			Output:  runtime.OutputHints{ResponseMediaType: "application/pdf", Binary: true},
		},
	}
	merged := mustMergeOverlay(t, specs, map[string]overlay.Override{
		"create-user": {
			Short:         "Create a user",
			Group:         "Accounts",
			Example:       "acmectl users accounts create-user --set name=alice",
			Notes:         []string{"clusterFilter expects a cluster UUID."},
			Prerequisites: []string{"Find the cluster UUID first."},
			KnownErrors:   []overlay.KnownError{{Status: 400, Cause: "missing start/end"}},
			SearchTerms:   []string{"member", "invite"},
			Params:        map[string]overlay.ParamOverride{unsafeParamName: {Argument: "receiver"}},
		},
	})

	t.Chdir(dir)
	testutil.NoError(t, writeTestSkill("skills/acmectl", manifest, []SkillModule{{
		Source: source,
		State:  &specsync.State{Source: "users", Backend: "openapi3", SyncedFrom: "v1.0.0", RepoURL: "https://example.com/acme.git", ResolvedSHA: "abc123"},
		Flat:   true,
		Specs:  RewriteCommandExamples("acmectl", "users", merged, true),
	}}, SkillInclude{}, false))

	skill := readFile(t, dir, "skills/acmectl/SKILL.md")
	for _, want := range []string{
		"name: acmectl",
		"acmectl search \"<intent>\" --json",
		"acmectl commands --json",
		"acmectl commands show <path...> --json",
		"acmectl commands schema --json",
		"auth.required=true",
		"mutation",
		"dry_run",
		"not `read`",
		"explicit user confirmation",
		"references/modules/users.md",
		"flags[].input_modes",
		"error.code",
		"exit 0",
		"auth context status -o json",
		"When `output.binary` is present, success output is raw bytes.",
		"--<output.binary.flag> <new-path>",
		"never into the conversation",
		"acmectl __lathe verify --json",
		"provenance",
		"## Saved Snips",
		"acmectl snip list -o json",
		"acmectl snip set <name>",
		"suggest saving a snip without credentials",
	} {
		testutil.Check(t, strings.Contains(skill, want), "SKILL.md missing %q", want)
	}

	if marker := readFile(t, dir, "skills/acmectl/"+skillOwnerFile); !strings.Contains(marker, "lathe codegen") {
		t.Fatalf("owner marker missing expected content: %s", marker)
	}

	if _, err := os.Stat(filepath.Join(dir, "skills/acmectl/references/auth.md")); !os.IsNotExist(err) {
		t.Fatalf("auth.md should not be generated, stat err = %v", err)
	}

	openai := readFile(t, dir, "skills/acmectl/agents/openai.yaml")
	testutil.Require(t, strings.Contains(openai, "default_prompt:") && strings.Contains(openai, "$acmectl"), "openai.yaml missing default prompt: %s", openai)

	catalog := readFile(t, dir, "skills/acmectl/references/catalog.md")
	for _, want := range []string{"## Search", "## Full Catalog", "## Command Detail", "## Sensitive Flags", "## Schema", "input_modes", "body.runtime_schema", "--<flag>-env", "--<flag>-file", "--<flag>-stdin", "--set-str", "-o json", "error.http", "pause exits zero", "`mutation`", "`dry_run`", "catalog_schema_version", "surfaces", "other than `read`", "explicit user confirmation", "`binary.flag`", "output.binary.flag"} {
		testutil.Check(t, strings.Contains(catalog, want), "catalog.md missing %q", want)
	}

	module := readFile(t, dir, "skills/acmectl/references/modules/users.md")
	for _, want := range []string{
		"Repository: `https://example.com/acme.git`",
		"Resolved SHA: `abc123`",
		"## Accounts",
		"`acmectl accounts create-user`",
		"Summary: Create a user",
		"Auth: required; scopes: `users:write`",
		"Body: required; media type `application/json`",
		"argument 1 `[receiver]` or `--type` (query, required, context `organization` via `ACMECTL_ORG_ID`): Receiver type",
		"pagination `cursor`",
		"streaming `sse`",
		"binary response: write with --output-file <new-path> or - for stdout (exact flag in output.binary.flag)",
		"Notes:",
		"clusterFilter expects a cluster UUID.",
		"Prerequisites:",
		"Find the cluster UUID first.",
		"Known errors:",
		"HTTP 400: missing start/end",
		"Search terms: `member`, `invite`",
		"context `organization` via `ACMECTL_ORG_ID`",
		"Sets context `organization` from parameter `type` after success.",
		"Example: `acmectl accounts create-user --set name=alice`",
	} {
		testutil.Check(t, strings.Contains(module, want), "users.md missing %q", want)
	}
	testutil.Require(t, !strings.Contains(module, "Example: `acmectl users accounts create-user"), "module reference kept stale namespaced example:\n%s", module)
	testutil.Require(t, !strings.Contains(module, "delete-user") && !strings.Contains(module, "Raw summary"), "module reference leaked hidden command or raw overlay content:\n%s", module)
	testutil.Require(t, !strings.Contains(module, "**INJECT**"), "module reference contains injected parameter content:\n%s", module)
}

func TestRenderSkillDirectory_CloudflareAccessSetup(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	root := filepath.Join(dir, "skills", "acmectl")
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "acmectl"}}
	testutil.NoError(t, writeTestSkill("skills/acmectl", manifest, nil, SkillInclude{}, false))
	var guidance string
	for _, path := range []string{"SKILL.md", "references/catalog.md"} {
		body := readFile(t, root, path)
		_, section, found := strings.Cut(body, "## Cloudflare Access\n\n")
		testutil.Require(t, found, "%s lacks Access setup guidance", path)
		section, _, _ = strings.Cut(section, "\n## ")
		section = strings.TrimSpace(section)
		if guidance != "" {
			testutil.Require(t, section == guidance, "%s disagrees with SKILL.md Access setup", path)
		}
		guidance = section
		unsupported := strings.Index(section, "If no command has `auth.required=true`")
		supported := strings.Index(section, "Only if at least one command has `auth.required=true`")
		testutil.Require(t, unsupported >= 0 && supported > unsupported, "%s lacks separate support branches", path)
		stop := section[unsupported:supported]
		testutil.Require(t, strings.Contains(stop, "This CLI cannot enable Cloudflare Access in this version.") &&
			strings.Contains(stop, "Stop here.") && strings.Contains(stop, "Do not run the Access login or API login steps below."),
			"%s does not stop unsupported Access setup before login", path)
		previous := -1
		for _, step := range []string{
			"acmectl commands --include-hidden --json",
			"Read `auth.required` for every entry in `commands`.",
			"If no command has `auth.required=true`",
			"Stop here.",
			"Only if at least one command has `auth.required=true`",
			"Install `cloudflared`",
			"cloudflared access login --quiet https://api.example",
			"acmectl auth login --hostname api.example --cloudflare-access",
		} {
			position := strings.Index(section, step)
			testutil.Require(t, position > previous, "%s lacks ordered Access setup step %q", path, step)
			previous = position
		}
	}
}

func TestRenderModuleReference_SanitizesRepoURL(t *testing.T) {
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "acmectl"}}
	module := SkillModule{
		Source: &sourceconfig.Source{
			Name:      "users",
			RepoURL:   "https://user:secret@example.com/acme.git?token=x#frag",
			PinnedTag: "v1.0.0",
			Backend:   sourceconfig.BackendOpenAPI3,
			OpenAPI3:  &sourceconfig.OpenAPI3Config{Files: []string{"openapi.yaml"}},
		},
		State: &specsync.State{RepoURL: "https://example.com/acme.git", ResolvedSHA: "abc123"},
		Specs: []runtime.CommandSpec{{Group: "Users", Use: "list", Method: "GET"}},
	}
	got := renderModuleReference(manifest, module, true)
	for _, want := range []string{
		"Repository: `https://example.com/acme.git`",
		"Source kind: `git`",
		"Reproducible: yes",
	} {
		testutil.Require(t, strings.Contains(got, want), "module reference missing %q\n%s", want, got)
	}
	testutil.Require(t, !strings.Contains(got, "secret") && !strings.Contains(got, "token="), "module reference leaked credentials:\n%s", got)
}

func TestRenderModuleReference_MultipartUnsupportedProperties(t *testing.T) {
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "petstore"}}
	module := SkillModule{
		Source: &sourceconfig.Source{Name: "pets"},
		Specs: []runtime.CommandSpec{{
			Group:   "Uploads",
			Use:     "create",
			Method:  "POST",
			PathTpl: "/uploads",
			RequestBody: &runtime.RequestBody{
				MediaType:         "multipart/form-data",
				UnsupportedFields: []string{"extra", "x`\n**INJECT**"},
			},
			Params: []runtime.ParamSpec{
				{Name: "avatar", Flag: "avatar", In: runtime.InFormData, GoType: "string", Format: "binary", ContentType: "image/png", Help: "avatar"},
				{Name: "note", Flag: "note", In: runtime.InFormData, GoType: "string", ContentType: "text/plain", Help: "note"},
			},
		}},
	}
	got := renderModuleReference(manifest, module, true)
	testutil.Require(t, strings.Contains(got, "- Unsupported properties: `extra`, `x' **INJECT**` cannot be sent by this command."), "unsupported line missing:\n%s", got)
	testutil.Require(t, strings.Contains(got, "part content type `image/png`"), "content type missing:\n%s", got)
	testutil.Require(t, !strings.Contains(got, "text/plain"), "default text content type listed:\n%s", got)
}

func TestRenderModuleReference_FormatsExamples(t *testing.T) {
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "acmectl"}}
	module := SkillModule{
		Source: &sourceconfig.Source{Name: "users"},
		Specs: []runtime.CommandSpec{
			{
				Group:   "Users",
				Use:     "get-user",
				Short:   "Get user",
				Method:  "GET",
				PathTpl: "/users/{id}",
				Example: "acmectl users users get-user --id 123",
			},
			{
				Group:   "Users",
				Use:     "query-logs",
				Short:   "Query logs",
				Method:  "POST",
				PathTpl: "/logs/query",
				Example: "END=$(date +%s); START=$((END - 3600))\n" +
					"acmectl users users query-logs \\\n" +
					"  --start $START --end $END -o json\n" +
					"jq '.items[]'\n" +
					"acmectl users users get-user --id '123'\n" +
					"acmectl users users get-user --id \"124\"\n" +
					"acmectl users users get-user --id 'first\nacmectl users users get-user last'\n" +
					"acmectl users users get-user --id \\\nacmectl users users get-user\n" +
					"acmectl users users get-user --id 125",
			},
			{
				Group:   "Users",
				Use:     "create-user",
				Short:   "Create user",
				Method:  "POST",
				PathTpl: "/users",
				Examples: []runtime.CommandExample{{
					Summary:          "Create from JSON",
					Command:          "acmectl users users create-user --file user.json -o json",
					BodyShape:        []byte(`{"input":{"name":"..."}}`),
					OutputHints:      &runtime.ExampleOutputHints{IDPath: "data.createUser.id"},
					FollowUpCommands: []string{"acmectl users users get-user --id <id> -o json"},
				}},
			},
		},
	}

	got := renderModuleReference(manifest, module, false)
	for _, want := range []string{
		"- Example: `acmectl users users get-user --id 123`",
		"- Example:\n\n```\nEND=$(date +%s); START=$((END - 3600))\nacmectl users users query-logs \\\n  --start $START --end $END -o json\njq '.items[]'\nacmectl users users get-user --id '123'",
		"- Examples:\n  - Create from JSON\n    Command: `acmectl users users create-user --file user.json -o json`\n    Body shape: `{\"input\":{\"name\":\"...\"}}`\n    Output ID path: `data.createUser.id`\n    Follow-up commands:\n      - `acmectl users users get-user --id <id> -o json`",
	} {
		testutil.Require(t, strings.Contains(got, want), "module reference missing %q\nfull output:\n%s", want, got)
	}

	flatModule := module
	flatModule.Specs = RewriteCommandExamples(manifest.CLI.Name, moduleName(module), module.Specs, true)
	flat := renderModuleReference(manifest, flatModule, true)
	for _, want := range []string{
		"- Example: `acmectl users get-user --id 123`",
		"acmectl users query-logs \\\n  --start $START --end $END -o json",
		"acmectl users get-user --id '123'\nacmectl users get-user --id \"124\"\n" +
			"acmectl users get-user --id 'first\nacmectl users users get-user last'\n" +
			"acmectl users get-user --id \\\nacmectl users users get-user\n" +
			"acmectl users get-user --id 125\n```",
		"Command: `acmectl users create-user --file user.json -o json`",
	} {
		testutil.Require(t, strings.Contains(flat, want), "flat module reference missing %q\nfull output:\n%s", want, flat)
	}
}

func TestRenderModuleReference_NormalizesMultiWordGroupPaths(t *testing.T) {
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "acmectl"}}
	module := SkillModule{
		Source: &sourceconfig.Source{Name: "billing"},
		Specs: []runtime.CommandSpec{{
			Group:   "Payment API",
			Use:     "list-payments",
			Short:   "List payments",
			Method:  "GET",
			PathTpl: "/payments",
			Example: "acmectl billing payment api list-payments -o json",
		}},
	}

	namespacedModule := module
	namespacedModule.Specs = RewriteCommandExamples(manifest.CLI.Name, moduleName(module), module.Specs, false)
	namespaced := renderModuleReference(manifest, namespacedModule, false)
	testutil.Require(t, strings.Contains(namespaced, "### `acmectl billing payment list-payments`"), "namespaced module reference should use Cobra command name:\n%s", namespaced)
	testutil.Require(t, !strings.Contains(namespaced, "payment api list-payments"), "namespaced module reference kept unnormalized group path:\n%s", namespaced)

	flatModule := module
	flatModule.Specs = RewriteCommandExamples(manifest.CLI.Name, moduleName(module), module.Specs, true)
	flat := renderModuleReference(manifest, flatModule, true)
	for _, want := range []string{
		"### `acmectl payment list-payments`",
		"- Example: `acmectl payment list-payments -o json`",
	} {
		testutil.Require(t, strings.Contains(flat, want), "flat module reference missing %q\nfull output:\n%s", want, flat)
	}
	testutil.Require(t, !strings.Contains(flat, "payment api list-payments"), "flat module reference kept unnormalized group path:\n%s", flat)
}

func TestRenderModuleReference_GraphQLSourceSummary(t *testing.T) {
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "consolectl"}}
	maxDepth := 2
	module := SkillModule{
		Source: &sourceconfig.Source{
			Name:      "console",
			RepoURL:   "https://example.com/console.git",
			PinnedTag: "v3.0.0",
			Backend:   sourceconfig.BackendGraphQL,
			GraphQL: &sourceconfig.GraphQLConfig{
				Schema: "schema.graphql",
				Expose: &sourceconfig.GraphQLExpose{
					Queries:   []string{"app*"},
					Mutations: []string{"createApp"},
				},
				Groups: []sourceconfig.GraphQLGroupPolicy{
					{Match: []string{"app*"}, Group: "Applications"},
				},
				Output: []sourceconfig.GraphQLOutputPolicy{
					{Match: []string{"apps"}, ListPath: "data.apps.nodes", DefaultColumns: []string{"id", "name"}},
				},
				Selection: &sourceconfig.GraphQLSelectionPolicy{
					MaxDepth: &maxDepth,
					Prune:    []string{"App.secret"},
				},
			},
		},
		Specs: []runtime.CommandSpec{{
			Group:   "Applications",
			Use:     "apps",
			Short:   "List apps",
			Method:  "POST",
			PathTpl: "/graphql",
			RequestBody: &runtime.RequestBody{
				Required:  true,
				MediaType: "application/json",
				Template:  `{"query":"query apps { apps { id } }","variables":{}}`,
				MergePath: "variables",
			},
			Output: runtime.OutputHints{
				ListPath:       "data.apps.nodes",
				DefaultColumns: []string{"id", "name"},
			},
		}},
	}

	got := renderModuleReference(manifest, module, true)
	for _, want := range []string{
		"Backend: `graphql`",
		"Schema: `schema.graphql`",
		"Expose queries: `app*`",
		"Expose mutations: `createApp`",
		"Group policies: `1`",
		"Output policies: `1`",
		"Selection policy: max depth `2`; prune rules `1`",
		"Body: required; templated body, pass paths relative to `variables` (without the `variables.` prefix) to --set/--set-str, or a JSON object for `variables` to --file",
		"Output: list path `data.apps.nodes`; columns `id`, `name`",
	} {
		testutil.Require(t, strings.Contains(got, want), "graphql module reference missing %q\nfull output:\n%s", want, got)
	}
}

func TestRenderSkillDirectory_RejectsUnsafeRoot(t *testing.T) {
	err := ValidateSkillDirectoryWithInclude("", &config.Manifest{CLI: config.CLIInfo{Name: "x"}}, nil, SkillInclude{})
	testutil.Require(t, err != nil, "expected invalid root error")
}

func TestRenderSkillDirectory_RefusesExistingUnownedDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	root := filepath.Join("skills", "acmectl")
	testutil.NoError(t, os.MkdirAll(root, 0o755))
	testutil.NoError(t, os.WriteFile(filepath.Join(root, "sentinel.txt"), []byte("keep"), 0o644))

	err := writeTestSkill(root, &config.Manifest{CLI: config.CLIInfo{Name: "acmectl"}}, nil, SkillInclude{}, false)
	testutil.Require(t, err != nil, "expected unowned directory error")
	testutil.Require(t, strings.Contains(err.Error(), "refusing to remove"), "unexpected error: %v", err)
	if got := readFile(t, dir, "skills/acmectl/sentinel.txt"); got != "keep" {
		t.Fatalf("sentinel was changed: %q", got)
	}
}

func TestRenderSkillDirectory_RefusesLegacyOwnerMarker(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	root := filepath.Join("skills", "acmectl")
	testutil.NoError(t, os.MkdirAll(root, 0o755))
	testutil.NoError(t, os.WriteFile(filepath.Join(root, ".lathe-codegen-skill"), []byte("legacy marker\n"), 0o644))

	err := writeTestSkill(root, &config.Manifest{CLI: config.CLIInfo{Name: "acmectl"}}, nil, SkillInclude{}, false)
	testutil.Require(t, err != nil, "expected legacy owner marker to be rejected")
	testutil.Require(t, strings.Contains(err.Error(), "refusing to remove"), "unexpected error: %v", err)
	if got := readFile(t, dir, "skills/acmectl/.lathe-codegen-skill"); got != "legacy marker\n" {
		t.Fatalf("legacy marker was changed: %q", got)
	}
}

func TestRenderSkillDirectory_RegeneratesOwnedDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	root := filepath.Join("skills", "acmectl")
	testutil.NoError(t, os.MkdirAll(root, 0o755))
	testutil.NoError(t, os.WriteFile(filepath.Join(root, skillOwnerFile), []byte("old marker"), 0o644))
	testutil.NoError(t, os.WriteFile(filepath.Join(root, "stale.txt"), []byte("stale"), 0o644))

	testutil.NoError(t, writeTestSkill(root, &config.Manifest{CLI: config.CLIInfo{Name: "acmectl"}}, nil, SkillInclude{}, false))
	if _, err := os.Stat(filepath.Join(root, "stale.txt")); !os.IsNotExist(err) {
		t.Fatalf("stale file should be removed, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, skillOwnerFile)); err != nil {
		t.Fatalf("owner marker should be regenerated: %v", err)
	}
}

func readFile(t *testing.T, root string, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, path))
	testutil.Require(t, err == nil, "read %s: %v", path, err)
	return string(data)
}

func TestModuleReference_GroupDescriptionMarkdown(t *testing.T) {
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "demo"}}
	module := SkillModule{Specs: []runtime.CommandSpec{{Group: "Users", GroupShort: "```\nManage users", Use: "list", Method: "GET"}}}
	got := renderModuleReference(manifest, module, true)
	testutil.Require(t, strings.Contains(got, "- Description: ''' Manage users\n\n### `demo users list`"), "description must not open a code fence: %s", got)
}

func TestModuleReference_HiddenCommandShortcut(t *testing.T) {
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "demo"}}
	module := SkillModule{Source: &sourceconfig.Source{Name: "identity"}, Specs: []runtime.CommandSpec{{
		Group: "Identity", Use: "whoami", Hidden: true, Short: "Inspect current identity", Method: "GET", PathTpl: "/whoami", Security: &runtime.SecurityHint{Public: true},
		Shortcuts: []runtime.CommandShortcut{{Use: "whoami"}},
	}}}
	got := renderModuleReference(manifest, module, false)
	for _, want := range []string{"## Shortcuts", "### `demo whoami`", "- Summary: Inspect current identity", "- HTTP: `GET /whoami`", "- Auth: public", "- Body: none"} {
		testutil.Check(t, strings.Contains(got, want), "shortcut reference missing %q: %s", want, got)
	}
}

func TestSplitSkillReferences(t *testing.T) {
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "ctl"}}
	mod := SkillModule{Flat: true, Specs: []runtime.CommandSpec{
		{Group: "iam/roles", GroupDescriptions: map[string]string{"iam": "Identity"}, Use: "list", Short: strings.Repeat("a", 64*1024)},
		{Group: "iam-roles", Use: "get"},
		{Hidden: true, Shortcuts: []runtime.CommandShortcut{{Use: "whoami"}}},
	}}
	root := filepath.Join(t.TempDir(), "skill")
	const dir = "references/modules/module"
	files, _, err := prepareSkillDirectory(root, manifest, []SkillModule{mod}, SkillInclude{Files: map[string]SkillFileAction{dir + "/iam-roles.md": SkillFileOmit}})
	if err != nil {
		t.Fatal(err)
	}
	index := string(files[dir+".md"].body)
	if !strings.Contains(index, "ctl whoami") || strings.Contains(index, "iam-roles.md") || !strings.Contains(index, "(module/iam-roles-2.md)") || strings.Contains(index, "ctl iam-roles get") {
		t.Fatal("module index must link to the retained group and preserve the shortcut")
	}
	if _, ok := files[dir+"/iam-roles.md"]; ok || !strings.Contains(string(files[dir+"/iam-roles-2.md"].body), "ctl iam-roles get") {
		t.Fatal("group omission changed the surviving command or its path")
	}
	files, _, err = prepareSkillDirectory(root, manifest, []SkillModule{mod}, SkillInclude{Files: map[string]SkillFileAction{dir + ".md": SkillFileOmit}})
	if err != nil {
		t.Fatal(err)
	}
	for rel := range files {
		if strings.HasPrefix(rel, dir) {
			t.Fatalf("omitted module left %q", rel)
		}
	}
}

func renderModuleReference(manifest *config.Manifest, mod SkillModule, flat bool) string {
	mod.Flat = flat
	return renderModuleFiles(manifest, moduleReferences([]SkillModule{mod})[0], map[string]skillFile{}, SkillInclude{})
}
