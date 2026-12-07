// Package social provides player tracking, chat logging, ring buffering, and client-side mute state.
package social

import (
	"strings"

	"mcproxy/internal/fsutil"
)

func writeAtomicJSON(path string, v any) error {
	return fsutil.WriteJSONAtomic(path, v, 0o600)
}

// StripFormatting removes Bedrock §-code sequences (e.g. §a, §l, §r) from s.
func StripFormatting(s string) string {
	if !strings.ContainsRune(s, '§') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	skipNext := false
	for _, r := range s {
		if skipNext {
			skipNext = false
			continue
		}
		if r == '§' {
			skipNext = true
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
