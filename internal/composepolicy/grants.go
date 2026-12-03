package composepolicy

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	KindNetworks       = "networks"
	KindVolumes        = "volumes"
	KindContainerNames = "container_names"
	KindExternalLinks  = "external_links"
	KindCapabilities   = "capabilities"
	KindDevices        = "devices"
	KindHostPaths      = "host_paths"
	KindHostNamespaces = "host_namespaces"
	KindDockerSocket   = "docker_socket"
	KindPrivileged     = "privileged"
	KindBuild          = "build"

	NamespaceNetwork = "network"
	NamespacePID     = "pid"
	NamespaceIPC     = "ipc"
	NamespaceUTS     = "uts"

	BuildSSH         = "ssh"
	BuildSecrets     = "secrets"
	BuildHostNetwork = "host_network"

	DeviceGPU = "gpu"
)

var grantKinds = []string{
	KindNetworks, KindVolumes, KindContainerNames, KindExternalLinks, KindCapabilities, KindDevices, KindHostPaths,
	KindHostNamespaces, KindDockerSocket, KindPrivileged, KindBuild,
}

var (
	ErrInvalidGrants = errors.New("invalid grants")

	resourceNamePattern   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	containerIDPattern    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	capabilityNamePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	namespaceValues       = []string{NamespaceNetwork, NamespacePID, NamespaceIPC, NamespaceUTS}
	buildValues           = []string{BuildSSH, BuildSecrets, BuildHostNetwork}
)

type HostPathGrant struct {
	Path     string `json:"path"`
	ReadOnly bool   `json:"read_only"`
}

type Grants struct {
	Networks       []string        `json:"networks"`
	Volumes        []string        `json:"volumes"`
	ContainerNames []string        `json:"container_names"`
	ExternalLinks  []string        `json:"external_links"`
	Capabilities   []string        `json:"capabilities"`
	Devices        []string        `json:"devices"`
	HostPaths      []HostPathGrant `json:"host_paths"`
	HostNamespaces []string        `json:"host_namespaces"`
	DockerSocket   bool            `json:"docker_socket"`
	Privileged     bool            `json:"privileged"`
	Build          []string        `json:"build"`
}

func ParseCeiling(value string) (map[string]bool, error) {
	ceiling := make(map[string]bool)
	if strings.TrimSpace(value) == "none" {
		return ceiling, nil
	}
	for _, kind := range strings.Split(value, ",") {
		kind = strings.TrimSpace(kind)
		if kind == "" {
			continue
		}
		if !slices.Contains(grantKinds, kind) {
			return nil, fmt.Errorf("unknown grant type %q in COMPOSE_GRANT_TYPES; known types: %s", kind, strings.Join(grantKinds, ", "))
		}
		ceiling[kind] = true
	}
	return ceiling, nil
}

