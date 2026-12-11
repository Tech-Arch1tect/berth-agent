package operations

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/validation"
)

func TestExecRequestsNeedOneServiceACommandAndATimeout(t *testing.T) {
	valid := OperationRequest{Command: "exec", Services: []string{"app"}, Options: []string{"php", "artisan", "down"}, TimeoutSeconds: 60}
	if err := ValidateOperationRequest(valid, 20); err != nil {
		t.Fatalf("valid exec refused: %v", err)
	}

	for name, change := range map[string]func(*OperationRequest){
		"no service":           func(r *OperationRequest) { r.Services = nil },
		"two services":         func(r *OperationRequest) { r.Services = []string{"app", "db"} },
		"no command":           func(r *OperationRequest) { r.Options = nil },
		"empty command":        func(r *OperationRequest) { r.Options = []string{"", "x"} },
		"NUL in an argument":   func(r *OperationRequest) { r.Options = []string{"sh", "-c", "a\x00b"} },
		"too many arguments":   func(r *OperationRequest) { r.Options = make([]string, maxExecArguments+1); r.Options[0] = "echo" },
		"no timeout":           func(r *OperationRequest) { r.TimeoutSeconds = 0 },
		"timeout over a day":   func(r *OperationRequest) { r.TimeoutSeconds = maxExecTimeoutSeconds + 1 },
		"with backup password": func(r *OperationRequest) { r.BackupPassword = "secret" },
	} {
		request := valid
		change(&request)
		if err := ValidateOperationRequest(request, 20); !errors.Is(err, ErrInvalidOption) {
			t.Errorf("%s: got %v", name, err)
		}
	}

	for _, service := range []string{"-T", "--privileged", "web db"} {
		request := valid
		request.Services = []string{service}
		if err := ValidateOperationRequest(request, 20); !errors.Is(err, validation.ErrInvalidServiceName) {
			t.Errorf("service %q: got %v", service, err)
		}
	}
}

func TestOnlyExecAcceptsATimeout(t *testing.T) {
	err := ValidateOperationRequest(OperationRequest{Command: "up", TimeoutSeconds: 30}, 20)
	if !errors.Is(err, ErrInvalidOption) {
		t.Fatalf("up with a timeout: %v", err)
	}
}

type allowAllPolicy struct{ startsContainers []bool }

func (p *allowAllPolicy) CheckCompose(_ context.Context, _, _ string, _ docker.ComposeFiles, startsContainers bool) error {
	p.startsContainers = append(p.startsContainers, startsContainers)
	return nil
}

func TestExecPassesTheArgumentsToComposeExecUnchanged(t *testing.T) {
	stacks := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stacks, "shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stacks, "shop", "compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	policy := &allowAllPolicy{}
	service := &Service{commandExec: docker.NewCommandExecutor(stacks, policy)}

	arguments := []string{"sh", "-c", "pg_dump -U app shop > /backups/$(date +%F).sql; echo '--'", "--"}
	cmd, err := service.buildCommand(t.Context(), "shop", OperationRequest{Command: "exec", Services: []string{"db"}, Options: arguments, TimeoutSeconds: 30})
	if err != nil {
		t.Fatal(err)
	}
	exec := slices.Index(cmd.Args, "exec")
	if exec < 0 {
		t.Fatalf("no exec in %v", cmd.Args)
	}
	want := append([]string{"exec", "-T", "db"}, arguments...)
	if got := cmd.Args[exec:]; !slices.Equal(got, want) {
		t.Fatalf("compose arguments %q, want %q", got, want)
	}
	if !slices.Equal(policy.startsContainers, []bool{false}) {
		t.Fatalf("compose policy checks %v, want one check that starts no containers", policy.startsContainers)
	}
}

func TestExecOutputStopsAfterTheLimitWithOneNotice(t *testing.T) {
	broadcaster := NewBroadcaster()
	line := strings.Repeat("x", 1023)
	input := strings.Repeat(line+"\n", 70)

	(&Service{}).streamOutputToBroadcaster(t.Context(), strings.NewReader(input), broadcaster, StreamTypeStdout, &outputBudget{remaining: maxExecOutputBytes})

	var lines, notices int
	for _, message := range broadcaster.messageLog {
		switch {
		case message.Type == StreamTypeStdout && message.Data == line:
			lines++
		case message.Type == StreamTypeStderr && strings.Contains(message.Data, "truncated"):
			notices++
		default:
			t.Fatalf("unexpected message %+v", message)
		}
	}
	if lines != 64 || notices != 1 {
		t.Fatalf("%d lines and %d notices, want 64 lines and 1 notice", lines, notices)
	}
}

func TestOperationsOtherThanExecStreamEverything(t *testing.T) {
	broadcaster := NewBroadcaster()
	input := strings.Repeat(strings.Repeat("y", 1023)+"\n", 70)

	(&Service{}).streamOutputToBroadcaster(t.Context(), strings.NewReader(input), broadcaster, StreamTypeStdout, nil)

	if len(broadcaster.messageLog) != 70 {
		t.Fatalf("%d messages, want 70", len(broadcaster.messageLog))
	}
}
