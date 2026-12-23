package sourceconfig

import (
	"fmt"
	"strings"
	"testing"
)

func TestLoadRejectsUnsafeRepoURLs(t *testing.T) {
	for _, repo := range []string{"--upload-pack=malicious", "ext::sh -c payload", "ftp://example.com/repo", "custom::payload"} {
		for _, dependency := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/dependency=%t", repo, dependency), func(t *testing.T) {
				body := fmt.Sprintf("sources:\n  demo:\n    repo_url: %q\n    pinned_tag: v1.0.0\n    backend: swagger\n    swagger:\n      files: [api.json]\n", repo)
				if dependency {
					body = fmt.Sprintf("sources:\n  demo:\n    local_path: .\n    backend: proto\n    proto:\n      staging: [{from: ., to: .}]\n      entries: [api.proto]\n      dependencies:\n        - kind: git\n          repo_url: %q\n          pinned_tag: v1.0.0\n          staging: [{from: ., to: .}]\n", repo)
				}
				if _, err := loadSources(t, body); err == nil {
					t.Fatal("unsafe repo_url accepted")
				}
			})
		}
	}
}

func TestLoadRequiresGoSourceIdentifier(t *testing.T) {
	for _, name := range []string{"api-name", "api.name", "2api", "type", "range", "API", "_", "ſpec"} {
		t.Run(name, func(t *testing.T) {
			body := fmt.Sprintf("sources:\n  %q:\n    local_path: .\n    backend: swagger\n    swagger:\n      files: [api.json]\n", name)
			if _, err := loadSources(t, body); err == nil {
				t.Fatal("invalid source identifier accepted")
			}
		})
	}
}

func TestLoadRejectsUnknownFieldsWithoutContent(t *testing.T) {
	base := "sources:\n  demo:\n    local_path: .\n    backend: swagger\n    swagger:\n      files: [api.json]\n"
	for _, body := range []string{base + "    pinned_tga: canary\n", strings.Replace(base, "files: [api.json]", "files: [api.json]\n      fle: canary", 1), base + "canary: true\n", strings.Replace(base, "files: [api.json]", "files: canary", 1)} {
		_, err := loadSources(t, body)
		if err == nil {
			t.Error("invalid YAML accepted")
			continue
		}
		if strings.Contains(err.Error(), "canary") {
			t.Error("YAML error disclosed file content")
		}
	}
}

func TestLoadRejectsLeadingDashProtoDependencyModule(t *testing.T) {
	cases := []struct {
		name string
		dep  string
	}{
		{
			name: "go_module-flag",
			dep: `        - kind: go_module
          module: -invalid-flag
          version: v1.0.0
          sum: h1:abcdefghijklmnopqrstuvwxyz
          staging: [{from: ., to: .}]
`,
		},
		{
			name: "go_module-reuse-flag",
			dep: `        - kind: go_module
          module: -reuse=/nonexistent/synthetic-file
          version: v1.0.0
          sum: h1:abcdefghijklmnopqrstuvwxyz
          staging: [{from: ., to: .}]
`,
		},
		{
			name: "buf-short-flag",
			dep: `        - kind: buf
          module: -o
          commit: 004180b77378443887d3b55cabc00384
          digest: b5:0123456789abcdef
          staging: [{from: ., to: .}]
`,
		},
		{
			name: "buf-long-flag",
			dep: `        - kind: buf
          module: --config=/nonexistent/synthetic.yaml
          commit: 004180b77378443887d3b55cabc00384
          digest: b5:0123456789abcdef
          staging: [{from: ., to: .}]
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := "sources:\n  demo:\n    local_path: .\n    backend: proto\n    proto:\n      staging: [{from: ., to: .}]\n      entries: [api.proto]\n      dependencies:\n" + tc.dep
			_, err := loadSources(t, body)
			if err == nil {
				t.Fatalf("leading-dash proto dependency module accepted")
			}
			if !strings.Contains(err.Error(), "proto.dependencies[0].module") {
				t.Fatalf("error = %v, want proto.dependencies[0].module rejection", err)
			}
		})
	}
}

func TestLoadAcceptsHyphenatedProtoDependencyModules(t *testing.T) {
	body := `sources:
  demo:
    local_path: .
    backend: proto
    proto:
      staging: [{from: ., to: .}]
      entries: [api.proto]
      dependencies:
        - kind: go_module
          module: github.com/lathe-cli/lathe
          version: v1.0.0
          sum: h1:abcdefghijklmnopqrstuvwxyz
          staging: [{from: ., to: .}]
        - kind: buf
          module: buf.build/my-org/my-repo
          commit: 004180b77378443887d3b55cabc00384
          digest: b5:0123456789abcdef
          staging: [{from: ., to: .}]
`
	if _, err := loadSources(t, body); err != nil {
		t.Fatalf("Load rejected valid hyphenated proto dependency modules: %v", err)
	}
}
