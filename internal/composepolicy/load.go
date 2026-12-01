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
	read      *[]string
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
	if err != nil || !within(resolved, l.stackPath) {
		return "", fmt.Errorf("%q must be a file inside the stack; include and extends may only use files inside the stack", reference)
	}
	*l.read = append(*l.read, resolved)
	return resolved, nil
}

func (l stackOnlyLoader) Dir(path string) string {
	return filepath.Dir(path)
}

func isRemoteReference(reference string) bool {
	return strings.Contains(reference, "://") || strings.HasPrefix(reference, "git@") || strings.HasPrefix(reference, "github.com/")
}

func loadProject(ctx context.Context, stackPath, projectName string, files docker.ComposeFiles) (*types.Project, []string, error) {
	names := []string{files.Main}
	if files.Override != "" {
		names = append(names, files.Override)
	}
	names = append(names, ".env")

	var paths, read []string
	for _, name := range names {
		path := filepath.Join(stackPath, name)
		resolved, err := filepath.EvalSymlinks(path)
		if errors.Is(err, os.ErrNotExist) && name == ".env" {
			continue
		}
		if err != nil || !within(resolved, stackPath) {
			return nil, nil, fmt.Errorf("%s must be a file inside the stack", name)
		}
		read = append(read, resolved)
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
			o.ResourceLoaders = append([]loader.ResourceLoader{stackOnlyLoader{stackPath: stackPath, read: &read}}, o.ResourceLoaders...)
		}),
	)
	if err != nil {
		return nil, nil, err
	}
	project, err := options.LoadProject(ctx)
	return project, read, err
}

func ParseStackContent(ctx context.Context, stackPath, fileName, content string) error {
	var read []string
	details := types.ConfigDetails{
		WorkingDir:  stackPath,
		ConfigFiles: []types.ConfigFile{{Filename: fileName, Content: []byte(content)}},
		Environment: types.Mapping{},
	}
	_, err := loader.LoadWithContext(ctx, details, func(o *loader.Options) {
		o.SetProjectName(loader.NormalizeProjectName(filepath.Base(stackPath)), true)
		o.Profiles = []string{"*"}
		o.SkipResolveEnvironment = true
		o.SkipResolveLabels = true
		o.ResourceLoaders = []loader.ResourceLoader{stackOnlyLoader{stackPath: stackPath, read: &read}}
	})
	return err
}
