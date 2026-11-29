package archive

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var ErrOutsideStack = errors.New("path must be within the stack directory")

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func resolveExisting(path string) (string, error) {
	rest := ""
	current := path
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			return filepath.Join(resolved, rest), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		rest = filepath.Join(filepath.Base(current), rest)
		current = parent
	}
}

func containedPath(root, relative string) (string, error) {
	full := filepath.Join(root, relative)
	if !within(root, full) {
		return "", fmt.Errorf("%w: %s", ErrOutsideStack, relative)
	}
	resolved, err := resolveExisting(full)
	if err != nil {
		return "", fmt.Errorf("cannot resolve %s: %w", relative, err)
	}
	if !within(root, resolved) {
		return "", fmt.Errorf("%w: %s", ErrOutsideStack, relative)
	}
	return resolved, nil
}

func StackPath(stackPath, relative string) (string, error) {
	root, err := filepath.EvalSymlinks(stackPath)
	if err != nil {
		return "", fmt.Errorf("cannot resolve stack directory: %w", err)
	}
	return containedPath(root, relative)
}
