package archive

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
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

func writeOutput(root *os.Root, relative string, write func(io.Writer) error) error {
	file, err := createOutput(root, relative)
	if err != nil {
		return err
	}
	err = write(file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(relative)
	}
	return err
}

func closeAfter(err *error, closer io.Closer) {
	if closeErr := closer.Close(); *err == nil {
		*err = closeErr
	}
}

func createOutput(root *os.Root, relative string) (*os.File, error) {
	file, err := root.OpenFile(relative, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("%s already exists", relative)
	}
	if err != nil {
		return nil, rootError(relative, err)
	}
	return file, nil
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
