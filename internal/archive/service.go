package archive

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Service struct {
	handlers        map[string]ArchiveHandler
	maxExtractBytes int64
}

func NewService(maxExtractBytes int64) *Service {
	return &Service{
		maxExtractBytes: maxExtractBytes,
		handlers: map[string]ArchiveHandler{
			"zip":    NewZipHandler(),
			"tar":    NewTarHandler(),
			"tar.gz": NewTarHandler(),
		},
	}
}

func (s *Service) CreateArchive(ctx context.Context, basePath string, opts CreateOptions, writer ProgressWriter) error {
	handler, exists := s.handlers[opts.Format]
	if !exists {
		return fmt.Errorf("unsupported format: %s", opts.Format)
	}

	if len(opts.IncludePaths) == 0 {
		opts.IncludePaths = []string{"."}
	}

	if opts.OutputPath == "" {
		return fmt.Errorf("output path is required")
	}

	exclusions, err := parseExclusions(opts.ExcludePatterns)
	if err != nil {
		return err
	}

	root, err := os.OpenRoot(basePath)
	if err != nil {
		return fmt.Errorf("cannot open stack directory: %w", err)
	}
	defer root.Close()

	outputPath, err := stackRelative(opts.OutputPath)
	if err != nil {
		return err
	}
	includes := make([]string, 0, len(opts.IncludePaths))
	for _, include := range opts.IncludePaths {
		relative, err := stackRelative(include)
		if err != nil {
			return err
		}
		if _, err := root.Stat(relative); os.IsNotExist(err) {
			return fmt.Errorf("path to include not found: %s", include)
		} else if err != nil {
			return rootError(include, err)
		}
		includes = append(includes, relative)
	}

	opts.OutputPath = outputPath
	opts.IncludePaths = includes
	opts.exclusions = exclusions
	writer.WriteStdout(fmt.Sprintf("Creating %s archive: %s", opts.Format, filepath.Base(outputPath)))

	return handler.Create(ctx, root, opts, writer)
}

func (s *Service) ExtractArchive(ctx context.Context, basePath string, opts ExtractOptions, writer ProgressWriter) error {
	if opts.ArchivePath == "" {
		return fmt.Errorf("archive path is required")
	}

	if opts.DestinationPath == "" {
		opts.DestinationPath = "."
	}

	archivePath, err := stackRelative(opts.ArchivePath)
	if err != nil {
		return err
	}
	destinationPath, err := stackRelative(opts.DestinationPath)
	if err != nil {
		return err
	}

	root, err := os.OpenRoot(basePath)
	if err != nil {
		return fmt.Errorf("cannot open stack directory: %w", err)
	}
	defer root.Close()

	if _, err := root.Stat(archivePath); err != nil {
		if isEscape(err) {
			return rootError(opts.ArchivePath, err)
		}
		if os.IsNotExist(err) {
			return fmt.Errorf("archive not found: %s", filepath.Base(archivePath))
		}
	}
	if _, err := root.Stat(destinationPath); isEscape(err) {
		return rootError(opts.DestinationPath, err)
	}

	format := s.detectFormat(archivePath)
	handler, exists := s.handlers[format]
	if !exists {
		return fmt.Errorf("unsupported archive format: %s", format)
	}

	opts.ArchivePath = archivePath
	opts.DestinationPath = destinationPath
	opts.budget = &extractBudget{maxBytes: s.maxExtractBytes, maxEntries: MaxExtractEntries}

	writer.WriteStdout(fmt.Sprintf("Extracting archive: %s", filepath.Base(archivePath)))

	return handler.Extract(ctx, root, opts, writer)
}

func (s *Service) detectFormat(archivePath string) string {
	ext := strings.ToLower(filepath.Ext(archivePath))

	if ext == ".zip" {
		return "zip"
	}

	if ext == ".tar" || strings.HasSuffix(strings.ToLower(archivePath), ".tar.gz") {
		if strings.HasSuffix(strings.ToLower(archivePath), ".tar.gz") {
			return "tar.gz"
		}
		return "tar"
	}

	return ext
}
