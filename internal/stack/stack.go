package stack

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/composepolicy"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"github.com/tech-arch1tect/berth-agent/internal/stackstate"
	"github.com/tech-arch1tect/berth-agent/internal/validation"

	"github.com/compose-spec/compose-go/v2/loader"
	dockercontainer "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	"go.uber.org/zap"
)

type Stack struct {
	Name              string              `json:"name"`
	Path              string              `json:"path"`
	ComposeFile       string              `json:"compose_file"`
	Status            string              `json:"status"`
	IsHealthy         bool                `json:"is_healthy"`
	TotalContainers   int                 `json:"total_containers"`
	RunningContainers int                 `json:"running_containers"`
	HealthDetails     *StackHealthDetails `json:"health_details,omitempty"`
}

type StackHealthDetails struct {
	Percentage       int      `json:"percentage"`
	ReadyServices    int      `json:"ready_services"`
	RequiredServices int      `json:"required_services"`
	HealthyCount     int      `json:"healthy_count"`
	UnhealthyCount   int      `json:"unhealthy_count"`
	StoppedCount     int      `json:"stopped_count"`
	Reasons          []string `json:"reasons"`
}

type StackDetails struct {
	Name        string           `json:"name"`
	Path        string           `json:"path"`
	ComposeFile string           `json:"compose_file"`
	Status      string           `json:"status"`
	Services    []ComposeService `json:"services"`
}

type ComposeService struct {
	Name       string            `json:"name"`
	Image      string            `json:"image,omitempty"`
	Ports      []string          `json:"ports,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	State      string            `json:"state"`
	OneShot    bool              `json:"one_shot"`
	Optional   bool              `json:"optional"`
	Containers []Container       `json:"containers"`
}

type Container struct {
	Name           string             `json:"name"`
	Image          string             `json:"image"`
	State          string             `json:"state"`
	Ports          []Port             `json:"ports,omitempty"`
	Created        string             `json:"created,omitempty"`
	Started        string             `json:"started,omitempty"`
	Finished       string             `json:"finished,omitempty"`
	ExitCode       *int               `json:"exit_code,omitempty"`
	RestartCount   int                `json:"restart_count,omitempty"`
	RestartPolicy  *RestartPolicy     `json:"restart_policy,omitempty"`
	ResourceLimits *ResourceLimits    `json:"resource_limits,omitempty"`
	Health         *HealthStatus      `json:"health,omitempty"`
	Command        []string           `json:"command,omitempty"`
	WorkingDir     string             `json:"working_dir,omitempty"`
	User           string             `json:"user,omitempty"`
	Labels         map[string]string  `json:"labels,omitempty"`
	Networks       []ContainerNetwork `json:"networks,omitempty"`
	Mounts         []ContainerMount   `json:"mounts,omitempty"`
}

type ContainerNetwork struct {
	Name       string   `json:"name"`
	NetworkID  string   `json:"network_id,omitempty"`
	IPAddress  string   `json:"ip_address,omitempty"`
	Gateway    string   `json:"gateway,omitempty"`
	MacAddress string   `json:"mac_address,omitempty"`
	Aliases    []string `json:"aliases,omitempty"`
}

type ContainerMount struct {
	Type        string `json:"type"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Driver      string `json:"driver,omitempty"`
	Mode        string `json:"mode,omitempty"`
	RW          bool   `json:"rw"`
	Propagation string `json:"propagation,omitempty"`
}

type RestartPolicy struct {
	Name              string `json:"name"`
	MaximumRetryCount int    `json:"maximum_retry_count,omitempty"`
}

type ResourceLimits struct {
	CPUCores          float64 `json:"cpu_cores,omitempty"`
	Memory            int64   `json:"memory,omitempty"`
	MemoryReservation int64   `json:"memory_reservation,omitempty"`
	MemorySwap        int64   `json:"memory_swap,omitempty"`
}

func resourceLimitsFrom(hostConfig *dockercontainer.HostConfig) *ResourceLimits {
	if hostConfig == nil {
		return nil
	}

	limits := ResourceLimits{
		Memory:            hostConfig.Memory,
		MemoryReservation: hostConfig.MemoryReservation,
		MemorySwap:        hostConfig.MemorySwap,
	}

	switch {
	case hostConfig.NanoCPUs > 0:
		limits.CPUCores = float64(hostConfig.NanoCPUs) / 1e9
	case hostConfig.CPUQuota > 0 && hostConfig.CPUPeriod > 0:
		limits.CPUCores = float64(hostConfig.CPUQuota) / float64(hostConfig.CPUPeriod)
	}

	if limits == (ResourceLimits{}) {
		return nil
	}

	return &limits
}

type HealthStatus struct {
	Status        string      `json:"status"`
	FailingStreak int         `json:"failing_streak,omitempty"`
	Log           []HealthLog `json:"log,omitempty"`
}

type HealthLog struct {
	Start    string `json:"start"`
	End      string `json:"end,omitempty"`
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"`
}

type Port struct {
	Private int    `json:"private"`
	Public  int    `json:"public,omitempty"`
	HostIP  string `json:"host_ip,omitempty"`
	Type    string `json:"type"`
}

func portsFrom(published []dockercontainer.Port) []Port {
	ports := make([]Port, 0, len(published))
	for _, port := range published {
		ports = append(ports, Port{
			Private: int(port.PrivatePort),
			Public:  int(port.PublicPort),
			HostIP:  port.IP,
			Type:    port.Type,
		})
	}
	slices.SortFunc(ports, func(a, b Port) int {
		return cmp.Or(
			cmp.Compare(a.Private, b.Private),
			cmp.Compare(a.Type, b.Type),
			cmp.Compare(a.Public, b.Public),
			cmp.Compare(a.HostIP, b.HostIP),
		)
	})
	return ports
}

type NetworkIPAMConfig struct {
	Subnet  string `json:"subnet,omitempty"`
	Gateway string `json:"gateway,omitempty"`
}

type NetworkIPAM struct {
	Driver string              `json:"driver,omitempty"`
	Config []NetworkIPAMConfig `json:"config,omitempty"`
}

type NetworkEndpoint struct {
	Name        string `json:"name"`
	EndpointID  string `json:"endpoint_id,omitempty"`
	MacAddress  string `json:"mac_address,omitempty"`
	IPv4Address string `json:"ipv4_address,omitempty"`
	IPv6Address string `json:"ipv6_address,omitempty"`
}

type Network struct {
	Name       string                     `json:"name"`
	Driver     string                     `json:"driver,omitempty"`
	External   bool                       `json:"external,omitempty"`
	Labels     map[string]string          `json:"labels,omitempty"`
	Options    map[string]string          `json:"options,omitempty"`
	IPAM       *NetworkIPAM               `json:"ipam,omitempty"`
	Containers map[string]NetworkEndpoint `json:"containers,omitempty"`
	Exists     bool                       `json:"exists"`
	Created    string                     `json:"created,omitempty"`

	resolvedName string
}

type VolumeMount struct {
	Type         string            `json:"type"`
	Source       string            `json:"source"`
	Target       string            `json:"target"`
	ReadOnly     bool              `json:"read_only,omitempty"`
	BindOptions  map[string]string `json:"bind_options,omitempty"`
	TmpfsOptions map[string]string `json:"tmpfs_options,omitempty"`
}

type VolumeUsage struct {
	ContainerName string        `json:"container_name"`
	ServiceName   string        `json:"service_name"`
	Mounts        []VolumeMount `json:"mounts"`
}

