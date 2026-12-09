package render

import (
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/pkg/runtime"
)

func TestPathPatternLiteral(t *testing.T) {
	value, err := goLiteral(runtime.ParamSpec{Name: "name", Flag: "name", In: runtime.InPath, PathPattern: "projects/*/locations/*"})
	if err != nil || !strings.Contains(value, `PathPattern: "projects/*/locations/*"`) {
		t.Fatalf("literal = %s, %v", value, err)
	}
}
