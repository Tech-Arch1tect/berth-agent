package archive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tech-arch1tect/berth-agent/internal/stackfile"
)

func walkIncluded(ctx context.Context, root *os.Root, opts CreateOptions, writer ProgressWriter, visit func(path string, info fs.FileInfo) error) error {
	for _, include := range opts.IncludePaths {
		err := fs.WalkDir(root.FS(), filepath.ToSlash(include), func(path string, entry fs.DirEntry, err error) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}

			if err != nil {
				writer.WriteError(fmt.Sprintf("Error accessing %s: %v", path, err))
				return nil
			}
			if path == opts.OutputPath {
				return nil
			}
			if isExcluded(opts.exclusions, path) {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}

			info, err := entry.Info()
			if err != nil {
				writer.WriteError(fmt.Sprintf("Error accessing %s: %v", path, err))
				return nil
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				writer.WriteStdout(fmt.Sprintf("Skipping %s: not a regular file", path))
				return nil
			}

			return visit(path, info)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func copyFromRoot(root *os.Root, path string, destination io.Writer) error {
	file, err := root.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	_, err = io.Copy(destination, file)
	return err
}

func extractEntry(root *os.Root, name string, isDir bool, perm fs.FileMode, open func() (io.ReadCloser, error), opts ExtractOptions, writer ProgressWriter) (bool, error) {
	extracted, err := writeEntry(root, name, isDir, perm, open, opts, writer)
	if errors.Is(err, ErrOutsideStack) || errors.Is(err, stackfile.ErrOutsideStack) || isEscape(err) {
		writer.WriteError(fmt.Sprintf("Skipping file outside destination: %s", name))
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("cannot extract %s: %w", name, err)
	}
	return extracted, nil
}

func writeEntry(root *os.Root, name string, isDir bool, perm fs.FileMode, open func() (io.ReadCloser, error), opts ExtractOptions, writer ProgressWriter) (bool, error) {
	path, err := relativeWithin(opts.DestinationPath, name)
	if err != nil {
		return false, err
	}
	if isDir {
		return false, root.MkdirAll(path, perm)
	}

	info, err := root.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if err == nil && !opts.Overwrite {
		writer.WriteStdout(fmt.Sprintf("Skipping existing file: %s", name))
		return false, nil
	}
	if err == nil && !info.Mode().IsRegular() {
		return false, errors.New("something that is not a file already has this name")
	}

	if err := root.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	target, err := stackfile.ResolveLink(root, path)
	if err != nil {
		return false, err
	}
	attributes, err := stackfile.AttributesFor(root, target, perm&^0o022)
	if err != nil {
		return false, err
	}

	source, err := open()
	if err != nil {
		return false, err
	}
	defer source.Close()

	if err := stackfile.Write(root, target, budgetReader{source, opts.budget}, attributes, !opts.Overwrite); err != nil {
		return false, err
	}
	return true, nil
}
