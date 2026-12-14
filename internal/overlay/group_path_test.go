package overlay

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExplicitEmptyGroupRejected(t *testing.T) {
	for _, value := range []string{"\"\"", "null"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "core.yaml"), []byte("commands:\n  list:\n    group: "+value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadDir(dir); err == nil {
			t.Fatalf("accepted explicit group %s", value)
		}
	}
}
