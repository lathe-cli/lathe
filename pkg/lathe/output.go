package lathe

import (
	"os"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

var agentOutputMarkers = []string{"AI_AGENT", "CLAUDECODE", "CODEX_SANDBOX", "CURSOR_AGENT", "ANTIGRAVITY_AGENT"}

func defaultOutputFormat(m *config.Manifest) (string, string) {
	format := "table"
	for _, name := range agentOutputMarkers {
		value := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
		if value != "" && value != "0" && value != "false" {
			format = "json"
			break
		}
	}
	if m == nil {
		return format, ""
	}
	if m.CLI.DefaultOutput != "" {
		format = runtime.NormalizeOutputFormat(m.CLI.DefaultOutput)
	}
	name := m.CLI.OutputEnv()
	if value := strings.ToLower(strings.TrimSpace(os.Getenv(name))); value != "" {
		value = runtime.NormalizeOutputFormat(value)
		if !slices.Contains([]string{"table", "json", "yaml", "raw"}, value) {
			return format, name
		}
		format = value
	}
	return format, ""
}
