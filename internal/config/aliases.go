package config

import "strings"

// ExpandAlias expands a dot-command line once using aliases (e.g. "x": ".xray").
// Matching is case-insensitive and accepts alias keys with or without a leading '.'.
// Expansion never recurses, so self-referential or cyclic aliases are safe.
func ExpandAlias(line string, aliases map[string]string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || len(aliases) == 0 || !strings.HasPrefix(trimmed, ".") {
		return trimmed
	}
	cmd := trimmed
	rest := ""
	if idx := strings.IndexAny(trimmed, " \t"); idx >= 0 {
		cmd = trimmed[:idx]
		rest = strings.TrimSpace(trimmed[idx+1:])
	}
	bare := strings.TrimPrefix(cmd, ".")
	if bare == "" {
		return trimmed
	}
	target, ok := lookupAlias(aliases, cmd, bare)
	if !ok {
		return trimmed
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return trimmed
	}
	if rest == "" {
		return target
	}
	return target + " " + rest
}

func lookupAlias(aliases map[string]string, withDot, bare string) (string, bool) {
	if v, ok := aliases[bare]; ok {
		return v, true
	}
	if v, ok := aliases[withDot]; ok {
		return v, true
	}
	want := strings.ToLower(bare)
	for k, v := range aliases {
		if strings.ToLower(strings.TrimPrefix(strings.TrimSpace(k), ".")) == want {
			return v, true
		}
	}
	return "", false
}
