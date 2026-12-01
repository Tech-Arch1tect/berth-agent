package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/tech-arch1tect/berth-agent/internal/validation"
)

var (
	ErrNoComposeFile        = errors.New("no compose file found")
	ErrAmbiguousComposeFile = errors.New("more than one compose file found, keep only one")
	ErrProjectNameCollision = errors.New("stacks share a compose project name")
	ErrComposeConfigFailed  = errors.New("docker compose could not load the compose file")
	ErrComposePolicy        = errors.New("the compose policy refuses this stack")
)

func ComposeUnusable(err error) bool {
	return errors.Is(err, ErrAmbiguousComposeFile) ||
		errors.Is(err, ErrProjectNameCollision) ||
		errors.Is(err, ErrComposeConfigFailed) ||
		errors.Is(err, ErrComposePolicy)
}

type ComposeFiles struct {
	Main     string
	Override string
}

func FindComposeFiles(stackPath string) (ComposeFiles, error) {
	main, err := findSingleFile(stackPath, cli.DefaultFileNames)
	if err != nil {
		return ComposeFiles{}, err
	}
	if main == "" {
		return ComposeFiles{}, ErrNoComposeFile
	}
	override, err := findSingleFile(stackPath, cli.DefaultOverrideFileNames)
	if err != nil {
		return ComposeFiles{}, err
	}
	return ComposeFiles{Main: main, Override: override}, nil
}

func findSingleFile(stackPath string, names []string) (string, error) {
	var found []string
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(stackPath, name)); err == nil {
			found = append(found, name)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("%w: %s", ErrAmbiguousComposeFile, strings.Join(found, ", "))
	}
}

var containerStartingCommands = []string{"up", "create", "start", "restart", "run"}

type ComposePolicy interface {
	CheckCompose(ctx context.Context, stackName, projectName string, files ComposeFiles, startsContainers bool) error
}

type CommandExecutor struct {
	stackLocation string
	policy        ComposePolicy
}

func NewCommandExecutor(stackLocation string, policy ComposePolicy) *CommandExecutor {
	return &CommandExecutor{
		stackLocation: stackLocation,
		policy:        policy,
	}
}

func (e *CommandExecutor) ComposeCommand(ctx context.Context, stackName string, args ...string) (*exec.Cmd, error) {
	stackPath, err := validation.SanitizeStackPath(e.stackLocation, stackName)
	if err != nil {
		return nil, fmt.Errorf("invalid stack name '%s': %w", stackName, err)
	}
	project, err := e.projectName(stackName)
	if err != nil {
		return nil, err
	}
	files, err := FindComposeFiles(stackPath)
	if err != nil {
		return nil, fmt.Errorf("stack '%s': %w", stackName, err)
	}
	if e.policy == nil {
		return nil, fmt.Errorf("%w: no compose policy is configured", ErrComposePolicy)
	}
	startsContainers := len(args) > 0 && slices.Contains(containerStartingCommands, args[0])
	if err := e.policy.CheckCompose(ctx, stackName, project, files, startsContainers); err != nil {
		return nil, err
	}

	composeArgs := []string{"compose", "-p", project, "-f", files.Main}
	if files.Override != "" {
		composeArgs = append(composeArgs, "-f", files.Override)
	}

	cmd := exec.CommandContext(ctx, "docker", append(composeArgs, args...)...)
	cmd.Dir = stackPath
	cmd.Env = []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=/tmp",
	}
	return cmd, nil
}

func (e *CommandExecutor) ComposeConfig(ctx context.Context, stackName string) ([]byte, error) {
	cmd, err := e.ComposeCommand(ctx, stackName, "config", "--format", "json")
	if err != nil {
		return nil, err
	}
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w (%v)", ErrComposeConfigFailed, err)
	}
	return output, nil
}

func (e *CommandExecutor) CheckProjectNameAvailable(stackName string) error {
	_, err := e.projectName(stackName)
	return err
}

func (e *CommandExecutor) projectName(stackName string) (string, error) {
	project := loader.NormalizeProjectName(stackName)
	entries, err := os.ReadDir(e.stackLocation)
	if err != nil {
		return "", fmt.Errorf("failed to read stack location: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() && entry.Name() != stackName && loader.NormalizeProjectName(entry.Name()) == project {
			return "", fmt.Errorf("%w: '%s' and '%s' both run as project '%s'", ErrProjectNameCollision, stackName, entry.Name(), project)
		}
	}
	return project, nil
}
