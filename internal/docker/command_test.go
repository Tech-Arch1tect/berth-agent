package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type stubPolicy struct {
	err     error
	checked []string
}

func (p *stubPolicy) CheckCompose(_ context.Context, stackName, projectName string, files ComposeFiles, startsContainers bool) error {
	p.checked = append(p.checked, fmt.Sprintf("%s|%s|%s|%s|%t", stackName, projectName, files.Main, files.Override, startsContainers))
	return p.err
}

func allowingExecutor(stackLocation string) *CommandExecutor {
	return NewCommandExecutor(stackLocation, &stubPolicy{})
}

func makeStack(t *testing.T, stackLocation, name string, files ...string) string {
	t.Helper()
	stackPath := filepath.Join(stackLocation, name)
	if err := os.MkdirAll(stackPath, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(stackPath, file), []byte("services: {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return stackPath
}

func TestFindComposeFiles(t *testing.T) {
	tests := []struct {
		name    string
		files   []string
		want    ComposeFiles
		wantErr error
	}{
		{name: "legacy name only", files: []string{"docker-compose.yml"}, want: ComposeFiles{Main: "docker-compose.yml"}},
		{name: "main with override", files: []string{"compose.yaml", "compose.override.yml"}, want: ComposeFiles{Main: "compose.yaml", Override: "compose.override.yml"}},
		{name: "legacy override with modern main", files: []string{"compose.yml", "docker-compose.override.yaml"}, want: ComposeFiles{Main: "compose.yml", Override: "docker-compose.override.yaml"}},
		{name: "two main files", files: []string{"compose.yaml", "docker-compose.yml"}, wantErr: ErrAmbiguousComposeFile},
		{name: "two override files", files: []string{"compose.yaml", "compose.override.yml", "docker-compose.override.yml"}, wantErr: ErrAmbiguousComposeFile},
		{name: "override without main", files: []string{"compose.override.yml"}, wantErr: ErrNoComposeFile},
		{name: "empty directory", wantErr: ErrNoComposeFile},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stackPath := makeStack(t, t.TempDir(), "app", tt.files...)
			got, err := FindComposeFiles(stackPath)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v (files %+v)", tt.wantErr, err, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("expected %+v, got %+v", tt.want, got)
			}
		})
	}
}

func TestComposeCommandPinsProjectAndFiles(t *testing.T) {
	stackLocation := t.TempDir()
	stackPath := makeStack(t, stackLocation, "My.App", "compose.yaml", "compose.override.yml")

	cmd, err := allowingExecutor(stackLocation).ComposeCommand(t.Context(), "My.App", "down")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := []string{"docker", "compose", "-p", "myapp", "-f", "compose.yaml", "-f", "compose.override.yml", "down"}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("expected args %q, got %q", want, cmd.Args)
	}
	if cmd.Dir != stackPath {
		t.Fatalf("expected working directory %q, got %q", stackPath, cmd.Dir)
	}
}

func TestComposeCommandDoesNotInheritAgentEnvironment(t *testing.T) {
	t.Setenv("ACCESS_TOKEN", "agent-token-sentinel")
	stackLocation := t.TempDir()
	makeStack(t, stackLocation, "app", "compose.yaml")

	cmd, err := allowingExecutor(stackLocation).ComposeCommand(t.Context(), "app", "config")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cmd.Env == nil {
		t.Fatal("a nil environment makes the command inherit the agent's environment")
	}
	for _, entry := range cmd.Env {
		if strings.Contains(entry, "agent-token-sentinel") || strings.HasPrefix(entry, "ACCESS_TOKEN=") {
			t.Fatalf("agent environment reached the compose command: %q", entry)
		}
	}
}

func TestComposeCommandRefusesStacksSharingAProject(t *testing.T) {
	stackLocation := t.TempDir()
	makeStack(t, stackLocation, "a.b", "compose.yaml")
	makeStack(t, stackLocation, "ab", "compose.yaml")
	makeStack(t, stackLocation, "other", "compose.yaml")
	executor := allowingExecutor(stackLocation)

	for _, stackName := range []string{"a.b", "ab"} {
		if _, err := executor.ComposeCommand(t.Context(), stackName, "down"); !errors.Is(err, ErrProjectNameCollision) {
			t.Fatalf("stack %q: expected a project name collision, got %v", stackName, err)
		}
	}
	if _, err := executor.ComposeCommand(t.Context(), "other", "down"); err != nil {
		t.Fatalf("stack without a collision was refused: %v", err)
	}
}

