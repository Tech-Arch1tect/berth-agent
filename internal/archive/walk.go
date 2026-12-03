package archive

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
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

			info, err := entry.Info()
			if err != nil {
				writer.WriteError(fmt.Sprintf("Error accessing %s: %v", path, err))
				return nil
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				writer.WriteStdout(fmt.Sprintf("Skipping %s: not a regular file", path))
				return nil
			}

			for _, pattern := range opts.ExcludePatterns {
				if matched, _ := filepath.Match(pattern, path); matched {
					return nil
				}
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

func extractEntry(root *os.Root, destination, name string, isDir bool, perm fs.FileMode, open func() (io.ReadCloser, error), opts ExtractOptions, writer ProgressWriter) (bool, error) {
	path, err := relativeWithin(destination, name)
	if err != nil {
		writer.WriteError(fmt.Sprintf("Skipping file outside destination: %s", name))
		return false, nil
	}

	if isDir {
		if err := root.MkdirAll(path, perm); err != nil {
			reportEntryError(writer, name, fmt.Sprintf("Failed to create directory %s: %v", path, err), err)
		}
		return false, nil
	}

	if _, err := root.Stat(path); err == nil && !opts.Overwrite {
		writer.WriteStdout(fmt.Sprintf("Skipping existing file: %s", name))
		return false, nil
	} else if isEscape(err) {
		reportEntryError(writer, name, "", err)
		return false, nil
	}

	if err := root.MkdirAll(filepath.Dir(path), 0755); err != nil {
		reportEntryError(writer, name, fmt.Sprintf("Failed to create parent directory for %s: %v", path, err), err)
		return false, nil
	}

	source, err := open()
	if err != nil {
		writer.WriteError(fmt.Sprintf("Failed to open file %s: %v", name, err))
		return false, nil
	}
	defer source.Close()

	outFile, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		reportEntryError(writer, name, fmt.Sprintf("Failed to create file %s: %v", path, err), err)
		return false, nil
	}

	written, err := io.Copy(outFile, io.LimitReader(source, opts.budget.remainingBytes()+1))
	outFile.Close()
	if limitErr := opts.budget.addBytes(written); limitErr != nil {
		_ = root.Remove(path)
		return false, limitErr
	}
	if err != nil {
		writer.WriteError(fmt.Sprintf("Failed to extract file %s: %v", name, err))
		return false, nil
	}
	return true, nil
}

func reportEntryError(writer ProgressWriter, name, message string, err error) {
	if isEscape(err) {
		writer.WriteError(fmt.Sprintf("Skipping file outside destination: %s", name))
		return
	}
	writer.WriteError(message)
}
