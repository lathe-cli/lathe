package maputil

import "maps"

func CloneNonEmpty[T any](in map[string]T) map[string]T {
	if len(in) == 0 {
		return nil
	}
	return maps.Clone(in)
}
