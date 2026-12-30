package stackstate

import (
	"fmt"
	"sort"
	"strings"
)

const (
	StackHealthy   = "healthy"
	StackStarting  = "starting"
	StackUnhealthy = "unhealthy"
	StackDown      = "down"
)

const (
	ServiceRunning   = "running"
	ServiceStarting  = "starting"
	ServiceUnhealthy = "unhealthy"
	ServicePartial   = "partial"
	ServiceStopped   = "stopped"
	ServiceMissing   = "missing"
	ServiceCompleted = "completed"
	ServiceFailed    = "failed"
)

type ServiceSpec struct {
	Name     string
	OneShot  bool
	Optional bool
}

type ContainerFacts struct {
	Service  string
	State    string
	Health   string
	ExitCode *int
}

func (c ContainerFacts) couldNotStart() bool {
	return c.State == "created" && c.ExitCode != nil && *c.ExitCode != 0
}

type ServiceState struct {
	Name     string
	OneShot  bool
	Optional bool
	State    string
}

type State struct {
	Status                 string
	Healthy                bool
	Services               []ServiceState
	ServicesWithContainers int
	RequiredServices       int
	ReadyServices          int
	TotalContainers        int
	RunningContainers      int
	StoppedContainers      int
	HealthyContainers      int
	UnhealthyContainers    int
	Percentage             int
	Reasons                []string
}

func HealthFromStatus(status string) string {
	switch {
	case strings.Contains(status, "(healthy)"):
		return "healthy"
	case strings.Contains(status, "(unhealthy)"):
		return "unhealthy"
	case strings.Contains(status, "(health: starting)"):
		return "starting"
	default:
		return ""
	}
}

func Evaluate(services []ServiceSpec, servicesUnavailable error, containers []ContainerFacts) State {
	state := State{Status: StackDown, Services: []ServiceState{}, Reasons: []string{}}

	containersByService := make(map[string][]ContainerFacts)
	for _, container := range containers {
		if container.Service == "" {
			continue
		}
		containersByService[container.Service] = append(containersByService[container.Service], container)
		state.TotalContainers++
		if container.State != "running" {
			state.StoppedContainers++
			continue
		}
		state.RunningContainers++
		switch container.Health {
		case "", "healthy":
			state.HealthyContainers++
		case "unhealthy":
			state.UnhealthyContainers++
		}
	}
	state.ServicesWithContainers = len(containersByService)

	specs := append([]ServiceSpec{}, services...)
	known := make(map[string]bool, len(specs))
	for _, spec := range specs {
		known[spec.Name] = true
	}
	for name := range containersByService {
		if !known[name] {
			specs = append(specs, ServiceSpec{Name: name, Optional: true})
		}
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })

	bad, pending, failing := false, false, false
	for _, spec := range specs {
		containersOfService := containersByService[spec.Name]
		serviceState := serviceStateOf(spec.OneShot, containersOfService)
		state.Services = append(state.Services, ServiceState{Name: spec.Name, OneShot: spec.OneShot, Optional: spec.Optional, State: serviceState})
		failed := serviceState == ServiceUnhealthy || serviceState == ServiceFailed
		if spec.Optional && !failed {
			continue
		}
		failing = failing || failed
		if reason := reasonFor(spec.Name, serviceState, containersOfService); reason != "" {
			state.Reasons = append(state.Reasons, reason)
		}
		if spec.Optional {
			bad = true
			continue
		}
		state.RequiredServices++
		switch serviceState {
		case ServiceRunning, ServiceCompleted:
			state.ReadyServices++
		case ServiceStarting:
			pending = true
		default:
			bad = true
		}
	}

	if state.RequiredServices > 0 {
		state.Percentage = state.ReadyServices * 100 / state.RequiredServices
	} else {
		bad = true
		if servicesUnavailable != nil {
			state.Reasons = append([]string{"compose file refused or unreadable: " + servicesUnavailable.Error()}, state.Reasons...)
		} else {
			state.Reasons = append([]string{"compose service list unavailable"}, state.Reasons...)
		}
	}

	switch {
	case state.TotalContainers == 0:
		state.Status = StackDown
	case bad && state.RunningContainers == 0 && !failing:
		state.Status = StackDown
	case bad:
		state.Status = StackUnhealthy
	case pending:
		state.Status = StackStarting
	default:
		state.Status = StackHealthy
	}
	state.Healthy = state.Status == StackHealthy
	return state
}

func serviceStateOf(oneShot bool, containers []ContainerFacts) string {
	if len(containers) == 0 {
		return ServiceMissing
	}
	if oneShot {
		return oneShotState(containers)
	}

	running, waiting, down := 0, 0, 0
	unhealthy, healthStarting, couldNotStart := false, false, false
	for _, container := range containers {
		switch {
		case container.State == "running":
			running++
			unhealthy = unhealthy || container.Health == "unhealthy"
			healthStarting = healthStarting || container.Health == "starting"
		case container.couldNotStart():
			couldNotStart = true
			down++
		case container.State == "created":
			waiting++
		default:
			down++
		}
	}

	switch {
	case unhealthy:
		return ServiceUnhealthy
	case running == 0 && couldNotStart:
		return ServiceFailed
	case running == 0 && waiting == 0:
		return ServiceStopped
	case down > 0:
		return ServicePartial
	case waiting > 0 || healthStarting:
		return ServiceStarting
	default:
		return ServiceRunning
	}
}

func oneShotState(containers []ContainerFacts) string {
	waiting, halted := false, false
	for _, container := range containers {
		if container.couldNotStart() {
			return ServiceFailed
		}
		switch container.State {
		case "exited", "dead":
			if container.ExitCode == nil || *container.ExitCode != 0 {
				return ServiceFailed
			}
		case "restarting":
			return ServiceFailed
		case "running", "created":
			waiting = true
		default:
			halted = true
		}
	}

	switch {
	case halted:
		return ServiceStopped
	case waiting:
		return ServiceStarting
	default:
		return ServiceCompleted
	}
}

func reasonFor(service, state string, containers []ContainerFacts) string {
	switch state {
	case ServiceStarting:
		return fmt.Sprintf("%s is starting", service)
	case ServiceUnhealthy:
		return fmt.Sprintf("%s is failing its health check", service)
	case ServicePartial:
		running := 0
		for _, container := range containers {
			if container.State == "running" {
				running++
			}
		}
		return fmt.Sprintf("%s has %d of %d containers running", service, running, len(containers))
	case ServiceStopped:
		return fmt.Sprintf("%s is stopped", service)
	case ServiceMissing:
		return fmt.Sprintf("%s has no containers", service)
	case ServiceFailed:
		for _, container := range containers {
			if container.couldNotStart() {
				return fmt.Sprintf("%s could not start (code %d)", service, *container.ExitCode)
			}
			if container.ExitCode != nil && *container.ExitCode != 0 {
				return fmt.Sprintf("%s exited with code %d", service, *container.ExitCode)
			}
		}
		return fmt.Sprintf("%s did not complete", service)
	default:
		return ""
	}
}
