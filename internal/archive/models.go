package archive

import (
	"context"
	"os"
)

type CreateOptions struct {
	Format          string
	OutputPath      string
	IncludePaths    []string
	ExcludePatterns []string
	Compression     string
	exclusions      []exclusion
}

type ExtractOptions struct {
	ArchivePath     string
	DestinationPath string
	Overwrite       bool
	CreateDirs      bool
	budget          *extractBudget
}

type ProgressWriter interface {
	WriteMessage(msgType string, data string)
	WriteError(data string)
	WriteStdout(data string)
}

type ArchiveHandler interface {
	Create(ctx context.Context, root *os.Root, opts CreateOptions, writer ProgressWriter) error
	Extract(ctx context.Context, root *os.Root, opts ExtractOptions, writer ProgressWriter) error
}