func ceilingList(ceiling map[string]bool) []string {
	kinds := []string{}
	for _, kind := range grantKinds {
		if ceiling[kind] {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

func (g Grants) kindsInUse() []string {
	used := map[string]bool{
		KindNetworks:       len(g.Networks) > 0,
		KindVolumes:        len(g.Volumes) > 0,
		KindContainerNames: len(g.ContainerNames) > 0,
		KindExternalLinks:  len(g.ExternalLinks) > 0,
		KindCapabilities:   len(g.Capabilities) > 0,
		KindDevices:        len(g.Devices) > 0,
		KindHostPaths:      len(g.HostPaths) > 0,
		KindHostNamespaces: len(g.HostNamespaces) > 0,
		KindDockerSocket:   g.DockerSocket,
		KindPrivileged:     g.Privileged,
		KindBuild:          len(g.Build) > 0,
	}
	kinds := []string{}
	for _, kind := range grantKinds {
		if used[kind] {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

func (g Grants) withinCeiling(ceiling map[string]bool) Grants {
	effective := Grants{}
	if ceiling[KindNetworks] {
		effective.Networks = g.Networks
	}
	if ceiling[KindVolumes] {
		effective.Volumes = g.Volumes
	}
	if ceiling[KindContainerNames] {
		effective.ContainerNames = g.ContainerNames
	}
	if ceiling[KindExternalLinks] {
		effective.ExternalLinks = g.ExternalLinks
	}
	if ceiling[KindCapabilities] {
		effective.Capabilities = g.Capabilities
	}
	if ceiling[KindDevices] {
		effective.Devices = g.Devices
	}
	if ceiling[KindHostPaths] {
		effective.HostPaths = g.HostPaths
	}
	if ceiling[KindHostNamespaces] {
		effective.HostNamespaces = g.HostNamespaces
	}
	effective.DockerSocket = g.DockerSocket && ceiling[KindDockerSocket]
	effective.Privileged = g.Privileged && ceiling[KindPrivileged]
	if ceiling[KindBuild] {
		effective.Build = g.Build
	}
	return effective
}

func (g Grants) withEmptyLists() Grants {
	for _, list := range []*[]string{&g.Networks, &g.Volumes, &g.ContainerNames, &g.ExternalLinks, &g.Capabilities, &g.Devices, &g.HostNamespaces, &g.Build} {
		if *list == nil {
			*list = []string{}
		}
	}
	if g.HostPaths == nil {
		g.HostPaths = []HostPathGrant{}
	}
	return g
}

func (g Grants) validate(ceiling map[string]bool, protected protectedLocations) error {
	for _, kind := range g.kindsInUse() {
		if !ceiling[kind] {
			return fmt.Errorf("%w: %s grants are disabled by the agent's COMPOSE_GRANT_TYPES", ErrInvalidGrants, kind)
		}
	}
	for _, name := range append(append([]string{}, g.Networks...), g.Volumes...) {
		if !resourceNamePattern.MatchString(name) {
			return fmt.Errorf("%w: %q is not a valid network or volume name", ErrInvalidGrants, name)
		}
	}
	for _, name := range append(append([]string{}, g.ContainerNames...), g.ExternalLinks...) {
		if !resourceNamePattern.MatchString(name) || containerIDPattern.MatchString(name) {
			return fmt.Errorf("%w: %q is not a valid container name", ErrInvalidGrants, name)
		}
	}
	for _, capability := range g.Capabilities {
		normalised := normaliseCapability(capability)
		if !capabilityNamePattern.MatchString(normalised) || normalised == "ALL" {
			return fmt.Errorf("%w: %q is not a single capability name", ErrInvalidGrants, capability)
		}
	}
	for _, device := range g.Devices {
		if device != DeviceGPU && (filepath.Clean(device) != device || !within(device, "/dev") || device == "/dev") {
			return fmt.Errorf("%w: device %q must be a path under /dev or %q", ErrInvalidGrants, device, DeviceGPU)
		}
	}
	for _, grant := range g.HostPaths {
		if !filepath.IsAbs(grant.Path) || filepath.Clean(grant.Path) != grant.Path || grant.Path == "/" {
			return fmt.Errorf("%w: host path %q must be an absolute, cleaned path other than /", ErrInvalidGrants, grant.Path)
		}
		if protected.overlap(grant.Path) {
			return fmt.Errorf("%w: host path %q overlaps a location Berth manages (stacks, secrets or backups)", ErrInvalidGrants, grant.Path)
		}
	}
	for _, namespace := range g.HostNamespaces {
		if !slices.Contains(namespaceValues, namespace) {
			return fmt.Errorf("%w: host namespace %q must be one of %s", ErrInvalidGrants, namespace, strings.Join(namespaceValues, ", "))
		}
	}
	for _, feature := range g.Build {
		if !slices.Contains(buildValues, feature) {
			return fmt.Errorf("%w: build feature %q must be one of %s", ErrInvalidGrants, feature, strings.Join(buildValues, ", "))
		}
	}
	return nil
}

func normaliseCapability(capability string) string {
	return strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(capability)), "CAP_")
}

func within(path, dir string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

type protectedLocations struct {
	stackLocation   string
	secretsLocation string
	backupLocation  string
}

func (p protectedLocations) overlap(path string) bool {
	for _, location := range []string{p.stackLocation, p.secretsLocation, p.backupLocation} {
		if location != "" && (within(path, location) || within(location, path)) {
			return true
		}
	}
	return false
}
