package archive

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var ErrOutsideStack = errors.New("path must be within the stack directory")

const escapeMessage = "path escapes from parent"

func isEscape(err error) bool {
	return err != nil && strings.Contains(err.Error(), escapeMessage)
}

func rootError(relative string, err error) error {
	if isEscape(err) {
		return fmt.Errorf("%w: %s", ErrOutsideStack, relative)
	}
	return err
}

func relativeWithin(base, relative string) (string, error) {
	anchor := string(os.PathSeparator) + "root"
	baseFull := filepath.Join(anchor, base)
	full := filepath.Join(baseFull, relative)
	inside, err := filepath.Rel(baseFull, full)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("%w: %s", ErrOutsideStack, relative)
	}
	return filepath.Rel(anchor, full)
}

func stackRelative(relative string) (string, error) {
	return relativeWithin(".", relative)
}
