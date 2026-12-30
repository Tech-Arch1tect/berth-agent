package archive

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

type TarHandler struct{}

func NewTarHandler() *TarHandler {
	return &TarHandler{}
}

func (h *TarHandler) Create(ctx context.Context, root *os.Root, opts CreateOptions, writer ProgressWriter) error {
	fileCount := 0
	err := writeOutput(root, opts.OutputPath, func(output io.Writer) error {
		return writeTar(ctx, root, opts, writer, output, &fileCount)
	})
	if err != nil {
		return fmt.Errorf("failed to create tar file: %w", err)
	}

	writer.WriteStdout(fmt.Sprintf("Archive created with %d files", fileCount))
	return nil
}

func writeTar(ctx context.Context, root *os.Root, opts CreateOptions, writer ProgressWriter, output io.Writer, fileCount *int) (err error) {
	if opts.Compression == "gzip" || strings.HasSuffix(opts.Format, ".gz") {
		gzWriter := gzip.NewWriter(output)
		defer closeAfter(&err, gzWriter)
		output = gzWriter
	}
	tarWriter := tar.NewWriter(output)
	defer closeAfter(&err, tarWriter)

	return walkIncluded(ctx, root, opts, writer, func(path string, info fs.FileInfo) error {
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}

		header.Name = path

		if err := tarWriter.WriteHeader(header); err != nil {
			return err
		}

		if !info.IsDir() {
			if err := copyFromRoot(root, path, tarWriter); err != nil {
				return err
			}

			*fileCount++
			if *fileCount%100 == 0 {
				writer.WriteStdout(fmt.Sprintf("Added %d files to archive...", *fileCount))
			}
		}

		return nil
	})
}

func (h *TarHandler) Extract(ctx context.Context, root *os.Root, opts ExtractOptions, writer ProgressWriter) error {
	file, err := root.Open(opts.ArchivePath)
	if err != nil {
		return fmt.Errorf("failed to open tar file: %w", rootError(opts.ArchivePath, err))
	}
	defer file.Close()

	content := bufio.NewReader(file)
	magic, err := content.Peek(2)
	if err != nil {
		return fmt.Errorf("failed to read tar file: %w", err)
	}

	var tarReader *tar.Reader
	if magic[0] == 0x1f && magic[1] == 0x8b {
		gzReader, err := gzip.NewReader(content)
		if err != nil {
			return fmt.Errorf("failed to create gzip reader: %w", err)
		}
		defer gzReader.Close()
		tarReader = tar.NewReader(gzReader)
	} else {
		tarReader = tar.NewReader(content)
	}

	if opts.CreateDirs {
		if err := root.MkdirAll(opts.DestinationPath, 0755); err != nil {
			return fmt.Errorf("failed to create destination directory: %w", rootError(opts.DestinationPath, err))
		}
	}

	fileCount := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("failed to read tar header: %w", err)
		}

		if err := opts.budget.countEntry(); err != nil {
			return err
		}

		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeDir {
			writer.WriteError(fmt.Sprintf("Skipping %s: not a regular file or directory", header.Name))
			continue
		}

		info := header.FileInfo()
		open := func() (io.ReadCloser, error) { return io.NopCloser(tarReader), nil }
		extracted, err := extractEntry(root, header.Name, info.IsDir(), info.Mode().Perm(), open, opts, writer)
		if err != nil {
			return err
		}
		if extracted {
			fileCount++
			if fileCount%100 == 0 {
				writer.WriteStdout(fmt.Sprintf("Extracted %d files...", fileCount))
			}
		}
	}

	writer.WriteStdout(fmt.Sprintf("Extracted %d files", fileCount))
	return nil
}
