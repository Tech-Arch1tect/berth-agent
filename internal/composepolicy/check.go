package composepolicy

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
)

var dockerSocketPaths = []string{"/var/run/docker.sock", "/run/docker.sock"}

var networkFilesystemTypes = []string{"nfs", "nfs4", "cifs", "smb3"}

type Violation struct {
	Service string `json:"service,omitempty"`
	Key     string `json:"key"`
	Value   string `json:"value"`
	Grant   string `json:"grant,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

func (v Violation) String() string {
	subject := v.Key
	if v.Service != "" {
		subject = "service " + v.Service + ": " + v.Key
	}
	switch {
	case v.Reason != "":
		return fmt.Sprintf("%s %q is not allowed: %s", subject, v.Value, v.Reason)
	case v.Grant == "":
		return fmt.Sprintf("%s %q is not allowed", subject, v.Value)
	default:
		return fmt.Sprintf("%s %q needs the %s grant", subject, v.Value, v.Grant)
	}
}

type ViolationsError struct {
	Violations []Violation
}

func (e *ViolationsError) Error() string {
	messages := make([]string, len(e.Violations))
	for i, violation := range e.Violations {
		messages[i] = violation.String()
	}
	return docker.ErrComposePolicy.Error() + ": " + strings.Join(messages, "; ")
}

func (e *ViolationsError) Unwrap() error {
	return docker.ErrComposePolicy
}

type checkedPath struct {
	service string
	key     string
	path    string
}

type hostSource struct {
	checkedPath
	root string
}

type Evaluator struct {
	stackPath       string
	ownSecrets      string
	projectName     string
	grants          Grants
	protected       protectedLocations
	exempt          bool
	violations      []Violation
	alreadyReported map[Violation]bool
	checked         []checkedPath
	writable        []string
	hostSources     []hostSource
}

func (e *Evaluator) Err() error {
	if e.exempt || len(e.violations) == 0 {
		return nil
	}
	return &ViolationsError{Violations: e.violations}
}

func (e *Evaluator) Violations() []Violation {
	if e.exempt {
		return []Violation{}
	}
	return append([]Violation{}, e.violations...)
}

func (e *Evaluator) report(service, key, value, grant string) {
	e.add(Violation{Service: service, Key: key, Value: value, Grant: grant})
}

func (e *Evaluator) reportReason(service, key, value, reason string) {
	e.add(Violation{Service: service, Key: key, Value: value, Reason: reason})
}

func (e *Evaluator) add(violation Violation) {
	if e.alreadyReported[violation] {
		return
	}
	e.alreadyReported[violation] = true
	e.violations = append(e.violations, violation)
}

const agentReadReason = "compose reads it inside the agent, so it must be inside the stack"

func (e *Evaluator) record(service, key, path string, write bool) (checkedPath, bool) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(e.stackPath, path)
	}
	path = filepath.Clean(path)
	if within(path, e.protected.stackLocation) || within(path, e.protected.secretsLocation) {
		resolved, err := resolveExisting(path)
		if err != nil {
			e.report(service, key, path, "")
			return checkedPath{}, false
		}
		path = resolved
	}
	use := checkedPath{service: service, key: key, path: path}
	e.checked = append(e.checked, use)
	if write {
		e.writable = append(e.writable, path)
	}
	return use, true
}

func (e *Evaluator) AgentPath(service, key, path string) {
	use, ok := e.record(service, key, path, false)
	if ok && !within(use.path, e.stackPath) {
		e.reportReason(service, key, use.path, agentReadReason)
	}
}

func (e *Evaluator) HostPath(service, key, path string, write bool) {
	use, ok := e.record(service, key, path, write)
	if !ok {
		return
	}
	path = use.path
	if within(path, e.stackPath) || within(path, e.ownSecrets) {
		return
	}
	if e.protected.overlap(path) {
		e.report(service, key, path, "")
		return
	}
	if slices.Contains(dockerSocketPaths, path) {
		if !e.grants.DockerSocket {
			e.report(service, key, path, KindDockerSocket)
			return
		}
		e.hostSources = append(e.hostSources, hostSource{checkedPath: use, root: path})
		return
	}
	for _, socket := range dockerSocketPaths {
		if within(socket, path) && !e.grants.DockerSocket {
			e.report(service, key, path, KindDockerSocket)
		}
	}
	for _, grant := range e.grants.HostPaths {
		if within(path, grant.Path) && (!write || !grant.ReadOnly) {
			e.hostSources = append(e.hostSources, hostSource{checkedPath: use, root: grant.Path})
			return
		}
	}
	e.report(service, key, path, KindHostPaths)
}

func (e *Evaluator) Volume(key, name, driver string, options map[string]string) {
	if !strings.HasPrefix(name, e.projectName+"_") && !slices.Contains(e.grants.Volumes, name) {
		e.report("", key, name, KindVolumes)
	}
	if driver != "" && driver != "local" {
		e.privileged("", key+".driver", driver)
	}
	e.VolumeDevice(key, options)
}

func (e *Evaluator) VolumeDevice(key string, options map[string]string) {
	if device := options["device"]; device != "" && !slices.Contains(networkFilesystemTypes, options["type"]) {
		e.HostPath("", key+".driver_opts.device", device, true)
	}
}

func (e *Evaluator) readByCompose(path string) {
	e.checked = append(e.checked, checkedPath{key: "compose file", path: path})
}

func (e *Evaluator) checkNesting() {
	for _, use := range e.checked {
		for _, writable := range e.writable {
			if use.path != writable && within(use.path, writable) {
				e.reportReason(use.service, use.key, use.path, fmt.Sprintf("it lies beneath the writable bind %q, so a container could replace it", writable))
			}
		}
	}
}

func (e *Evaluator) StackDirectory(key, path string) {
	if filepath.Clean(path) != e.stackPath {
		e.report("", key, path, "")
	}
}

func (e *Evaluator) SecretsDirectory(key, path string) {
	if filepath.Clean(path) != e.ownSecrets {
		e.report("", key, path, "")
	}
}

func (e *Evaluator) Forbidden(key, value string) {
	e.report("", key, value, "")
}

func (e *Evaluator) checkProject(project *types.Project) {
	for _, name := range sortedKeys(project.Volumes) {
		volume := project.Volumes[name]
		e.Volume("volumes."+name, volume.Name, volume.Driver, volume.DriverOpts)
	}
	for _, name := range sortedKeys(project.Networks) {
		e.network("", "networks."+name, project.Networks[name])
	}
	for _, name := range sortedKeys(project.Secrets) {
		e.fileObject("secrets."+name, types.FileObjectConfig(project.Secrets[name]))
	}
	for _, name := range sortedKeys(project.Configs) {
		e.fileObject("configs."+name, types.FileObjectConfig(project.Configs[name]))
	}
	for _, name := range sortedKeys(project.Services) {
		e.service(name, project.Services[name])
	}
	e.checkNesting()
}

func (e *Evaluator) network(service, key string, network types.NetworkConfig) {
	switch {
	case network.Name == "host":
		e.namespace(service, key, network.Name, NamespaceNetwork)
	case network.Name == "none" || network.Name == "bridge":
	case !strings.HasPrefix(network.Name, e.projectName+"_") && !slices.Contains(e.grants.Networks, network.Name):
		e.report(service, key, network.Name, KindNetworks)
	}
	if network.Driver != "" && network.Driver != "bridge" && network.Driver != "overlay" {
		e.privileged(service, key+".driver", network.Driver)
	}
}

func (e *Evaluator) fileObject(key string, object types.FileObjectConfig) {
	if object.External {
		e.report("", key+".external", object.Name, "")
	}
	if object.File != "" {
		e.HostPath("", key+".file", object.File, false)
	}
}

func (e *Evaluator) namespace(service, key, value, namespace string) {
	if !slices.Contains(e.grants.HostNamespaces, namespace) {
		e.report(service, key, value, KindHostNamespaces)
	}
}

func (e *Evaluator) sharedNamespace(service, key, value, namespace string) {
	switch {
	case value == "host":
		e.namespace(service, key, value, namespace)
	case strings.HasPrefix(value, "container:"):
		e.report(service, key, value, "")
	}
}

func (e *Evaluator) privileged(service, key, value string) {
	if !e.grants.Privileged {
		e.report(service, key, value, KindPrivileged)
	}
}

func (e *Evaluator) build(service, feature, key, value string) {
	if !slices.Contains(e.grants.Build, feature) {
		e.report(service, key, value, KindBuild)
	}
}

func (e *Evaluator) service(name string, service types.ServiceConfig) {
	if service.Provider != nil {
		e.report(name, "provider", service.Provider.Type, "")
	}
	if service.ContainerName != "" && !slices.Contains(e.grants.ContainerNames, service.ContainerName) {
		e.report(name, "container_name", service.ContainerName, KindContainerNames)
	}
	for _, link := range service.ExternalLinks {
		target, _, _ := strings.Cut(link, ":")
		if !slices.Contains(e.grants.ExternalLinks, target) {
			e.report(name, "external_links", target, KindExternalLinks)
		}
	}
	if service.Privileged {
		e.privileged(name, "privileged", "true")
	}
	for _, hook := range append(append([]types.ServiceHook{}, service.PostStart...), service.PreStop...) {
		if hook.Privileged {
			e.privileged(name, "hook privileged", "true")
		}
	}
	for _, capability := range service.CapAdd {
		normalised := normaliseCapability(capability)
		if normalised == "ALL" {
			e.privileged(name, "cap_add", capability)
			continue
		}
		if !slices.ContainsFunc(e.grants.Capabilities, func(granted string) bool { return normaliseCapability(granted) == normalised }) {
			e.report(name, "cap_add", capability, KindCapabilities)
		}
	}
	for _, device := range service.Devices {
		if !slices.Contains(e.grants.Devices, device.Source) {
			e.report(name, "devices", device.Source, KindDevices)
		}
	}
	if (len(service.Gpus) > 0 || hasDeviceReservation(service)) && !slices.Contains(e.grants.Devices, DeviceGPU) {
		e.report(name, "gpus", DeviceGPU, KindDevices)
	}
	if len(service.DeviceCgroupRules) > 0 {
		e.privileged(name, "device_cgroup_rules", strings.Join(service.DeviceCgroupRules, ","))
	}
	for _, option := range service.SecurityOpt {
		if option != "no-new-privileges" && option != "no-new-privileges:true" && option != "no-new-privileges=true" {
			e.privileged(name, "security_opt", option)
		}
	}
	if service.Runtime != "" && service.Runtime != "runc" {
		e.privileged(name, "runtime", service.Runtime)
	}
	if service.UserNSMode == "host" {
		e.privileged(name, "userns_mode", service.UserNSMode)
	}
	if service.Cgroup == "host" {
		e.privileged(name, "cgroup", service.Cgroup)
	}
	if service.CgroupParent != "" {
		e.privileged(name, "cgroup_parent", service.CgroupParent)
	}
	e.networkMode(name, service.NetworkMode)
	e.sharedNamespace(name, "pid", service.Pid, NamespacePID)
	e.sharedNamespace(name, "ipc", service.Ipc, NamespaceIPC)
	if service.Uts == "host" {
		e.namespace(name, "uts", service.Uts, NamespaceUTS)
	}
	for _, source := range service.VolumesFrom {
		if strings.HasPrefix(source, "container:") {
			e.report(name, "volumes_from", source, "")
		}
	}
	for _, volume := range service.Volumes {
		switch volume.Type {
		case types.VolumeTypeBind:
			e.HostPath(name, "volumes", volume.Source, !volume.ReadOnly)
		case types.VolumeTypeVolume, types.VolumeTypeTmpfs, types.VolumeTypeImage:
		default:
			e.report(name, "volumes", volume.Type+":"+volume.Source, "")
		}
	}
	for _, envFile := range service.EnvFiles {
		e.AgentPath(name, "env_file", envFile.Path)
	}
	for _, labelFile := range service.LabelFiles {
		e.AgentPath(name, "label_file", labelFile)
	}
	if service.CredentialSpec != nil && service.CredentialSpec.File != "" {
		e.HostPath(name, "credential_spec.file", service.CredentialSpec.File, false)
	}
	if service.Build != nil {
		e.buildConfig(name, service.Build)
	}
}

func (e *Evaluator) networkMode(service, mode string) {
	switch {
	case mode == "" || mode == "none" || mode == "bridge" || mode == "default" || strings.HasPrefix(mode, "service:"):
	case mode == "host":
		e.namespace(service, "network_mode", mode, NamespaceNetwork)
	case strings.HasPrefix(mode, "container:"):
		e.report(service, "network_mode", mode, "")
	default:
		e.network(service, "network_mode", types.NetworkConfig{Name: mode})
	}
}

func (e *Evaluator) buildConfig(service string, build *types.BuildConfig) {
	localContext := build.Context != "" && !isRemoteReference(build.Context)
	if localContext {
		e.AgentPath(service, "build.context", build.Context)
		if build.Dockerfile != "" && build.DockerfileInline == "" {
			dockerfile := build.Dockerfile
			if !filepath.IsAbs(dockerfile) {
				dockerfile = filepath.Join(build.Context, dockerfile)
			}
			e.AgentPath(service, "build.dockerfile", dockerfile)
		}
	}
	for _, name := range sortedKeys(build.AdditionalContexts) {
		context := build.AdditionalContexts[name]
		switch {
		case strings.HasPrefix(context, "oci-layout://"):
			e.AgentPath(service, "build.additional_contexts."+name, strings.TrimPrefix(context, "oci-layout://"))
		case strings.HasPrefix(context, "docker-image://"), strings.HasPrefix(context, "service:"), strings.HasPrefix(context, "target:"), isRemoteReference(context):
		default:
			e.AgentPath(service, "build.additional_contexts."+name, context)
		}
	}
	if len(build.SSH) > 0 {
		e.build(service, BuildSSH, "build.ssh", "ssh")
	}
	if len(build.Secrets) > 0 {
		e.build(service, BuildSecrets, "build.secrets", build.Secrets[0].Source)
	}
	if build.Network == "host" {
		e.build(service, BuildHostNetwork, "build.network", build.Network)
	}
	if len(build.Entitlements) > 0 {
		e.privileged(service, "build.entitlements", strings.Join(build.Entitlements, ","))
	}
	if build.Privileged {
		e.privileged(service, "build.privileged", "true")
	}
}

func hasDeviceReservation(service types.ServiceConfig) bool {
	return service.Deploy != nil && service.Deploy.Resources.Reservations != nil && len(service.Deploy.Resources.Reservations.Devices) > 0
}

func resolveExisting(path string) (string, error) {
	existing := path
	var missing []string
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		missing = append([]string{filepath.Base(existing)}, missing...)
		existing = parent
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{resolved}, missing...)...), nil
}

func sortedKeys[V any](items map[string]V) []string {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
