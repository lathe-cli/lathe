package commandname

import "slices"

func ReservedRoots() []string {
	return []string{"__lathe", "auth", "commands", "completion", "help", "login", "search", "skill", "snip", "update"}
}

func Reserved(name string) bool {
	return slices.Contains(ReservedRoots(), name)
}
