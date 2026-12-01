package composepolicy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
)

type stackOnlyLoader struct {
	stackPath string
}

func (l stackOnlyLoader) Accept(string) bool {
	return true
}

func (l stackOnlyLoader) Load(_ context.Context, reference string) (string, error) {
	if isRemoteReference(reference) {
		return "", fmt.Errorf("%q is a remote reference; include and extends may only use files inside the stack", reference)
	}
	path := reference
	if !filepath.IsAbs(path) {
		path = filepath.Join(l.stackPath, path)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("%q cannot be resolved inside the stack", reference)
	}
	if !within(resolved, l.stackPath) {
		return "", fmt.Errorf("%q is outside the stack; include and extends may only use files inside the stack", reference)
	}
	return resolved, nil
}

func (l stackOnlyLoader) Dir(path string) string {
	return filepath.Dir(path)
}

func isRemoteReference(reference string) bool {
	return strings.Contains(reference, "://") || strings.HasPrefix(reference, "git@") || strings.HasPrefix(reference, "github.com/")
}

func loadProject(ctx context.Context, stackPath, projectName string, files docker.ComposeFiles) (*types.Project, error) {
	names := []string{files.Main}
	if files.Override != "" {
		names = append(names, files.Override)
	}
	names = append(names, ".env")

	var paths []string
	for _, name := range names {
		path := filepath.Join(stackPath, name)
		resolved, err := filepath.EvalSymlinks(path)
		if errors.Is(err, os.ErrNotExist) && name == ".env" {
			continue
		}
		if err != nil || !within(resolved, stackPath) {
			return nil, fmt.Errorf("%s must be a file inside the stack", name)
		}
		if name != ".env" {
			paths = append(paths, path)
		}
	}

	options, err := cli.NewProjectOptions(paths,
		cli.WithWorkingDirectory(stackPath),
		cli.WithName(projectName),
		cli.WithEnvFiles(),
		cli.WithDotEnv,
		cli.WithProfiles([]string{"*"}),
		cli.WithResolvedPaths(true),
		cli.WithoutEnvironmentResolution,
		cli.WithoutLabelsResolution,
		cli.WithLoadOptions(func(o *loader.Options) {
			o.ResourceLoaders = append([]loader.ResourceLoader{stackOnlyLoader{stackPath: stackPath}}, o.ResourceLoaders...)
		}),
	)
	if err != nil {
		return nil, err
	}
	return options.LoadProject(ctx)
}
