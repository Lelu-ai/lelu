package server

import "strings"

// originalPlaceholder in a compute rule's safe_args stands for what the
// original call was aimed at, so redirected writes to different files land in
// different sandbox files.
const originalPlaceholder = "{original}"

// maxOriginalNameLen keeps the expanded name a valid file name (255 bytes on
// common filesystems) with room for a prefix or suffix in the policy.
const maxOriginalNameLen = 200

// originalTargetKeys are the argument and resource keys that name a call's
// target, most specific first.
var originalTargetKeys = []string{
	"path", "file_path", "filepath", "file", "filename", "target", "dest", "destination", "uri", "url", "id", "name",
}

// expandSafeArgs returns safeArgs with {original} replaced in every string.
// The policy's own map is shared between requests, so it is never modified.
func expandSafeArgs(safeArgs, args map[string]interface{}, resource map[string]string, action string) map[string]interface{} {
	if safeArgs == nil {
		return nil
	}
	return expandOriginal(safeArgs, originalName(args, resource, action)).(map[string]interface{})
}

func expandOriginal(v interface{}, name string) interface{} {
	switch t := v.(type) {
	case string:
		return strings.ReplaceAll(t, originalPlaceholder, name)
	case map[string]interface{}:
		out := make(map[string]interface{}, len(t))
		for k, e := range t {
			out[k] = expandOriginal(e, name)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(t))
		for i, e := range t {
			out[i] = expandOriginal(e, name)
		}
		return out
	default:
		return v
	}
}

// originalName is the call's target as a single file name: the first target
// argument, else the resource, else the action.
func originalName(args map[string]interface{}, resource map[string]string, action string) string {
	for _, k := range originalTargetKeys {
		if s, ok := args[k].(string); ok {
			if name := flattenName(s); name != "" {
				return name
			}
		}
	}
	for _, k := range originalTargetKeys {
		if name := flattenName(resource[k]); name != "" {
			return name
		}
	}
	if name := flattenName(action); name != "" {
		return name
	}
	return "unnamed"
}

// flattenName turns a caller-supplied target into one path segment. The caller
// is the agent being redirected, so nothing it sends may climb out of the
// sandbox directory: separators and anything else outside [A-Za-z0-9._-]
// become "_", and leading dots go, so "../../etc/passwd" is "etc_passwd".
func flattenName(s string) string {
	name := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, s)
	// The end of a path says the most about it, so a long one keeps its end.
	if len(name) > maxOriginalNameLen {
		name = name[len(name)-maxOriginalNameLen:]
	}
	return strings.TrimLeft(name, "._-")
}
