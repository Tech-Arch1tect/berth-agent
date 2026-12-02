package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/tech-arch1tect/berth-agent/internal/registryauth"
)

type pullRun struct {
	credential *registryauth.Credential
	services   []string
	options    []string
}

type composeServices struct {
	Services map[string]struct {
		Image      string         `json:"image"`
		PullPolicy string         `json:"pull_policy"`
		DependsOn  map[string]any `json:"depends_on"`
	} `json:"services"`
}

func optionValue(options []string, name string) string {
	for i, option := range options {
		if option == name && i+1 < len(options) {
			return options[i+1]
		}
		if value, found := strings.CutPrefix(option, name+"="); found {
			return value
		}
	}
	return ""
}

func planPulls(config []byte, request OperationRequest, credentials []registryauth.Credential) ([]pullRun, error) {
	var parsed composeServices
	if err := json.Unmarshal(config, &parsed); err != nil {
		return nil, fmt.Errorf("failed to read the compose configuration: %w", err)
	}

	var options []string
	var policyOverride string
	includeDependencies := false
	switch request.Command {
	case "pull":
		options = slices.DeleteFunc(slices.Clone(request.Options), func(option string) bool { return option == "--include-deps" })
		includeDependencies = slices.Contains(request.Options, "--include-deps")
	case "up":
		policyOverride = optionValue(request.Options, "--pull")
		if policyOverride == "never" {
			return nil, nil
		}
		options = []string{"--ignore-buildable"}
		if slices.Contains(request.Options, "--dry-run") {
			options = append(options, "--dry-run")
		}
		includeDependencies = !slices.Contains(request.Options, "--no-deps")
	default:
		return nil, fmt.Errorf("%s does not pull images", request.Command)
	}

	targets := request.Services
	if len(targets) == 0 {
		targets = slices.Collect(maps.Keys(parsed.Services))
	}
	selected := map[string]bool{}
	var include func(string) error
	include = func(name string) error {
		service, defined := parsed.Services[name]
		if !defined {
			return fmt.Errorf("service %s is not defined in the compose file", name)
		}
		if selected[name] {
			return nil
		}
		selected[name] = true
		if includeDependencies {
			for dependency := range service.DependsOn {
				if err := include(dependency); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, name := range targets {
		if err := include(name); err != nil {
			return nil, err
		}
	}

	var runs []pullRun
	for _, name := range slices.Sorted(maps.Keys(selected)) {
		service := parsed.Services[name]
		if service.Image == "" {
			continue
		}
		credential := registryauth.Select(service.Image, credentials)
		policy := policyOverride
		if request.Command == "up" && policy == "" && service.PullPolicy == "" {
			policy = "missing"
		}
		runOptions := options
		if policy != "" {
			runOptions = append(slices.Clone(options), "--policy", policy)
		}
		index := slices.IndexFunc(runs, func(run pullRun) bool {
			return run.credential == credential && slices.Equal(run.options, runOptions)
		})
		if index < 0 {
			runs = append(runs, pullRun{credential: credential, options: runOptions})
			index = len(runs) - 1
		}
		runs[index].services = append(runs[index].services, name)
	}
	return runs, nil
}

func withPullNever(options []string) []string {
	result := make([]string, 0, len(options)+2)
	for i := 0; i < len(options); i++ {
		switch {
		case options[i] == "--pull":
			i++
		case strings.HasPrefix(options[i], "--pull="):
		default:
			result = append(result, options[i])
		}
	}
	return append(result, "--pull", "never")
}

func (s *Service) pullPerCredential(ctx context.Context, operation *Operation, credentials []registryauth.Credential) error {
	config, err := s.commandExec.ComposeConfig(ctx, operation.StackName)
	if err != nil {
		return err
	}
	runs, err := planPulls(config, operation.Request, credentials)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if err := s.runPull(ctx, operation, run); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) runPull(ctx context.Context, operation *Operation, run pullRun) error {
	services := strings.Join(run.services, ", ")
	var credentials []registryauth.Credential
	if run.credential != nil {
		credentials = append(credentials, *run.credential)
		operation.Broadcaster.Broadcast(StreamTypeStdout, fmt.Sprintf("Pulling %s with the %s credential of %s", services, run.credential.Registry, run.credential.Username))
	} else {
		operation.Broadcaster.Broadcast(StreamTypeStdout, fmt.Sprintf("Pulling %s without a registry credential", services))
	}
	configDir, err := s.createTempDockerConfigWithBroadcast(ctx, credentials, operation.Broadcaster)
	if err != nil {
		return err
	}
	defer os.RemoveAll(configDir)

	args := append(append([]string{"pull"}, run.options...), "--")
	cmd, err := s.commandExec.ComposeCommand(ctx, operation.StackName, append(args, run.services...)...)
	if err != nil {
		return err
	}
	cmd.Env = append(cmd.Env, "DOCKER_CONFIG="+configDir)
	output, err := cmd.CombinedOutput()
	for line := range strings.SplitSeq(strings.TrimSpace(string(output)), "\n") {
		if line != "" {
			operation.Broadcaster.Broadcast(StreamTypeStdout, line)
		}
	}
	if err != nil {
		return fmt.Errorf("pulling %s failed: %w", services, err)
	}
	return nil
}
