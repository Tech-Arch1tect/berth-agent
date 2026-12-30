package archive

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
)

type ZipHandler struct{}

func NewZipHandler() *ZipHandler {
	return &ZipHandler{}
}

func (h *ZipHandler) Create(ctx context.Context, root *os.Root, opts CreateOptions, writer ProgressWriter) error {
	fileCount := 0
	err := writeOutput(root, opts.OutputPath, func(output io.Writer) error {
		return writeZip(ctx, root, opts, writer, output, &fileCount)
	})
	if err != nil {
		return fmt.Errorf("failed to create zip file: %w", err)
	}

	writer.WriteStdout(fmt.Sprintf("Archive created with %d files", fileCount))
	return nil
}

func writeZip(ctx context.Context, root *os.Root, opts CreateOptions, writer ProgressWriter, output io.Writer, fileCount *int) (err error) {
	zipWriter := zip.NewWriter(output)
	defer closeAfter(&err, zipWriter)

	return walkIncluded(ctx, root, opts, writer, func(path string, info fs.FileInfo) error {
		if info.IsDir() {
			return nil
		}

		fileHeader, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		fileHeader.Name = path
		fileHeader.Method = zip.Deflate

		w, err := zipWriter.CreateHeader(fileHeader)
		if err != nil {
			return err
		}

		if err := copyFromRoot(root, path, w); err != nil {
			return err
		}

		*fileCount++
		if *fileCount%100 == 0 {
			writer.WriteStdout(fmt.Sprintf("Added %d files to archive...", *fileCount))
		}

		return nil
	})
}

func (h *ZipHandler) Extract(ctx context.Context, root *os.Root, opts ExtractOptions, writer ProgressWriter) error {
	archiveFile, err := root.Open(opts.ArchivePath)
	if err != nil {
		return fmt.Errorf("failed to open zip file: %w", rootError(opts.ArchivePath, err))
	}
	defer archiveFile.Close()

	archiveInfo, err := archiveFile.Stat()
	if err != nil {
		return fmt.Errorf("failed to open zip file: %w", err)
	}

	reader, err := zip.NewReader(archiveFile, archiveInfo.Size())
	if err != nil {
		return fmt.Errorf("failed to open zip file: %w", err)
	}

	if opts.CreateDirs {
		if err := root.MkdirAll(opts.DestinationPath, 0755); err != nil {
			return fmt.Errorf("failed to create destination directory: %w", rootError(opts.DestinationPath, err))
		}
	}

	fileCount := 0
	for _, file := range reader.File {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		if err := opts.budget.countEntry(); err != nil {
			return err
		}

		info := file.FileInfo()
		if !info.IsDir() && !info.Mode().IsRegular() {
			writer.WriteError(fmt.Sprintf("Skipping %s: not a regular file or directory", file.Name))
			continue
		}

		extracted, err := extractEntry(root, file.Name, info.IsDir(), info.Mode().Perm(), func() (io.ReadCloser, error) { return file.Open() }, opts, writer)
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
