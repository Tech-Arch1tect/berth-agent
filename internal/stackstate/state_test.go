package stackstate

import (
	"errors"
	"slices"
	"testing"
)

func running(service string) ContainerFacts {
	return ContainerFacts{Service: service, State: "running"}
}

func runningWithHealth(service, health string) ContainerFacts {
	return ContainerFacts{Service: service, State: "running", Health: health}
}

func exited(service string, code int) ContainerFacts {
	return ContainerFacts{Service: service, State: "exited", ExitCode: new(code)}
}

func neverStarted(service string) ContainerFacts {
	return ContainerFacts{Service: service, State: "created", ExitCode: new(127)}
}

func TestServiceStates(t *testing.T) {
	web := ServiceSpec{Name: "web"}
	migrate := ServiceSpec{Name: "migrate", OneShot: true}

	tests := []struct {
		name       string
		spec       ServiceSpec
		containers []ContainerFacts
		want       string
	}{
		{"long-running with every container up", web, []ContainerFacts{running("web"), running("web")}, ServiceRunning},
		{"long-running passing its health check", web, []ContainerFacts{runningWithHealth("web", "healthy")}, ServiceRunning},
		{"long-running health check still starting", web, []ContainerFacts{runningWithHealth("web", "starting")}, ServiceStarting},
		{"long-running created and waiting for a dependency", web, []ContainerFacts{{Service: "web", State: "created"}}, ServiceStarting},
		{"long-running created with a clean exit code", web, []ContainerFacts{{Service: "web", State: "created", ExitCode: new(0)}}, ServiceStarting},
		{"long-running that could not start", web, []ContainerFacts{neverStarted("web")}, ServiceFailed},
		{"long-running that could not start beside a waiting replica", web, []ContainerFacts{neverStarted("web"), {Service: "web", State: "created"}}, ServiceFailed},
		{"long-running with a replica that could not start", web, []ContainerFacts{running("web"), neverStarted("web")}, ServicePartial},
		{"long-running failing its health check", web, []ContainerFacts{runningWithHealth("web", "unhealthy"), running("web")}, ServiceUnhealthy},
		{"long-running with an exited replica", web, []ContainerFacts{running("web"), exited("web", 137)}, ServicePartial},
		{"long-running that exited cleanly", web, []ContainerFacts{exited("web", 0)}, ServiceStopped},
		{"long-running crash looping", web, []ContainerFacts{{Service: "web", State: "restarting"}}, ServiceStopped},
		{"long-running without containers", web, nil, ServiceMissing},
		{"one-shot that exited cleanly", migrate, []ContainerFacts{exited("migrate", 0)}, ServiceCompleted},
		{"one-shot still running", migrate, []ContainerFacts{running("migrate")}, ServiceStarting},
		{"one-shot created but not started", migrate, []ContainerFacts{{Service: "migrate", State: "created"}}, ServiceStarting},
		{"one-shot that could not start", migrate, []ContainerFacts{neverStarted("migrate")}, ServiceFailed},
		{"one-shot that exited with an error", migrate, []ContainerFacts{exited("migrate", 3)}, ServiceFailed},
		{"one-shot whose exit code is unknown", migrate, []ContainerFacts{{Service: "migrate", State: "exited"}}, ServiceFailed},
		{"one-shot restarting after a failure", migrate, []ContainerFacts{{Service: "migrate", State: "restarting"}}, ServiceFailed},
		{"one-shot paused", migrate, []ContainerFacts{{Service: "migrate", State: "paused"}}, ServiceStopped},
		{"one-shot without containers", migrate, nil, ServiceMissing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := Evaluate([]ServiceSpec{tt.spec}, nil, tt.containers)
			if len(state.Services) != 1 || state.Services[0].State != tt.want {
				t.Fatalf("services %+v, want %s", state.Services, tt.want)
			}
		})
	}
}

