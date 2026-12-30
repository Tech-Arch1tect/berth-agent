package archive

import (
	"fmt"
	"path"
	"strings"
)

type exclusion struct {
	pattern  string
	fullPath bool
}

func parseExclusions(patterns []string) ([]exclusion, error) {
	exclusions := make([]exclusion, 0, len(patterns))
	for _, raw := range patterns {
		pattern := path.Clean(strings.TrimPrefix(raw, "/"))
		if pattern == "." || pattern == ".." || strings.HasPrefix(pattern, "../") {
			return nil, fmt.Errorf("exclude pattern %q does not name anything inside the stack", raw)
		}
		if strings.Contains(pattern, "**") {
			return nil, fmt.Errorf("exclude pattern %q is not supported: a name without a slash already matches in every folder", raw)
		}
		if _, err := path.Match(pattern, ""); err != nil {
			return nil, fmt.Errorf("invalid exclude pattern %q: %w", raw, err)
		}
		exclusions = append(exclusions, exclusion{
			pattern:  pattern,
			fullPath: strings.Contains(strings.TrimSuffix(raw, "/"), "/"),
		})
	}
	return exclusions, nil
}

func isExcluded(exclusions []exclusion, entry string) bool {
	for ; entry != "."; entry = path.Dir(entry) {
		for _, exclusion := range exclusions {
			target := path.Base(entry)
			if exclusion.fullPath {
				target = entry
			}
			if matched, _ := path.Match(exclusion.pattern, target); matched {
				return true
			}
		}
	}
	return false
}
