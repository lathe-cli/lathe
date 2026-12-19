package commandname

import (
	"fmt"
	"strings"
)

func UseName(use string) string {
	fields := strings.Fields(use)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func Reserve(used map[string]bool, base string) string {
	candidate := base
	for n := 2; used[candidate]; n++ {
		candidate = fmt.Sprintf("%s-%d", base, n)
	}
	used[candidate] = true
	return candidate
}

func ValidateGroupPath(group string) error {
	for _, segment := range strings.Split(group, "/") {
		if segment == "" || segment == "." || segment == ".." || strings.HasPrefix(segment, "-") {
			return fmt.Errorf("invalid group path %q: each segment must be a command name", group)
		}
		for _, r := range segment {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
				continue
			}
			return fmt.Errorf("invalid group path %q: segments accept only letters, digits, dots, underscores, and hyphens", group)
		}
	}
	return nil
}
