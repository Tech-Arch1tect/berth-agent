package registryauth

import (
	"slices"
	"strings"

	"github.com/distribution/reference"
)

type Credential struct {
	Registry     string `json:"registry"`
	Username     string `json:"username"`
	Password     string `json:"password"`
	StackPattern string `json:"stack_pattern,omitempty"`
	ImagePattern string `json:"image_pattern"`
}

func OrderForStack(stackName string, candidates []Credential) []Credential {
	ordered := slices.Clone(candidates)
	slices.SortStableFunc(ordered, func(a, b Credential) int {
		return stackPatternRank(a.StackPattern, stackName) - stackPatternRank(b.StackPattern, stackName)
	})
	return ordered
}

func stackPatternRank(pattern, stackName string) int {
	switch pattern {
	case stackName:
		return 0
	case "*", "":
		return 2
	default:
		return 1
	}
}

func NormaliseRegistry(registry string) string {
	normalised := strings.ToLower(strings.TrimSpace(registry))
	normalised = strings.TrimPrefix(normalised, "https://")
	normalised = strings.TrimPrefix(normalised, "http://")
	normalised = strings.TrimSuffix(normalised, "/")
	if normalised == "index.docker.io" || normalised == "registry-1.docker.io" {
		return "docker.io"
	}
	return normalised
}

func Select(image string, candidates []Credential) *Credential {
	named, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return nil
	}
	registry := reference.Domain(named)
	names := []string{named.Name(), reference.FamiliarName(named)}

	var best, registryWide *Credential
	for i := range candidates {
		candidate := &candidates[i]
		if NormaliseRegistry(candidate.Registry) != registry {
			continue
		}
		if candidate.ImagePattern == "" {
			if registryWide == nil {
				registryWide = candidate
			}
			continue
		}
		if matchesAny(candidate.ImagePattern, names) && (best == nil || len(candidate.ImagePattern) > len(best.ImagePattern)) {
			best = candidate
		}
	}
	if best != nil {
		return best
	}
	return registryWide
}

func RegistryWide(candidates []Credential) []Credential {
	var wide []Credential
	for _, candidate := range candidates {
		registry := NormaliseRegistry(candidate.Registry)
		if candidate.ImagePattern == "" && !slices.ContainsFunc(wide, func(kept Credential) bool { return NormaliseRegistry(kept.Registry) == registry }) {
			wide = append(wide, candidate)
		}
	}
	return wide
}

func matchesAny(pattern string, names []string) bool {
	return slices.ContainsFunc(names, func(name string) bool { return PatternMatches(pattern, name) })
}

func PatternMatches(pattern, text string) bool {
	parts := strings.Split(strings.ToLower(pattern), "*")
	text = strings.ToLower(text)
	if len(parts) == 1 {
		return text == parts[0]
	}
	if !strings.HasPrefix(text, parts[0]) {
		return false
	}
	text = text[len(parts[0]):]
	for _, part := range parts[1 : len(parts)-1] {
		index := strings.Index(text, part)
		if index < 0 {
			return false
		}
		text = text[index+len(part):]
	}
	return strings.HasSuffix(text, parts[len(parts)-1])
}