func TestStackStatus(t *testing.T) {
	services := []ServiceSpec{{Name: "migrate", OneShot: true}, {Name: "web"}}

	tests := []struct {
		name       string
		services   []ServiceSpec
		containers []ContainerFacts
		want       string
	}{
		{"init job finished and app up", services, []ContainerFacts{exited("migrate", 0), running("web")}, StackHealthy},
		{"init job still running while app waits", services, []ContainerFacts{running("migrate"), {Service: "web", State: "created"}}, StackStarting},
		{"init job failed so app never started", services, []ContainerFacts{exited("migrate", 1), {Service: "web", State: "created"}}, StackUnhealthy},
		{"app could not start", services, []ContainerFacts{exited("migrate", 0), neverStarted("web")}, StackUnhealthy},
		{"app failing its health check", services, []ContainerFacts{exited("migrate", 0), runningWithHealth("web", "unhealthy")}, StackUnhealthy},
		{"app lost a replica", services, []ContainerFacts{exited("migrate", 0), running("web"), exited("web", 1)}, StackUnhealthy},
		{"stack stopped", services, []ContainerFacts{exited("migrate", 0), exited("web", 0)}, StackDown},
		{"no containers", services, nil, StackDown},
		{"app missing while the init job ran", services, []ContainerFacts{exited("migrate", 0)}, StackDown},
		{"profile service stopped does not count", append(services, ServiceSpec{Name: "debug", Optional: true}), []ContainerFacts{exited("migrate", 0), running("web"), exited("debug", 0)}, StackHealthy},
		{"orphan container failing its health check", services, []ContainerFacts{exited("migrate", 0), running("web"), runningWithHealth("old", "unhealthy")}, StackUnhealthy},
		{"orphan container stopped does not count", services, []ContainerFacts{exited("migrate", 0), running("web"), exited("old", 1)}, StackHealthy},
		{"service list unavailable", nil, []ContainerFacts{running("web")}, StackUnhealthy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := Evaluate(tt.services, nil, tt.containers)
			if state.Status != tt.want {
				t.Fatalf("status %s, want %s (reasons %q)", state.Status, tt.want, state.Reasons)
			}
			if state.Healthy != (tt.want == StackHealthy) {
				t.Fatalf("healthy %v for status %s", state.Healthy, state.Status)
			}
		})
	}
}

func TestReadyServicesCountRequiredServicesOnly(t *testing.T) {
	state := Evaluate(
		[]ServiceSpec{{Name: "migrate", OneShot: true}, {Name: "web"}, {Name: "worker"}, {Name: "debug", Optional: true}},
		nil,
		[]ContainerFacts{exited("migrate", 0), running("web"), exited("worker", 2), running("debug")},
	)
	if state.ReadyServices != 2 || state.RequiredServices != 3 || state.Percentage != 66 {
		t.Fatalf("ready %d of %d (%d%%)", state.ReadyServices, state.RequiredServices, state.Percentage)
	}
}

func TestReasonsNameTheServicesHoldingTheStackBack(t *testing.T) {
	state := Evaluate(
		[]ServiceSpec{{Name: "migrate", OneShot: true}, {Name: "web"}, {Name: "worker"}},
		nil,
		[]ContainerFacts{exited("migrate", 3), running("web"), exited("worker", 0), running("worker")},
	)
	want := []string{"migrate exited with code 3", "worker has 1 of 2 containers running"}
	if !slices.Equal(state.Reasons, want) {
		t.Fatalf("reasons %q, want %q", state.Reasons, want)
	}
}

func TestReasonSaysThatAContainerCouldNotStart(t *testing.T) {
	state := Evaluate([]ServiceSpec{{Name: "web"}}, nil, []ContainerFacts{neverStarted("web")})
	if want := []string{"web could not start (code 127)"}; !slices.Equal(state.Reasons, want) {
		t.Fatalf("reasons %q, want %q", state.Reasons, want)
	}
}

func TestUnreadableComposeFileIsTheFirstReason(t *testing.T) {
	state := Evaluate(nil, errors.New("refused"), []ContainerFacts{running("web")})
	if len(state.Reasons) == 0 || state.Reasons[0] != "compose file refused or unreadable: refused" {
		t.Fatalf("reasons %q", state.Reasons)
	}
}