func TestCheckProjectNameAvailable(t *testing.T) {
	stackLocation := t.TempDir()
	makeStack(t, stackLocation, "web", "compose.yaml")
	executor := allowingExecutor(stackLocation)

	if err := executor.CheckProjectNameAvailable("Web"); !errors.Is(err, ErrProjectNameCollision) {
		t.Fatalf("expected a new stack named Web to collide with web, got %v", err)
	}
	if err := executor.CheckProjectNameAvailable("web2"); err != nil {
		t.Fatalf("expected web2 to be available, got %v", err)
	}
}

func TestComposeCommandRefusesStackWithoutComposeFile(t *testing.T) {
	stackLocation := t.TempDir()
	if err := os.WriteFile(filepath.Join(stackLocation, "compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeStack(t, stackLocation, "empty")

	if _, err := allowingExecutor(stackLocation).ComposeCommand(t.Context(), "empty", "up"); !errors.Is(err, ErrNoComposeFile) {
		t.Fatalf("expected the empty stack to be refused instead of using a parent compose file, got %v", err)
	}
}

func TestComposeConfigFailureDoesNotCarryComposeOutput(t *testing.T) {
	binDir := t.TempDir()
	fakeDocker := "#!/bin/sh\necho 'root:secret-file-content' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(binDir, "docker"), []byte(fakeDocker), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	stackLocation := t.TempDir()
	makeStack(t, stackLocation, "app", "compose.yaml")

	_, err := allowingExecutor(stackLocation).ComposeConfig(t.Context(), "app")
	if !errors.Is(err, ErrComposeConfigFailed) || !ComposeUnusable(err) {
		t.Fatalf("expected a compose config failure, got %v", err)
	}
	if strings.Contains(err.Error(), "secret-file-content") {
		t.Fatalf("compose output reached the error: %v", err)
	}
}

func TestComposeCommandRunsNothingThePolicyRefuses(t *testing.T) {
	stackLocation := t.TempDir()
	makeStack(t, stackLocation, "My.App", "compose.yaml", "compose.override.yml")
	refusal := errors.Join(ErrComposePolicy, errors.New("service web: privileged needs the privileged grant"))
	policy := &stubPolicy{err: refusal}

	cmd, err := NewCommandExecutor(stackLocation, policy).ComposeCommand(t.Context(), "My.App", "down")
	if cmd != nil || !errors.Is(err, ErrComposePolicy) || !ComposeUnusable(err) {
		t.Fatalf("expected the policy refusal and no command, got %v, %v", cmd, err)
	}
	if want := []string{"My.App|myapp|compose.yaml|compose.override.yml|false"}; !slices.Equal(policy.checked, want) {
		t.Fatalf("policy checked %q, want %q", policy.checked, want)
	}
}

func TestComposeCommandRefusesWithoutAPolicy(t *testing.T) {
	stackLocation := t.TempDir()
	makeStack(t, stackLocation, "app", "compose.yaml")

	if _, err := NewCommandExecutor(stackLocation, nil).ComposeCommand(t.Context(), "app", "ps"); !errors.Is(err, ErrComposePolicy) {
		t.Fatalf("expected a refusal without a policy, got %v", err)
	}
}

func TestComposeCommandTellsThePolicyWhichCommandsStartContainers(t *testing.T) {
	stackLocation := t.TempDir()
	makeStack(t, stackLocation, "app", "compose.yaml")
	policy := &stubPolicy{}
	executor := NewCommandExecutor(stackLocation, policy)

	for _, command := range []string{"up", "restart", "config", "down"} {
		if _, err := executor.ComposeCommand(t.Context(), "app", command); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"app|app|compose.yaml||true", "app|app|compose.yaml||true", "app|app|compose.yaml||false", "app|app|compose.yaml||false"}
	if !slices.Equal(policy.checked, want) {
		t.Fatalf("policy checked %q, want %q", policy.checked, want)
	}
}
