package proto

import (
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
)

func TestPathPatternSurvivesNormalization(t *testing.T) {
	for _, pattern := range []string{"projects/*/locations/*", "objects/**", "*", "**"} {
		t.Run(pattern, func(t *testing.T) {
			fds := buildGoogleAPIHTTPGet()
			rule := &annotations.HttpRule{Pattern: &annotations.HttpRule_Get{Get: "/v1/{id=" + pattern + "}:get"}}
			proto.SetExtension(fds.File[0].Service[0].Method[0].Options, annotations.E_Http, rule)
			mod := parseDescriptors(t, fds)
			if mod.Operations[0].Path != "/v1/{id}:get" || mod.Operations[0].Parameters[0].PathPattern != pattern {
				t.Fatalf("raw = %+v", mod.Operations[0])
			}
			spec := normalize.Normalize(mod)[0]
			if spec.PathTpl != "/v1/{id}:get" || spec.Params[0].PathPattern != pattern || spec.Params[0].In != runtime.InPath {
				t.Fatalf("normalized = %+v", spec)
			}
		})
	}
}

func TestPathTemplateRejectsInvalidPatterns(t *testing.T) {
	for _, path := range []string{"/v1/{id=}", "/v1/{id=a//b}", "/v1/{id=a/../b}", "/v1/{id=a/**/b}", "/v1/{id=**}/tail", "/v1/{id=a*}", "/v1/{id}/{id}", "/v1/{id=abc", "/v1/{id={x}}"} {
		if _, _, err := parsePathVars(path); err == nil {
			t.Errorf("accepted %s", path)
		}
	}
	vars, path, err := parsePathVars("/v1/{parent=organizations/*/projects/*}/items/{id}")
	if err != nil || path != "/v1/{parent}/items/{id}" || len(vars) != 2 || !strings.Contains(vars[0].pattern, "organizations") {
		t.Fatalf("parse = %+v %s %v", vars, path, err)
	}
}