type Volume struct {
	Name       string            `json:"name"`
	Driver     string            `json:"driver,omitempty"`
	External   bool              `json:"external,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	DriverOpts map[string]string `json:"driver_opts,omitempty"`
	Exists     bool              `json:"exists"`
	Created    string            `json:"created,omitempty"`
	Mountpoint string            `json:"mountpoint,omitempty"`
	Scope      string            `json:"scope,omitempty"`
	UsedBy     []VolumeUsage     `json:"used_by,omitempty"`

	resolvedName string
}

type EnvironmentVariable struct {
	Key             string `json:"key"`
	Value           string `json:"value"`
	IsSensitive     bool   `json:"is_sensitive"`
	Source          string `json:"source"`
	IsFromContainer bool   `json:"is_from_container"`
}

type ServiceEnvironment struct {
	ServiceName string                `json:"service_name"`
	Variables   []EnvironmentVariable `json:"variables"`
}

type ContainerImageDetails struct {
	ContainerName string              `json:"container_name"`
	ImageID       string              `json:"image_id"`
	ImageName     string              `json:"image_name"`
	ImageInfo     ImageInspectInfo    `json:"image_info"`
	ImageHistory  []ImageHistoryLayer `json:"image_history"`
}

type ImageInspectInfo struct {
	Architecture  string      `json:"architecture"`
	OS            string      `json:"os"`
	Size          int64       `json:"size"`
	VirtualSize   int64       `json:"virtual_size"`
	Author        string      `json:"author"`
	Created       string      `json:"created"`
	DockerVersion string      `json:"docker_version"`
	Config        ImageConfig `json:"config"`
	RootFS        RootFS      `json:"rootfs"`
	Parent        string      `json:"parent,omitempty"`
	RepoTags      []string    `json:"repo_tags,omitempty"`
	RepoDigests   []string    `json:"repo_digests,omitempty"`
}

type ImageConfig struct {
	User         string              `json:"user,omitempty"`
	Env          []string            `json:"env,omitempty"`
	Cmd          []string            `json:"cmd,omitempty"`
	Entrypoint   []string            `json:"entrypoint,omitempty"`
	WorkingDir   string              `json:"working_dir,omitempty"`
	ExposedPorts map[string]struct{} `json:"exposed_ports,omitempty"`
	Labels       map[string]string   `json:"labels,omitempty"`
}

type RootFS struct {
	Type   string   `json:"type"`
	Layers []string `json:"layers,omitempty"`
}

type ImageHistoryLayer struct {
	ID        string   `json:"id"`
	Created   int64    `json:"created"`
	CreatedBy string   `json:"created_by"`
	Size      int64    `json:"size"`
	Comment   string   `json:"comment,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}

var ErrStackNotFound = errors.New("stack not found")

type grantDiscarder interface {
	DiscardGrants(stackName string) (bool, error)
}

type Service struct {
	stackLocation        string
	secretsLocation      string
	backupLocation       string
	backupHelperImage    string
	backupPersistenceDir string
	commandExec          *docker.CommandExecutor
	dockerClient         *docker.Client
	serviceCache         *ComposeModelCache
	grants               grantDiscarder
	logger               *logging.Logger
}

var ErrLeftoverStackData = errors.New("stack name has leftover data")

func (s *Service) leftoversOf(name string) ([]string, error) {
	var leftovers []string
	for _, path := range []string{
		filepath.Join(s.secretsLocation, name),
		filepath.Join(s.backupPersistenceDir, name),
		filepath.Join(s.backupPersistenceDir, name+".index.json"),
	} {
		if _, err := os.Lstat(path); err == nil {
			leftovers = append(leftovers, path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if s.backupLocation == "" {
		return leftovers, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	image, err := s.dockerClient.HelperImage(ctx, s.backupHelperImage)
	if err != nil {
		return nil, err
	}
	repository := filepath.Join(s.backupLocation, name)
	probes, err := s.dockerClient.ProbeHostPaths(ctx, image, map[string]string{"berth.stack-create.probe": "true"}, []string{repository})
	if err != nil {
		return nil, err
	}
	if probe, found := probes[repository]; !found || probe.Type != "missing" {
		leftovers = append(leftovers, repository)
	}
	return leftovers, nil
}

func NewService(cfg *config.Config, dockerClient *docker.Client, commandExec *docker.CommandExecutor, grants *composepolicy.Policy, logger *logging.Logger) *Service {
	cache := NewComposeModelCache(cfg.StackLocation, commandExec, logger)

	service := &Service{
		stackLocation:        cfg.StackLocation,
		secretsLocation:      cfg.SecretsLocation,
		backupLocation:       cfg.BackupLocation,
		backupHelperImage:    cfg.BackupHelperImage,
		backupPersistenceDir: cfg.BackupPersistenceDir,
		commandExec:          commandExec,
		dockerClient:         dockerClient,
		serviceCache:         cache,
		grants:               grants,
		logger:               logger.With(zap.String("component", "stack")),
	}

	if err := cache.Start(); err != nil {
		logger.Warn("Failed to start compose model cache", zap.Error(err))
	}

	return service
}

func (s *Service) ListStacks() ([]Stack, error) {
	s.logger.Info("Listing stacks", zap.String("location", s.stackLocation))

	var stacks []Stack

	entries, err := os.ReadDir(s.stackLocation)
	if err != nil {
		s.logger.Error("Failed to read stack location", zap.String("location", s.stackLocation), zap.Error(err))
		return nil, err
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		stackPath := filepath.Join(s.stackLocation, entry.Name())

		files, err := docker.FindComposeFiles(stackPath)
		if errors.Is(err, docker.ErrNoComposeFile) {
			continue
		}

		stackName := entry.Name()
		state := s.evaluateStack(stackName)

		s.logger.Debug("Discovered stack",
			zap.String("stack", stackName),
			zap.String("compose_file", files.Main),
			zap.String("status", state.Status),
			zap.Int("total_containers", state.TotalContainers),
			zap.Int("running_containers", state.RunningContainers))

		stacks = append(stacks, Stack{
			Name:              stackName,
			Path:              stackPath,
			ComposeFile:       files.Main,
			Status:            state.Status,
			IsHealthy:         state.Healthy,
			TotalContainers:   state.TotalContainers,
			RunningContainers: state.RunningContainers,
			HealthDetails:     healthDetailsFrom(state),
		})
	}

	sort.Slice(stacks, func(i, j int) bool {
		return stacks[i].Name < stacks[j].Name
	})

	s.logger.Info("Stack listing completed", zap.Int("count", len(stacks)))

	return stacks, nil
}

func (s *Service) CreateStack(name string) (*Stack, error) {
	s.logger.Info("Creating new stack", zap.String("name", name))

	if err := validation.ValidateStackName(name); err != nil {
		s.logger.Error("Invalid stack name", zap.String("name", name), zap.Error(err))
		return nil, fmt.Errorf("invalid stack name: %w", err)
	}

	stackPath := filepath.Join(s.stackLocation, name)
	if _, err := os.Stat(stackPath); err == nil {
		s.logger.Warn("Stack already exists", zap.String("name", name), zap.String("path", stackPath))
		return nil, fmt.Errorf("stack '%s' already exists", name)
	}

	if err := s.commandExec.CheckProjectNameAvailable(name); err != nil {
		s.logger.Warn("Stack name collides with an existing stack", zap.String("name", name), zap.Error(err))
		return nil, err
	}

	leftovers, err := s.leftoversOf(name)
	if err != nil {
		return nil, fmt.Errorf("could not check for data left by a removed stack named '%s': %w", name, err)
	}
	if len(leftovers) > 0 {
		s.logger.Warn("Stack name has data left by a removed stack", zap.String("name", name), zap.Strings("paths", leftovers))
		return nil, fmt.Errorf("%w: '%s' still has secrets or backups from a removed stack; an admin must remove them from the agent host before the name can be used again", ErrLeftoverStackData, name)
	}

	discarded, err := s.grants.DiscardGrants(name)
	if err != nil {
		return nil, fmt.Errorf("could not discard compose grants left by a removed stack named '%s': %w", name, err)
	}
	if discarded {
		s.logger.Warn("Discarded compose grants left by a removed stack", zap.String("name", name))
	}

	if err := os.MkdirAll(stackPath, 0755); err != nil {
		s.logger.Error("Failed to create stack directory", zap.String("path", stackPath), zap.Error(err))
		return nil, fmt.Errorf("failed to create directory: %w", err)
	}

	template := `services:
  hello-world:
    image: hello-world
`
	composePath := filepath.Join(stackPath, "docker-compose.yml")
	if err := os.WriteFile(composePath, []byte(template), 0644); err != nil {
		os.RemoveAll(stackPath)
		s.logger.Error("Failed to write compose file", zap.String("path", composePath), zap.Error(err))
		return nil, fmt.Errorf("failed to write compose file: %w", err)
	}

	s.logger.Info("Stack created successfully", zap.String("name", name), zap.String("path", stackPath))

	return &Stack{
		Name:        name,
		Path:        stackPath,
		ComposeFile: "docker-compose.yml",
		Status:      stackstate.StackDown,
	}, nil
}

func (s *Service) GetStackDetails(name string) (*StackDetails, error) {
	s.logger.Info("Retrieving stack details", zap.String("stack", name))

	stackPath, err := validation.SanitizeStackPath(s.stackLocation, name)
	if err != nil {
		s.logger.Error("Invalid stack name", zap.String("stack", name), zap.Error(err))
		return nil, fmt.Errorf("invalid stack name '%s': %w", name, err)
	}

	if _, err := os.Stat(stackPath); os.IsNotExist(err) {
		s.logger.Error("Stack not found", zap.String("stack", name), zap.String("path", stackPath))
		return nil, fmt.Errorf("%w: %s", ErrStackNotFound, name)
	}

	files, err := docker.FindComposeFiles(stackPath)
	if errors.Is(err, docker.ErrNoComposeFile) {
		s.logger.Error("No compose file found in stack", zap.String("stack", name), zap.String("path", stackPath))
		return nil, fmt.Errorf("%w: no compose file in %s", ErrStackNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("stack '%s': %w", name, err)
	}
	composeFile := files.Main

	s.logger.Debug("Found compose file", zap.String("stack", name), zap.String("compose_file", composeFile))

	type composeData struct {
		services []ComposeService
		err      error
	}

	type containerData struct {
		containers map[string][]Container
		facts      []stackstate.ContainerFacts
		err        error
	}

	composeChan := make(chan composeData, 1)
	containerChan := make(chan containerData, 1)

	go func() {
		services, err := s.parseComposeServicesAndImages(stackPath, composeFile)
		composeChan <- composeData{services: services, err: err}
	}()

	go func() {
		containers, facts, err := s.getContainerInfoViaAPI(name)
		containerChan <- containerData{containers: containers, facts: facts, err: err}
	}()

	composeResult := <-composeChan
	containerResult := <-containerChan

	if composeResult.err != nil {
		return nil, fmt.Errorf("failed to parse compose data: %w", composeResult.err)
	}

	services := composeResult.services
	containers := containerResult.containers
	if containerResult.err != nil {
		return nil, fmt.Errorf("failed to load container data: %w", containerResult.err)
	}

	model, modelErr := s.serviceCache.Model(name)
	state := stackstate.Evaluate(model.Services, modelErr, containerResult.facts)
	serviceStates := make(map[string]stackstate.ServiceState, len(state.Services))
	for _, serviceState := range state.Services {
		serviceStates[serviceState.Name] = serviceState
	}

	for i := range services {
		serviceState := serviceStates[services[i].Name]
		services[i].State = serviceState.State
		services[i].OneShot = serviceState.OneShot
		services[i].Optional = serviceState.Optional
		services[i].Labels = model.Labels[services[i].Name]
		if containerList, exists := containers[services[i].Name]; exists {
			services[i].Containers = containerList
			if services[i].Image == "" {
				services[i].Image = "built-from-dockerfile"
			}
		} else {
			services[i].Containers = []Container{{
				Name:  fmt.Sprintf("%s-%s-1", name, services[i].Name),
				Image: services[i].Image,
				State: "not created",
			}}
		}

		sort.Slice(services[i].Containers, func(a, b int) bool {
			return services[i].Containers[a].Name < services[i].Containers[b].Name
		})
	}

	sort.Slice(services, func(i, j int) bool {
		return services[i].Name < services[j].Name
	})

	s.logger.Info("Stack details retrieved successfully",
		zap.String("stack", name),
		zap.Int("service_count", len(services)))

	return &StackDetails{
		Name:        name,
		Path:        stackPath,
		ComposeFile: composeFile,
		Status:      state.Status,
		Services:    services,
	}, nil
}

type stackContainerRef struct {
	Name    string
	Service string
	ID      string
}

func stackContainerRefsFrom(summaries []dockercontainer.Summary) []stackContainerRef {
	refs := make([]stackContainerRef, 0, len(summaries))

	for _, summary := range summaries {
		service := summary.Labels[docker.LabelComposeService]
		if service == "" {
			continue
		}

		name := ""
		if len(summary.Names) > 0 {
			name = strings.TrimPrefix(summary.Names[0], "/")
		}

		refs = append(refs, stackContainerRef{Name: name, Service: service, ID: summary.ID})
	}

	sort.Slice(refs, func(i, j int) bool { return refs[i].Name < refs[j].Name })

	return refs
}

func (s *Service) listStackContainers(stackName string) ([]stackContainerRef, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	summaries, err := s.dockerClient.ContainerList(ctx, map[string][]string{
		"label": {fmt.Sprintf("%s=%s", docker.LabelComposeProject, stackName)},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list containers for stack '%s': %w", stackName, err)
	}

	return stackContainerRefsFrom(summaries), nil
}

func (s *Service) parseComposeServicesAndImages(stackPath, composeFile string) ([]ComposeService, error) {
	stackName := filepath.Base(stackPath)

	output, err := s.commandExec.ComposeConfig(context.Background(), stackName)
	if err != nil {
		return nil, err
	}

	var config map[string]any
	if err := json.Unmarshal(output, &config); err != nil {
		return nil, fmt.Errorf("failed to parse compose config: %w", err)
	}

	var services []ComposeService
	if servicesSection, ok := config["services"].(map[string]any); ok {
		for serviceName, serviceConfig := range servicesSection {
			service := ComposeService{
				Name:       serviceName,
				Containers: []Container{},
			}

			if serviceConfigMap, ok := serviceConfig.(map[string]any); ok {
				if image, ok := serviceConfigMap["image"].(string); ok {
					service.Image = image
				}

				if rawPorts, ok := serviceConfigMap["ports"]; ok {
					switch typed := rawPorts.(type) {
					case []any:
						for _, entry := range typed {
							if mapping, ok := parseComposePortEntry(entry); ok {
								service.Ports = append(service.Ports, mapping)
							}
						}
					case []string:
						for _, entry := range typed {
							if trimmed := strings.TrimSpace(entry); trimmed != "" {
								service.Ports = append(service.Ports, trimmed)
							}
						}
					case map[string]any:
						if mapping, ok := composePortMapToString(typed); ok {
							service.Ports = append(service.Ports, mapping)
						}
					}
				}
			}

			services = append(services, service)
		}
	}

	return services, nil
}

func parseComposePortEntry(entry any) (string, bool) {
	switch value := entry.(type) {
	case string:
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return "", false
		}
		return trimmed, true
	case map[string]any:
		return composePortMapToString(value)
	default:
		return "", false
	}
}

func composePortMapToString(entry map[string]any) (string, bool) {
	target, ok := extractComposePortNumber(entry, "target")
	if !ok {
		target, ok = extractComposePortNumber(entry, "target_port")
	}
	if !ok || target <= 0 {
		return "", false
	}

	published, _ := extractComposePortNumber(entry, "published")
	if published == 0 {
		published, _ = extractComposePortNumber(entry, "published_port")
	}

	hostIP := ""
	if rawHostIP, ok := entry["host_ip"].(string); ok {
		hostIP = strings.TrimSpace(rawHostIP)
	}

	protocol := "tcp"
	if rawProtocol, ok := entry["protocol"].(string); ok {
		if trimmed := strings.TrimSpace(strings.ToLower(rawProtocol)); trimmed != "" {
			protocol = trimmed
		}
	}

	base := ""
	if published > 0 {
		if hostIP != "" {
			base = fmt.Sprintf("%s:%d:%d", hostIP, published, target)
		} else {
			base = fmt.Sprintf("%d:%d", published, target)
		}
	} else {
		base = fmt.Sprintf("%d", target)
	}

	if protocol != "" && protocol != "tcp" {
		base = fmt.Sprintf("%s/%s", base, protocol)
	}

	return base, true
}

func extractComposePortNumber(entry map[string]any, key string) (int, bool) {
	value, ok := entry[key]
	if !ok {
		return 0, false
	}
	switch v := value.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case float32:
		return int(v), true
	case json.Number:
		i, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, false
		}
		if parsed, err := strconv.Atoi(trimmed); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func (s *Service) getContainerInfoViaAPI(stackName string) (map[string][]Container, []stackstate.ContainerFacts, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	model, _ := s.serviceCache.Model(stackName)
	stackPath := filepath.Join(s.stackLocation, stackName)

	apiContainers, err := s.listStackSummaries(ctx, stackPath, model.ProjectName)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to list containers via Docker API: %w", err)
	}

	containers := make(map[string][]Container)
	facts := make([]stackstate.ContainerFacts, 0, len(apiContainers))

	for _, apiContainer := range apiContainers {
		serviceName := apiContainer.Labels["com.docker.compose.service"]
		if serviceName == "" {
			continue
		}

		var containerName string
		if len(apiContainer.Names) > 0 {
			containerName = strings.TrimPrefix(apiContainer.Names[0], "/")
		}

		container := Container{
			Name:  containerName,
			Image: apiContainer.Image,
			State: apiContainer.State,
			Ports: portsFrom(apiContainer.Ports),
		}

		inspectCtx, inspectCancel := context.WithTimeout(context.Background(), 10*time.Second)
		containerDetails, err := s.dockerClient.ContainerInspect(inspectCtx, apiContainer.ID)
		inspectCancel()

		var exitCode *int
		if err == nil {
			exitCode = &containerDetails.State.ExitCode
		}
		if fact, counted := containerFactsOf(apiContainer, exitCode); counted {
			facts = append(facts, fact)
		}

		if err == nil {
			container.Created = containerDetails.Created
			if containerDetails.State.StartedAt != "" {
				container.Started = containerDetails.State.StartedAt
			}
			if containerDetails.State.FinishedAt != "" && containerDetails.State.FinishedAt != "0001-01-01T00:00:00Z" {
				container.Finished = containerDetails.State.FinishedAt
			}
			exitCode := containerDetails.State.ExitCode
			container.ExitCode = &exitCode
			container.RestartCount = containerDetails.RestartCount

			if containerDetails.HostConfig.RestartPolicy.Name != "" {
				container.RestartPolicy = &RestartPolicy{
					Name:              string(containerDetails.HostConfig.RestartPolicy.Name),
					MaximumRetryCount: containerDetails.HostConfig.RestartPolicy.MaximumRetryCount,
				}
			}

			container.ResourceLimits = resourceLimitsFrom(containerDetails.HostConfig)

			if containerDetails.State.Health != nil {
				healthLogs := make([]HealthLog, 0)
				for _, logEntry := range containerDetails.State.Health.Log {
					healthLogs = append(healthLogs, HealthLog{
						Start:    logEntry.Start.Format(time.RFC3339),
						End:      logEntry.End.Format(time.RFC3339),
						ExitCode: logEntry.ExitCode,
						Output:   logEntry.Output,
					})
				}

				container.Health = &HealthStatus{
					Status:        containerDetails.State.Health.Status,
					FailingStreak: containerDetails.State.Health.FailingStreak,
					Log:           healthLogs,
				}
			}

			if len(containerDetails.Config.Cmd) > 0 {
				container.Command = containerDetails.Config.Cmd
			} else if len(containerDetails.Config.Entrypoint) > 0 {
				container.Command = containerDetails.Config.Entrypoint
			}

			if containerDetails.Config.WorkingDir != "" {
				container.WorkingDir = containerDetails.Config.WorkingDir
			}

			if containerDetails.Config.User != "" {
				container.User = containerDetails.Config.User
			}

			container.Labels = containerDetails.Config.Labels

			var networks []ContainerNetwork
			for networkName, networkInfo := range containerDetails.NetworkSettings.Networks {
				network := ContainerNetwork{
					Name:       networkName,
					NetworkID:  networkInfo.NetworkID,
					IPAddress:  networkInfo.IPAddress,
					Gateway:    networkInfo.Gateway,
					MacAddress: networkInfo.MacAddress,
					Aliases:    networkInfo.Aliases,
				}
				networks = append(networks, network)
			}
			container.Networks = networks

			var mounts []ContainerMount
			for _, mount := range containerDetails.Mounts {
				containerMount := ContainerMount{
					Type:        string(mount.Type),
					Source:      mount.Source,
					Destination: mount.Destination,
					Driver:      mount.Driver,
					Mode:        mount.Mode,
					RW:          mount.RW,
					Propagation: string(mount.Propagation),
				}
				mounts = append(mounts, containerMount)
			}
			container.Mounts = mounts
		}

		containers[serviceName] = append(containers[serviceName], container)
	}

	return containers, facts, nil
}

func (s *Service) GetStackNetworks(name string) ([]Network, error) {
	s.logger.Info("Retrieving stack networks", zap.String("stack", name))

	stackPath, err := validation.SanitizeStackPath(s.stackLocation, name)
	if err != nil {
		s.logger.Error("Invalid stack name for network retrieval", zap.String("stack", name), zap.Error(err))
		return nil, fmt.Errorf("invalid stack name '%s': %w", name, err)
	}

	if _, err := os.Stat(stackPath); os.IsNotExist(err) {
		s.logger.Error("Stack not found for network retrieval", zap.String("stack", name), zap.String("path", stackPath))
		return nil, fmt.Errorf("%w: %s", ErrStackNotFound, name)
	}

	composeNetworks, err := s.getComposeNetworks(stackPath)
	if err != nil {
		s.logger.Error("Failed to get compose networks", zap.String("stack", name), zap.Error(err))
		return nil, fmt.Errorf("failed to get compose networks: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dockerNetworkSummaries, err := s.dockerClient.ListNetworks(ctx)
	if err != nil {
		s.logger.Error("Failed to list Docker networks", zap.String("stack", name), zap.Error(err))
		return nil, fmt.Errorf("failed to list Docker networks: %w", err)
	}

	project := loader.NormalizeProjectName(name)
	declared := declaredNetworkNames(composeNetworks)
	var dockerNetworks []ownedNetwork
	for _, summary := range dockerNetworkSummaries {
		key, ok := ownedResourceKey(summary.Name, summary.Labels, project, labelComposeNetwork, declared)
		if !ok {
			continue
		}
		inspectedNet, err := s.dockerClient.InspectNetwork(ctx, summary.ID)
		if err != nil {
			continue
		}
		dockerNetworks = append(dockerNetworks, ownedNetwork{key: key, inspect: inspectedNet})
	}

	networks := s.mergeNetworkInformation(composeNetworks, dockerNetworks)
	s.logger.Info("Stack networks retrieved successfully",
		zap.String("stack", name),
		zap.Int("network_count", len(networks)))

	return networks, nil
}

const (
	labelComposeNetwork = "com.docker.compose.network"
	labelComposeVolume  = "com.docker.compose.volume"
)

type ownedNetwork struct {
	key     string
	inspect network.Inspect
}

func ownedResourceKey(name string, labels map[string]string, project, keyLabel string, declared map[string]string) (string, bool) {
	if key, ok := declared[name]; ok {
		return key, true
	}
	if labels[docker.LabelComposeProject] != project {
		return "", false
	}
	if key := labels[keyLabel]; key != "" {
		return key, true
	}
	return name, true
}

func declaredNetworkNames(networks map[string]Network) map[string]string {
	declared := make(map[string]string, len(networks))
	for key, network := range networks {
		if network.resolvedName != "" {
			declared[network.resolvedName] = key
		}
	}
	return declared
}

func (s *Service) getComposeNetworks(stackPath string) (map[string]Network, error) {
	files, err := docker.FindComposeFiles(stackPath)
	if errors.Is(err, docker.ErrNoComposeFile) {
		return make(map[string]Network), nil
	}
	if err != nil {
		return nil, err
	}

	return s.parseComposeNetworks(stackPath, files.Main)
}

func (s *Service) parseComposeNetworks(stackPath, composeFile string) (map[string]Network, error) {
	stackName := filepath.Base(stackPath)

	output, err := s.commandExec.ComposeConfig(context.Background(), stackName)
	if err != nil {
		return nil, err
	}

	var config map[string]any
	if err := json.Unmarshal(output, &config); err != nil {
		return nil, fmt.Errorf("failed to parse compose config: %w", err)
	}

	networks := make(map[string]Network)

	if networksSection, ok := config["networks"].(map[string]any); ok {
		for networkName, networkConfig := range networksSection {
			network := Network{
				Name:   networkName,
				Exists: false,
			}

			if networkConfigMap, ok := networkConfig.(map[string]any); ok {
				if resolved, ok := networkConfigMap["name"].(string); ok {
					network.resolvedName = resolved
				}
				if driver, ok := networkConfigMap["driver"].(string); ok {
					network.Driver = driver
				}

				if external, ok := networkConfigMap["external"].(bool); ok {
					network.External = external
				}

				if labels, ok := networkConfigMap["labels"].(map[string]any); ok {
					network.Labels = make(map[string]string)
					for k, v := range labels {
						if strV, ok := v.(string); ok {
							network.Labels[k] = strV
						}
					}
				}

				if driverOpts, ok := networkConfigMap["driver_opts"].(map[string]any); ok {
					network.Options = make(map[string]string)
					for k, v := range driverOpts {
						if strV, ok := v.(string); ok {
							network.Options[k] = strV
						}
					}
				}
			}

			networks[networkName] = network
		}
	}

	return networks, nil
}

func (s *Service) mergeNetworkInformation(composeNetworks map[string]Network, dockerNetworks []ownedNetwork) []Network {
	networkMap := make(map[string]Network)

	maps.Copy(networkMap, composeNetworks)

	for _, owned := range dockerNetworks {
		var net Network
		networkKey := owned.key
		dockerNet := owned.inspect

		if existing, exists := networkMap[networkKey]; exists {
			net = existing
		} else {
			net = Network{
				Name: networkKey,
			}
		}

		net.Exists = true
		net.Driver = dockerNet.Driver
		net.Created = dockerNet.Created.Format(time.RFC3339)

		net.IPAM = &NetworkIPAM{
			Driver: dockerNet.IPAM.Driver,
		}
		for _, ipamConfig := range dockerNet.IPAM.Config {
			net.IPAM.Config = append(net.IPAM.Config, NetworkIPAMConfig{
				Subnet:  ipamConfig.Subnet,
				Gateway: ipamConfig.Gateway,
			})
		}

		if len(dockerNet.Containers) > 0 {
			net.Containers = make(map[string]NetworkEndpoint)
			for containerID, container := range dockerNet.Containers {
				net.Containers[containerID] = NetworkEndpoint{
					Name:        container.Name,
					EndpointID:  container.EndpointID,
					MacAddress:  container.MacAddress,
					IPv4Address: container.IPv4Address,
					IPv6Address: container.IPv6Address,
				}
			}
		}

		if dockerNet.Labels != nil {
			if net.Labels == nil {
				net.Labels = make(map[string]string)
			}
			maps.Copy(net.Labels, dockerNet.Labels)
		}

		if dockerNet.Options != nil {
			if net.Options == nil {
				net.Options = make(map[string]string)
			}
			maps.Copy(net.Options, dockerNet.Options)
		}

		networkMap[networkKey] = net
	}

	var result []Network
	for _, network := range networkMap {
		result = append(result, network)
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})

	return result
}

func (s *Service) GetStackVolumes(name string) ([]Volume, error) {
	s.logger.Info("Retrieving stack volumes", zap.String("stack", name))

	stackPath, err := validation.SanitizeStackPath(s.stackLocation, name)
	if err != nil {
		s.logger.Error("Invalid stack name for volume retrieval", zap.String("stack", name), zap.Error(err))
		return nil, fmt.Errorf("invalid stack name '%s': %w", name, err)
	}

	if _, err := os.Stat(stackPath); os.IsNotExist(err) {
		s.logger.Error("Stack not found for volume retrieval", zap.String("stack", name), zap.String("path", stackPath))
		return nil, fmt.Errorf("%w: %s", ErrStackNotFound, name)
	}

	composeVolumes, err := s.getComposeVolumes(stackPath)
	if err != nil {
		s.logger.Error("Failed to get compose volumes", zap.String("stack", name), zap.Error(err))
		return nil, fmt.Errorf("failed to get compose volumes: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dockerVolumeList, err := s.dockerClient.ListVolumes(ctx)
	if err != nil {
		s.logger.Error("Failed to list Docker volumes", zap.String("stack", name), zap.Error(err))
		return nil, fmt.Errorf("failed to list Docker volumes: %w", err)
	}

	containerInfo, err := s.getStackContainerVolumes(name)
	if err != nil {
		s.logger.Error("Failed to get container volume info", zap.String("stack", name), zap.Error(err))
		return nil, fmt.Errorf("failed to get container volume info: %w", err)
	}

	project := loader.NormalizeProjectName(name)
	declared := declaredVolumeNames(composeVolumes)
	var dockerVolumes []ownedVolume
	for _, vol := range dockerVolumeList.Volumes {
		if key, ok := ownedResourceKey(vol.Name, vol.Labels, project, labelComposeVolume, declared); ok {
			dockerVolumes = append(dockerVolumes, ownedVolume{key: key, volume: vol})
		} else if _, mounted := containerInfo[vol.Name]; mounted {
			dockerVolumes = append(dockerVolumes, ownedVolume{key: vol.Name, volume: vol})
		}
	}

	volumes := s.mergeVolumeInformation(composeVolumes, dockerVolumes, containerInfo)
	s.logger.Info("Stack volumes retrieved successfully",
		zap.String("stack", name),
		zap.Int("volume_count", len(volumes)))

	return volumes, nil
}

type ownedVolume struct {
	key    string
	volume *volume.Volume
}

func declaredVolumeNames(volumes map[string]Volume) map[string]string {
	declared := make(map[string]string, len(volumes))
	for key, volume := range volumes {
		if volume.resolvedName != "" {
			declared[volume.resolvedName] = key
		}
	}
	return declared
}

func (s *Service) getComposeVolumes(stackPath string) (map[string]Volume, error) {
	files, err := docker.FindComposeFiles(stackPath)
	if errors.Is(err, docker.ErrNoComposeFile) {
		return make(map[string]Volume), nil
	}
	if err != nil {
		return nil, err
	}

	return s.parseComposeVolumes(stackPath, files.Main)
}

func (s *Service) parseComposeVolumes(stackPath, composeFile string) (map[string]Volume, error) {
	stackName := filepath.Base(stackPath)

	output, err := s.commandExec.ComposeConfig(context.Background(), stackName)
	if err != nil {
		return nil, err
	}

	var composeData struct {
		Volumes  map[string]any `json:"volumes"`
		Services map[string]any `json:"services"`
	}

	if err := json.Unmarshal(output, &composeData); err != nil {
		return nil, fmt.Errorf("failed to unmarshal compose config: %w", err)
	}

	volumes := make(map[string]Volume)

	for volumeName, volumeConfig := range composeData.Volumes {
		vol := Volume{
			Name:   volumeName,
			Exists: false,
		}

		if config, ok := volumeConfig.(map[string]any); ok {
			if resolved, ok := config["name"].(string); ok {
				vol.resolvedName = resolved
			}
			if driver, ok := config["driver"].(string); ok {
				vol.Driver = driver
			}

			if external, ok := config["external"].(bool); ok {
				vol.External = external
			}

			if labels, ok := config["labels"].(map[string]any); ok {
				vol.Labels = make(map[string]string)
				for k, v := range labels {
					if str, ok := v.(string); ok {
						vol.Labels[k] = str
					}
				}
			}

			if driverOpts, ok := config["driver_opts"].(map[string]any); ok {
				vol.DriverOpts = make(map[string]string)
				for k, v := range driverOpts {
					if str, ok := v.(string); ok {
						vol.DriverOpts[k] = str
					}
				}
			}
		}

		volumes[volumeName] = vol
	}

	for _, serviceConfig := range composeData.Services {
		if serviceData, ok := serviceConfig.(map[string]any); ok {
			if volumesList, ok := serviceData["volumes"].([]any); ok {
				for _, volumeEntry := range volumesList {
					var volumeKey string
					var volumeSource string
					var volumeType = "bind"

					if volumeStr, ok := volumeEntry.(string); ok {

						parts := strings.Split(volumeStr, ":")
						if len(parts) >= 2 {
							source := parts[0]

							if strings.HasPrefix(source, "/") || strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../") || strings.HasPrefix(source, "~") {

								volumeKey = "bind:" + source
								volumeSource = source
								volumeType = "bind"
							} else {

								volumeKey = source
								volumeSource = source
								volumeType = "volume"
							}
						}
					} else if volumeData, ok := volumeEntry.(map[string]any); ok {

						if source, ok := volumeData["source"].(string); ok {
							volumeSource = source
							if volType, ok := volumeData["type"].(string); ok {
								volumeType = volType
							}

							if volumeType == "bind" {
								volumeKey = "bind:" + source
							} else {
								volumeKey = source
							}
						}
					}

					if volumeKey != "" && volumeSource != "" {
						if _, exists := volumes[volumeKey]; exists {

							continue
						}

						vol := Volume{
							Name:   volumeKey,
							Exists: false,
						}

						switch volumeType {
						case "bind":
							vol.Driver = "bind"
						case "tmpfs":
							vol.Driver = "tmpfs"
						default:
							vol.Driver = "local"
						}

						volumes[volumeKey] = vol
					}
				}
			}
		}
	}

	return volumes, nil
}

func (s *Service) getStackContainerVolumes(stackName string) (map[string][]VolumeUsage, error) {
	containers, err := s.listStackContainers(stackName)
	if err != nil {
		return nil, err
	}

	volumeUsage := make(map[string][]VolumeUsage)

	for _, ref := range containers {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		containerInfo, err := s.dockerClient.ContainerInspect(ctx, ref.ID)
		cancel()

		if err != nil {
			continue
		}

		for _, mount := range containerInfo.Mounts {
			volumeMount := VolumeMount{
				Type:     string(mount.Type),
				Source:   mount.Source,
				Target:   mount.Destination,
				ReadOnly: !mount.RW,
			}

			var volumeKey string
			if mount.Type == "volume" && mount.Name != "" {

				volumeKey = mount.Name
			} else if mount.Type == "bind" {

				volumeKey = "bind:" + mount.Source
			} else if mount.Type == "tmpfs" {

				volumeKey = "tmpfs:" + mount.Destination
			}

			if volumeKey != "" {
				usage := VolumeUsage{
					ContainerName: ref.Name,
					ServiceName:   ref.Service,
					Mounts:        []VolumeMount{volumeMount},
				}
				volumeUsage[volumeKey] = append(volumeUsage[volumeKey], usage)
			}
		}
	}

	return volumeUsage, nil
}

func (s *Service) mergeVolumeInformation(composeVolumes map[string]Volume, dockerVolumes []ownedVolume, containerInfo map[string][]VolumeUsage) []Volume {
	volumeMap := make(map[string]Volume)

	maps.Copy(volumeMap, composeVolumes)
	keyByDockerName := make(map[string]string, len(dockerVolumes))

	for _, owned := range dockerVolumes {
		var vol Volume
		volumeKey := owned.key
		dockerVol := owned.volume
		keyByDockerName[dockerVol.Name] = volumeKey

		if existing, exists := volumeMap[volumeKey]; exists {
			vol = existing
		} else {
			vol = Volume{
				Name: volumeKey,
			}
		}

		vol.Exists = true
		vol.Driver = dockerVol.Driver
		vol.Mountpoint = dockerVol.Mountpoint
		vol.Scope = dockerVol.Scope
		vol.Created = dockerVol.CreatedAt

		if dockerVol.Labels != nil {
			if vol.Labels == nil {
				vol.Labels = make(map[string]string)
			}
			maps.Copy(vol.Labels, dockerVol.Labels)
		}

		if dockerVol.Options != nil {
			if vol.DriverOpts == nil {
				vol.DriverOpts = make(map[string]string)
			}
			maps.Copy(vol.DriverOpts, dockerVol.Options)
		}

		volumeMap[volumeKey] = vol
	}

	for volumeKey, usage := range containerInfo {
		if key, ok := keyByDockerName[volumeKey]; ok {
			volumeKey = key
		}
		if vol, exists := volumeMap[volumeKey]; exists {
			vol.UsedBy = usage

			if strings.HasPrefix(volumeKey, "bind:") || strings.HasPrefix(volumeKey, "tmpfs:") {
				vol.Exists = true
			}

			volumeMap[volumeKey] = vol
		} else {

			newVol := Volume{
				Name:   volumeKey,
				Exists: true,
				UsedBy: usage,
			}

			if strings.HasPrefix(volumeKey, "bind:") {
				newVol.Driver = "bind"
			} else if strings.HasPrefix(volumeKey, "tmpfs:") {
				newVol.Driver = "tmpfs"
			} else {
				newVol.Driver = "local"
			}

			volumeMap[volumeKey] = newVol
		}
	}

	var result []Volume
	for _, volume := range volumeMap {
		result = append(result, volume)
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})

	return result
}

func (s *Service) GetStackEnvironmentVariables(name string, unmask bool) (map[string][]ServiceEnvironment, error) {
	s.logger.Info("Retrieving stack environment variables",
		zap.String("stack", name),
		zap.Bool("unmask", unmask))

	stackPath, err := validation.SanitizeStackPath(s.stackLocation, name)
	if err != nil {
		s.logger.Error("Invalid stack name for environment retrieval", zap.String("stack", name), zap.Error(err))
		return nil, fmt.Errorf("invalid stack name '%s': %w", name, err)
	}

	if _, err := os.Stat(stackPath); os.IsNotExist(err) {
		s.logger.Error("Stack not found for environment retrieval", zap.String("stack", name), zap.String("path", stackPath))
		return nil, fmt.Errorf("%w: %s", ErrStackNotFound, name)
	}

	composeEnvironment, err := s.getComposeEnvironment(stackPath)
	if err != nil {
		s.logger.Error("Failed to get compose environment", zap.String("stack", name), zap.Error(err))
		return nil, fmt.Errorf("failed to get compose environment: %w", err)
	}

	runtimeEnvironment, err := s.getRuntimeEnvironment(stackPath)
	if err != nil {
		s.logger.Error("Failed to get runtime environment", zap.String("stack", name), zap.Error(err))
		return nil, fmt.Errorf("failed to get runtime environment: %w", err)
	}

	envVars := s.mergeEnvironmentInformation(composeEnvironment, runtimeEnvironment, unmask)
	s.logger.Info("Stack environment variables retrieved successfully",
		zap.String("stack", name),
		zap.Int("service_count", len(envVars)),
		zap.Bool("unmask", unmask))

	return envVars, nil
}

func (s *Service) getComposeEnvironment(stackPath string) (map[string][]ServiceEnvironment, error) {
	files, err := docker.FindComposeFiles(stackPath)
	if errors.Is(err, docker.ErrNoComposeFile) {
		return make(map[string][]ServiceEnvironment), nil
	}
	if err != nil {
		return nil, err
	}

	return s.parseComposeEnvironment(stackPath, files.Main)
}

func (s *Service) parseComposeEnvironment(stackPath, composeFile string) (map[string][]ServiceEnvironment, error) {
	stackName := filepath.Base(stackPath)

	output, err := s.commandExec.ComposeConfig(context.Background(), stackName)
	if err != nil {
		return nil, err
	}

	var composeData struct {
		Services map[string]any `json:"services"`
	}

	if err := json.Unmarshal(output, &composeData); err != nil {
		return nil, fmt.Errorf("failed to unmarshal compose config: %w", err)
	}

	services := make(map[string][]ServiceEnvironment)

	for serviceName, serviceConfig := range composeData.Services {
		if serviceMap, ok := serviceConfig.(map[string]any); ok {
			var envVars []ServiceEnvironment

			if envConfig, exists := serviceMap["environment"]; exists {
				switch env := envConfig.(type) {
				case []any:
					for _, envVar := range env {
						if envStr, ok := envVar.(string); ok {
							key, value := s.parseEnvString(envStr)
							envVars = append(envVars, ServiceEnvironment{
								Variables: []EnvironmentVariable{{
									Key:             key,
									Value:           value,
									IsSensitive:     s.isSensitiveVariable(key),
									Source:          "compose",
									IsFromContainer: false,
								}},
							})
						}
					}
				case map[string]any:
					for key, val := range env {
						value := ""
						if val != nil {
							value = fmt.Sprintf("%v", val)
						}
						envVars = append(envVars, ServiceEnvironment{
							Variables: []EnvironmentVariable{{
								Key:             key,
								Value:           value,
								IsSensitive:     s.isSensitiveVariable(key),
								Source:          "compose",
								IsFromContainer: false,
							}},
						})
					}
				}
			}

			if len(envVars) > 0 {
				services[serviceName] = envVars
			}
		}
	}

	return services, nil
}

func (s *Service) getRuntimeEnvironment(stackPath string) (map[string][]ServiceEnvironment, error) {
	containers, err := s.listStackContainers(filepath.Base(stackPath))
	if err != nil {
		return nil, err
	}

	services := make(map[string][]ServiceEnvironment)

	for _, ref := range containers {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		containerJSON, err := s.dockerClient.ContainerInspect(ctx, ref.ID)
		cancel()

		if err != nil {
			continue
		}

		var containerEnvVars []EnvironmentVariable
		for _, envStr := range containerJSON.Config.Env {
			key, value := s.parseEnvString(envStr)
			containerEnvVars = append(containerEnvVars, EnvironmentVariable{
				Key:             key,
				Value:           value,
				IsSensitive:     s.isSensitiveVariable(key),
				Source:          "runtime",
				IsFromContainer: true,
			})
		}

		if len(containerEnvVars) > 0 {
			services[ref.Service] = append(services[ref.Service], ServiceEnvironment{
				Variables: containerEnvVars,
			})
		}
	}

	return services, nil
}

func (s *Service) mergeEnvironmentInformation(composeEnv, runtimeEnv map[string][]ServiceEnvironment, unmask bool) map[string][]ServiceEnvironment {
	result := make(map[string][]ServiceEnvironment)

	allServices := make(map[string]bool)
	for serviceName := range composeEnv {
		allServices[serviceName] = true
	}
	for serviceName := range runtimeEnv {
		allServices[serviceName] = true
	}

	for serviceName := range allServices {
		var mergedEnvVars []EnvironmentVariable
		envVarMap := make(map[string]EnvironmentVariable)

		if composeVars, exists := composeEnv[serviceName]; exists {
			for _, serviceEnv := range composeVars {
				for _, envVar := range serviceEnv.Variables {
					envVarMap[envVar.Key] = envVar
				}
			}
		}

		if runtimeVars, exists := runtimeEnv[serviceName]; exists {
			for _, serviceEnv := range runtimeVars {
				for _, envVar := range serviceEnv.Variables {
					if existing, exists := envVarMap[envVar.Key]; exists {
						if existing.Source == "compose" && envVar.Source == "runtime" {
							existing.IsFromContainer = true
						}
						envVarMap[envVar.Key] = existing
					} else {
						envVarMap[envVar.Key] = envVar
					}
				}
			}
		}

		for _, envVar := range envVarMap {
			masked := maskCredentials(envVar.Value)
			if envVar.IsSensitive && envVar.Value != "" {
				masked = maskedValue
			}
			envVar.IsSensitive = envVar.IsSensitive || masked != envVar.Value
			if !unmask {
				envVar.Value = masked
			}
			mergedEnvVars = append(mergedEnvVars, envVar)
		}

		sort.Slice(mergedEnvVars, func(i, j int) bool {
			return mergedEnvVars[i].Key < mergedEnvVars[j].Key
		})

		if len(mergedEnvVars) > 0 {
			result[serviceName] = []ServiceEnvironment{{
				Variables: mergedEnvVars,
			}}
		}
	}

	return result
}

func (s *Service) parseEnvString(envStr string) (key, value string) {
	parts := strings.SplitN(envStr, "=", 2)
	key = parts[0]
	if len(parts) == 2 {
		value = parts[1]
	}
	return key, value
}

var sensitiveKeywords = []string{
	"PASSWORD", "PASS", "SECRET", "TOKEN", "KEY", "API_KEY",
	"AUTH", "CREDENTIAL", "PRIVATE", "CERT", "SSL", "TLS",
	"JWT", "OAUTH", "BEARER", "SESSION", "COOKIE",
}

const maskedValue = "***"

var (
	userAndPassword = regexp.MustCompile(`(?s)(://[^:@/\s]*):.*@`)
	bareCredentials = regexp.MustCompile(`(?s)^([^:@/\s]+):(?:[^/]|/[^/]).*@`)
	userOnly        = regexp.MustCompile(`://[^:@/\s]+@`)
	namedCredential = regexp.MustCompile(
		`(?i)((?:password|passwd|pwd|passphrase|secret|token|credential|access_?key|api_?key)["']?\s*[=:]\s*)("[^"]*"|'[^']*'|[^;&\s]+)`,
	)
)

func maskCredentials(value string) string {
	value = userAndPassword.ReplaceAllString(value, "${1}:"+maskedValue+"@")
	value = bareCredentials.ReplaceAllString(value, "${1}:"+maskedValue+"@")
	value = userOnly.ReplaceAllString(value, "://"+maskedValue+"@")
	return namedCredential.ReplaceAllString(value, "${1}"+maskedValue)
}

func (s *Service) isSensitiveVariable(key string) bool {
	upperKey := strings.ToUpper(key)
	for _, keyword := range sensitiveKeywords {
		if strings.Contains(upperKey, keyword) {
			return true
		}
	}
	return false
}

func (s *Service) evaluateStack(stackName string) stackstate.State {
	model, modelErr := s.serviceCache.Model(stackName)

	stackPath := filepath.Join(s.stackLocation, stackName)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	summaries, err := s.listStackSummaries(ctx, stackPath, model.ProjectName)
	if err != nil {
		s.logger.Debug("Failed to list containers for stack state",
			zap.String("stack", stackName),
			zap.Error(err))
		return stackstate.Evaluate(model.Services, modelErr, nil)
	}

	facts := make([]stackstate.ContainerFacts, 0, len(summaries))
	for _, summary := range summaries {
		if fact, counted := containerFactsOf(summary, s.exitCodeOf(ctx, summary)); counted {
			facts = append(facts, fact)
		}
	}

	state := stackstate.Evaluate(model.Services, modelErr, facts)
	s.logger.Debug("Stack state evaluated",
		zap.String("stack", stackName),
		zap.String("status", state.Status),
		zap.Int("running_containers", state.RunningContainers),
		zap.Strings("reasons", state.Reasons))

	return state
}

func (s *Service) exitCodeOf(ctx context.Context, summary dockercontainer.Summary) *int {
	switch summary.State {
	case "created", "exited", "dead":
	default:
		return nil
	}
	details, err := s.dockerClient.ContainerInspect(ctx, summary.ID)
	if err != nil {
		s.logger.Debug("Failed to read the exit code of a container", zap.String("container", summary.ID), zap.Error(err))
		return nil
	}
	return &details.State.ExitCode
}

func containerFactsOf(summary dockercontainer.Summary, exitCode *int) (stackstate.ContainerFacts, bool) {
	service := summary.Labels[docker.LabelComposeService]
	if service == "" || summary.Labels[docker.LabelComposeOneOff] == "True" {
		return stackstate.ContainerFacts{}, false
	}
	return stackstate.ContainerFacts{
		Service:  service,
		State:    string(summary.State),
		Health:   stackstate.HealthFromStatus(summary.Status),
		ExitCode: exitCode,
	}, true
}

func (s *Service) listStackSummaries(ctx context.Context, stackPath, projectName string) ([]dockercontainer.Summary, error) {
	queries := [][]string{{docker.LabelComposeWorkingDir + "=" + stackPath}}
	if projectName != "" {
		queries = append(queries, []string{docker.LabelComposeProject + "=" + projectName})
	}

	byID := map[string]dockercontainer.Summary{}
	for _, labels := range queries {
		found, err := s.dockerClient.ContainerList(ctx, map[string][]string{"label": labels})
		if err != nil {
			return nil, fmt.Errorf("failed to list the containers of stack at %s: %w", stackPath, err)
		}
		for _, summary := range found {
			byID[summary.ID] = summary
		}
	}

	summaries := make([]dockercontainer.Summary, 0, len(byID))
	for _, summary := range byID {
		summaries = append(summaries, summary)
	}
	return summaries, nil
}

func healthDetailsFrom(state stackstate.State) *StackHealthDetails {
	return &StackHealthDetails{
		Percentage:       state.Percentage,
		ReadyServices:    state.ReadyServices,
		RequiredServices: state.RequiredServices,
		HealthyCount:     state.HealthyContainers,
		UnhealthyCount:   state.UnhealthyContainers,
		StoppedCount:     state.StoppedContainers,
		Reasons:          state.Reasons,
	}
}

func (s *Service) GetContainerImageDetails(stackName string) ([]ContainerImageDetails, error) {
	s.logger.Info("Retrieving container image details", zap.String("stack", stackName))

	ctx := context.Background()

	stackPath, err := validation.SanitizeStackPath(s.stackLocation, stackName)
	if err != nil {
		s.logger.Error("Invalid stack name for image details retrieval", zap.String("stack", stackName), zap.Error(err))
		return nil, fmt.Errorf("invalid stack name '%s': %w", stackName, err)
	}

	if _, err := os.Stat(stackPath); os.IsNotExist(err) {
		s.logger.Error("Stack not found for image details retrieval", zap.String("stack", stackName), zap.String("path", stackPath))
		return nil, fmt.Errorf("%w: %s", ErrStackNotFound, stackName)
	}

	containers, _, err := s.getContainerInfoViaAPI(stackName)
	if err != nil {
		s.logger.Error("Failed to get container info for image details", zap.String("stack", stackName), zap.Error(err))
		return nil, fmt.Errorf("failed to get container info: %w", err)
	}

	var imageDetails []ContainerImageDetails

	for _, containerList := range containers {
		for _, container := range containerList {
			if container.Image == "" {
				continue
			}

			imageInfo, err := s.dockerClient.ImageInspect(ctx, container.Image)
			if err != nil {
				s.logger.Error("Failed to inspect image",
					zap.String("stack", stackName),
					zap.String("container", container.Name),
					zap.String("image", container.Image),
					zap.Error(err))
				continue
			}

			history, err := s.dockerClient.ImageHistory(ctx, container.Image)
			if err != nil {
				s.logger.Warn("Failed to get image history",
					zap.String("stack", stackName),
					zap.String("image", container.Image),
					zap.Error(err))
				history = nil
			}

			var historyLayers []ImageHistoryLayer
			for _, layer := range history {
				historyLayers = append(historyLayers, ImageHistoryLayer{
					ID:        layer.ID,
					Created:   layer.Created,
					CreatedBy: layer.CreatedBy,
					Size:      layer.Size,
					Comment:   layer.Comment,
					Tags:      layer.Tags,
				})
			}

			exposedPorts := make(map[string]struct{})
			if imageInfo.Config.ExposedPorts != nil {
				for port := range imageInfo.Config.ExposedPorts {
					exposedPorts[port] = struct{}{}
				}
			}

			imageDetails = append(imageDetails, ContainerImageDetails{
				ContainerName: container.Name,
				ImageID:       imageInfo.ID,
				ImageName:     container.Image,
				ImageInfo: ImageInspectInfo{
					Architecture:  imageInfo.Architecture,
					OS:            imageInfo.Os,
					Size:          imageInfo.Size,
					VirtualSize:   imageInfo.Size,
					Author:        imageInfo.Author,
					Created:       imageInfo.Created,
					DockerVersion: imageInfo.DockerVersion,
					Parent:        imageInfo.Parent,
					RepoTags:      imageInfo.RepoTags,
					RepoDigests:   imageInfo.RepoDigests,
					Config: ImageConfig{
						User:         imageInfo.Config.User,
						Env:          imageInfo.Config.Env,
						Cmd:          imageInfo.Config.Cmd,
						Entrypoint:   imageInfo.Config.Entrypoint,
						WorkingDir:   imageInfo.Config.WorkingDir,
						ExposedPorts: exposedPorts,
						Labels:       imageInfo.Config.Labels,
					},
					RootFS: RootFS{
						Type:   imageInfo.RootFS.Type,
						Layers: imageInfo.RootFS.Layers,
					},
				},
				ImageHistory: historyLayers,
			})
		}
	}

	s.logger.Info("Container image details retrieved successfully",
		zap.String("stack", stackName),
		zap.Int("image_count", len(imageDetails)))

	return imageDetails, nil
}
