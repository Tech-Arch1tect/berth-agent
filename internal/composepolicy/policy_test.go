package composepolicy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
)

const everyGrantType = "networks,volumes,container_names,external_links,capabilities,devices,host_paths,host_namespaces,docker_socket,privileged,build"

type fixture struct {
	stacks  string
	secrets string
	backups string
	grants  string
	policy  *Policy
}

func newFixture(t *testing.T, ceiling string) *fixture {
	t.Helper()
	base := t.TempDir()
	f := &fixture{
		stacks:  filepath.Join(base, "stacks"),
		secrets: filepath.Join(base, "secrets"),
		backups: filepath.Join(base, "backups"),
		grants:  filepath.Join(base, "grants"),
	}
	for _, dir := range []string{f.stacks, f.secrets, f.backups} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	policy, err := New(&config.Config{
		StackLocation:     f.stacks,
		SecretsLocation:   f.secrets,
		BackupLocation:    f.backups,
		ComposeGrantsDir:  f.grants,
		ComposeGrantTypes: ceiling,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.policy = policy
	return f
}

func (f *fixture) writeStack(t *testing.T, stack string, files map[string]string) string {
	t.Helper()
	stackPath := filepath.Join(f.stacks, stack)
	for name, content := range files {
		path := filepath.Join(stackPath, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return stackPath
}

func (f *fixture) check(t *testing.T, stack string) error {
	t.Helper()
	files, err := docker.FindComposeFiles(filepath.Join(f.stacks, stack))
	if err != nil {
		t.Fatal(err)
	}
	return f.policy.CheckCompose(t.Context(), stack, loader.NormalizeProjectName(stack), files, false)
}

func violationsOf(t *testing.T, err error) []Violation {
	t.Helper()
	var refused *ViolationsError
	if !errors.As(err, &refused) {
		t.Fatalf("expected policy violations, got %v", err)
	}
	if !errors.Is(err, docker.ErrComposePolicy) {
		t.Fatalf("violations must wrap ErrComposePolicy: %v", err)
	}
	return refused.Violations
}

func hasViolation(violations []Violation, key, grant string) bool {
	for _, violation := range violations {
		if violation.Key == key && violation.Grant == grant {
			return true
		}
	}
	return false
}

func TestComposeFeaturesNeedTheirGrant(t *testing.T) {
	tests := []struct {
		name    string
		service string
		top     string
		key     string
		grant   string
		lift    Grants
	}{
		{name: "privileged", service: "privileged: true", key: "privileged", grant: KindPrivileged, lift: Grants{Privileged: true}},
		{name: "capability", service: "cap_add: [NET_ADMIN]", key: "cap_add", grant: KindCapabilities, lift: Grants{Capabilities: []string{"CAP_NET_ADMIN"}}},
		{name: "every capability", service: "cap_add: [ALL]", key: "cap_add", grant: KindPrivileged, lift: Grants{Privileged: true}},
		{name: "device", service: "devices: [/dev/fuse]", key: "devices", grant: KindDevices, lift: Grants{Devices: []string{"/dev/fuse"}}},
		{name: "gpu", service: "gpus: all", key: "gpus", grant: KindDevices, lift: Grants{Devices: []string{DeviceGPU}}},
		{name: "unconfined seccomp", service: "security_opt: [seccomp=unconfined]", key: "security_opt", grant: KindPrivileged, lift: Grants{Privileged: true}},
		{name: "host network", service: "network_mode: host", key: "network_mode", grant: KindHostNamespaces, lift: Grants{HostNamespaces: []string{NamespaceNetwork}}},
		{name: "host pid", service: "pid: host", key: "pid", grant: KindHostNamespaces, lift: Grants{HostNamespaces: []string{NamespacePID}}},
		{name: "host ipc", service: "ipc: host", key: "ipc", grant: KindHostNamespaces, lift: Grants{HostNamespaces: []string{NamespaceIPC}}},
		{name: "host uts", service: "uts: host", key: "uts", grant: KindHostNamespaces, lift: Grants{HostNamespaces: []string{NamespaceUTS}}},
		{name: "host user namespace", service: "userns_mode: host", key: "userns_mode", grant: KindPrivileged, lift: Grants{Privileged: true}},
		{name: "cgroup parent", service: "cgroup_parent: /system.slice", key: "cgroup_parent", grant: KindPrivileged, lift: Grants{Privileged: true}},
		{name: "runtime", service: "runtime: runsc", key: "runtime", grant: KindPrivileged, lift: Grants{Privileged: true}},
		{name: "privileged hook", service: "post_start: [{command: [id], privileged: true}]", key: "hook privileged", grant: KindPrivileged, lift: Grants{Privileged: true}},
		{name: "host bind", service: "volumes: [/etc:/host-etc]", key: "volumes", grant: KindHostPaths, lift: Grants{HostPaths: []HostPathGrant{{Path: "/etc"}}}},
		{name: "read-only host bind under a read-only grant", service: "volumes: [/srv/media:/media:ro]", key: "volumes", grant: KindHostPaths, lift: Grants{HostPaths: []HostPathGrant{{Path: "/srv", ReadOnly: true}}}},
		{name: "docker socket", service: "volumes: [/var/run/docker.sock:/var/run/docker.sock]", key: "volumes", grant: KindDockerSocket, lift: Grants{DockerSocket: true}},
		{name: "external network", service: "networks: [proxy]", top: "networks:\n  proxy:\n    external: true\n", key: "networks.proxy", grant: KindNetworks, lift: Grants{Networks: []string{"proxy"}}},
		{name: "network by mode", service: "network_mode: proxy", key: "network_mode", grant: KindNetworks, lift: Grants{Networks: []string{"proxy"}}},
		{name: "foreign volume", service: "volumes: [shared:/data]", top: "volumes:\n  shared:\n    name: other_data\n", key: "volumes.shared", grant: KindVolumes, lift: Grants{Volumes: []string{"other_data"}}},
		{name: "container name", service: "container_name: proxy", key: "container_name", grant: KindContainerNames, lift: Grants{ContainerNames: []string{"proxy"}}},
		{name: "container name with the project prefix", service: "container_name: app-web", key: "container_name", grant: KindContainerNames, lift: Grants{ContainerNames: []string{"app-web"}}},
		{name: "external link", service: "external_links: [other-db-1:db]", key: "external_links", grant: KindExternalLinks, lift: Grants{ExternalLinks: []string{"other-db-1"}}},
		{name: "external link without an alias", service: "external_links: [other-db-1]", key: "external_links", grant: KindExternalLinks, lift: Grants{ExternalLinks: []string{"other-db-1"}}},
		{name: "host path volume", service: "volumes: [data:/data]", top: "volumes:\n  data:\n    driver_opts: {type: none, o: bind, device: /srv/data}\n", key: "volumes.data.driver_opts.device", grant: KindHostPaths, lift: Grants{HostPaths: []HostPathGrant{{Path: "/srv/data"}}}},
		{name: "volume plugin", service: "volumes: [data:/data]", top: "volumes:\n  data:\n    driver: rexray\n", key: "volumes.data.driver", grant: KindPrivileged, lift: Grants{Privileged: true}},
		{name: "macvlan network", service: "networks: [lan]", top: "networks:\n  lan:\n    driver: macvlan\n", key: "networks.lan.driver", grant: KindPrivileged, lift: Grants{Privileged: true}},
		{name: "build ssh", service: "build: {context: ., ssh: [default]}", key: "build.ssh", grant: KindBuild, lift: Grants{Build: []string{BuildSSH}}},
		{name: "build host network", service: "build: {context: ., network: host}", key: "build.network", grant: KindBuild, lift: Grants{Build: []string{BuildHostNetwork}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t, everyGrantType)
			f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    " + test.service + "\n" + test.top})

			if !hasViolation(violationsOf(t, f.check(t, "app")), test.key, test.grant) {
				t.Fatalf("expected %s on %q, got %v", test.grant, test.key, f.check(t, "app"))
			}
			if err := f.policy.SetGrants("app", test.lift); err != nil {
				t.Fatal(err)
			}
			if err := f.check(t, "app"); err != nil {
				t.Fatalf("the %s grant did not lift the refusal: %v", test.grant, err)
			}
		})
	}
}

func TestComposeFeaturesThatNoGrantAllows(t *testing.T) {
	tests := []struct {
		name    string
		service string
		top     string
		key     string
	}{
		{name: "provider", service: "provider: {type: /opt/compose/app/p.sh}", key: "provider"},
		{name: "another container's network", service: "network_mode: container:other-web-1", key: "network_mode"},
		{name: "another container's volumes", service: "volumes_from: [container:other-web-1]", key: "volumes_from"},
		{name: "another stack's directory", service: "volumes: [../other:/other]", key: "volumes"},
		{name: "another stack's secrets", service: "volumes: [SECRETS/other:/s:ro]", key: "volumes"},
		{name: "the backup location", service: "volumes: [BACKUPS:/b:ro]", key: "volumes"},
		{name: "external secret", service: "secrets: [db]", top: "secrets:\n  db:\n    external: true\n", key: "secrets.db.external"},
		{name: "env file read by the agent", service: "env_file: [/etc/app.env]", key: "env_file"},
		{name: "label file read by the agent", service: "label_file: [/etc/app.labels]", key: "label_file"},
		{name: "build context outside", service: "build: {context: /etc/src}", key: "build.context"},
		{name: "dockerfile outside", service: "build: {context: ., dockerfile: /etc/Dockerfile}", key: "build.dockerfile"},
		{name: "additional context outside", service: "build: {context: ., additional_contexts: {extra: /etc/extra}}", key: "build.additional_contexts.extra"},
		{name: "oci layout outside", service: "build: {context: ., additional_contexts: {base: \"oci-layout:///etc/layout\"}}", key: "build.additional_contexts.base"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t, everyGrantType)
			service := strings.NewReplacer("SECRETS", f.secrets, "BACKUPS", f.backups).Replace(test.service)
			f.writeStack(t, "other", map[string]string{"compose.yaml": "services: {}\n"})
			f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    " + service + "\n" + test.top})
			everything := Grants{
				HostPaths:      []HostPathGrant{{Path: "/etc"}},
				HostNamespaces: []string{NamespaceNetwork, NamespacePID, NamespaceIPC, NamespaceUTS},
				DockerSocket:   true,
				Privileged:     true,
			}
			if err := f.policy.SetGrants("app", everything); err != nil {
				t.Fatal(err)
			}

			if !hasViolation(violationsOf(t, f.check(t, "app")), test.key, "") {
				t.Fatalf("expected %q to be refused outright, got %v", test.key, f.check(t, "app"))
			}
		})
	}
}

func TestOwnSecretsCannotBecomeEnvironmentFiles(t *testing.T) {
	f := newFixture(t, everyGrantType)
	secret := filepath.Join(f.secrets, "app", "db")
	if err := os.MkdirAll(filepath.Dir(secret), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("PASSWORD=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    env_file: [" + secret + "]\n    volumes: [" + secret + ":/run/db:ro]\n"})

	violations := violationsOf(t, f.check(t, "app"))
	if len(violations) != 1 || violations[0].Key != "env_file" || violations[0].Grant != "" {
		t.Fatalf("expected only the env_file refused, got %v", violations)
	}
}

func TestOrdinaryStacksPass(t *testing.T) {
	f := newFixture(t, everyGrantType)
	f.writeStack(t, "app", map[string]string{
		"compose.yaml": `services:
  web:
    image: nginx
    ports: ["8080:80"]
    environment: {MODE: production}
    env_file: [./app.env]
    volumes: [./html:/usr/share/nginx/html:ro, data:/data, {type: tmpfs, target: /tmp}]
    networks: [backend]
    secrets: [db]
    security_opt: [no-new-privileges:true]
    sysctls: {net.core.somaxconn: 1024}
    healthcheck: {test: [CMD, "true"]}
  db:
    image: postgres
    network_mode: service:web
    pid: service:web
    volumes_from: [web:ro]
volumes:
  data: {}
networks:
  backend: {}
secrets:
  db:
    file: SECRETS/app/db
`,
		"app.env": "A=1\n",
	})
	compose := filepath.Join(f.stacks, "app", "compose.yaml")
	content, _ := os.ReadFile(compose)
	if err := os.WriteFile(compose, []byte(strings.ReplaceAll(string(content), "SECRETS", f.secrets)), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := f.check(t, "app"); err != nil {
		t.Fatalf("an ordinary stack was refused: %v", err)
	}
}

func TestReadOnlyHostPathGrantRefusesWritableBinds(t *testing.T) {
	f := newFixture(t, everyGrantType)
	f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    volumes: [/srv/media:/media]\n"})
	if err := f.policy.SetGrants("app", Grants{HostPaths: []HostPathGrant{{Path: "/srv", ReadOnly: true}}}); err != nil {
		t.Fatal(err)
	}
	if !hasViolation(violationsOf(t, f.check(t, "app")), "volumes", KindHostPaths) {
		t.Fatal("a writable bind passed under a read-only grant")
	}
}

func TestDirectoryHoldingTheDockerSocketNeedsTheSocketGrant(t *testing.T) {
	f := newFixture(t, everyGrantType)
	f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    volumes: [/var/run:/host-run]\n"})
	if err := f.policy.SetGrants("app", Grants{HostPaths: []HostPathGrant{{Path: "/var/run"}}}); err != nil {
		t.Fatal(err)
	}
	if !hasViolation(violationsOf(t, f.check(t, "app")), "volumes", KindDockerSocket) {
		t.Fatal("binding the socket's directory passed without the docker socket grant")
	}
}

func TestLoadingRefusesReferencesOutsideTheStack(t *testing.T) {
	tests := map[string]map[string]string{
		"include of another stack":    {"compose.yaml": "include: [../other/compose.yaml]\nservices: {}\n"},
		"nested include escape":       {"compose.yaml": "include: [sub/inc.yaml]\nservices: {}\n", "sub/inc.yaml": "include: [../other/compose.yaml]\nservices: {}\n"},
		"remote include":              {"compose.yaml": "include: [\"https://example.invalid/compose.yaml\"]\nservices: {}\n"},
		"extends of another stack":    {"compose.yaml": "services:\n  web:\n    extends: {file: ../other/compose.yaml, service: web}\n"},
		"git include":                 {"compose.yaml": "include: [\"git@example.invalid:x/y.git\"]\nservices: {}\n"},
		"include of an absolute path": {"compose.yaml": "include: [STACKS/other/compose.yaml]\nservices: {}\n"},
	}
	for name, files := range tests {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, everyGrantType)
			f.writeStack(t, "other", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n"})
			for file, content := range files {
				files[file] = strings.ReplaceAll(content, "STACKS", f.stacks)
			}
			f.writeStack(t, "app", files)
			err := f.check(t, "app")
			var violations *ViolationsError
			if !errors.Is(err, docker.ErrComposePolicy) || errors.As(err, &violations) {
				t.Fatalf("expected the loader to refuse the reference, got %v", err)
			}
		})
	}
}

func TestSymlinksCannotLeadOutOfTheStack(t *testing.T) {
	f := newFixture(t, everyGrantType)
	f.writeStack(t, "other", map[string]string{"compose.yaml": "services: {}\n", ".env": "TOKEN=other\n"})
	stack := f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    volumes: [./link/sub:/data]\n"})
	if err := os.Symlink(filepath.Join(f.stacks, "other"), filepath.Join(stack, "link")); err != nil {
		t.Fatal(err)
	}
	if !hasViolation(violationsOf(t, f.check(t, "app")), "volumes", "") {
		t.Fatal("a bind through a symlink into another stack passed")
	}

	if err := os.Symlink(filepath.Join(f.stacks, "other", ".env"), filepath.Join(stack, ".env")); err != nil {
		t.Fatal(err)
	}
	if err := f.check(t, "app"); !errors.Is(err, docker.ErrComposePolicy) || !strings.Contains(err.Error(), ".env") {
		t.Fatalf("a .env linked to another stack was read: %v", err)
	}
}

func TestInterpolationNeverReadsTheAgentEnvironment(t *testing.T) {
	t.Setenv("HOST_ROOT", "/etc")
	f := newFixture(t, everyGrantType)
	f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    volumes: [\"${HOST_ROOT:-./data}:/data\"]\n"})
	if err := f.check(t, "app"); err != nil {
		t.Fatalf("the agent's environment reached interpolation: %v", err)
	}

	f.writeStack(t, "app", map[string]string{".env": "HOST_ROOT=/etc\n"})
	if !hasViolation(violationsOf(t, f.check(t, "app")), "volumes", KindHostPaths) {
		t.Fatal("the stack's .env did not reach interpolation")
	}
}

func TestServicesBehindProfilesAreChecked(t *testing.T) {
	f := newFixture(t, everyGrantType)
	f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n  debug:\n    image: busybox\n    profiles: [debug]\n    privileged: true\n"})
	if !hasViolation(violationsOf(t, f.check(t, "app")), "privileged", KindPrivileged) {
		t.Fatal("a service behind a profile escaped the check")
	}
}

func TestTheAgentStackIsExempt(t *testing.T) {
	f := newFixture(t, everyGrantType)
	f.writeStack(t, "berth-agent", map[string]string{"compose.yaml": "services:\n  agent:\n    image: busybox\n    volumes: [/var/run/docker.sock:/var/run/docker.sock]\n"})
	if err := f.check(t, "berth-agent"); err != nil {
		t.Fatalf("the agent's own stack was refused: %v", err)
	}
}

func TestCeilingLimitsWhatCanBeGrantedAndApplied(t *testing.T) {
	f := newFixture(t, "networks")
	f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n    privileged: true\n"})
	if err := f.policy.SetGrants("app", Grants{Privileged: true}); !errors.Is(err, ErrInvalidGrants) {
		t.Fatalf("a grant type outside the ceiling was accepted: %v", err)
	}
	if err := f.policy.SetGrants("app", Grants{ContainerNames: []string{"proxy"}}); !errors.Is(err, ErrInvalidGrants) {
		t.Fatalf("a container name grant outside the ceiling was accepted: %v", err)
	}
	if err := f.policy.SetGrants("app", Grants{ExternalLinks: []string{"db"}}); !errors.Is(err, ErrInvalidGrants) {
		t.Fatalf("an external link grant outside the ceiling was accepted: %v", err)
	}

	open := newFixture(t, everyGrantType)
	if err := open.policy.SetGrants("app", Grants{Privileged: true}); err != nil {
		t.Fatal(err)
	}
	f.grants = open.grants
	f.policy.store.dir = open.grants
	if !hasViolation(violationsOf(t, f.check(t, "app")), "privileged", KindPrivileged) {
		t.Fatal("a stored grant outside the ceiling was applied")
	}
}

func TestGrantValidation(t *testing.T) {
	f := newFixture(t, everyGrantType)
	invalid := map[string]Grants{
		"relative host path":          {HostPaths: []HostPathGrant{{Path: "srv"}}},
		"root":                        {HostPaths: []HostPathGrant{{Path: "/"}}},
		"uncleaned path":              {HostPaths: []HostPathGrant{{Path: "/srv/../etc"}}},
		"the stack location":          {HostPaths: []HostPathGrant{{Path: f.stacks}}},
		"a parent of the secrets":     {HostPaths: []HostPathGrant{{Path: filepath.Dir(f.secrets)}}},
		"inside the backup location":  {HostPaths: []HostPathGrant{{Path: filepath.Join(f.backups, "x")}}},
		"every capability":            {Capabilities: []string{"ALL"}},
		"device outside /dev":         {Devices: []string{"/etc/passwd"}},
		"unknown namespace":           {HostNamespaces: []string{"mount"}},
		"unknown build feature":       {Build: []string{"cache"}},
		"network name with a slash":   {Networks: []string{"a/b"}},
		"container ID as a link":      {ExternalLinks: []string{"8a6f43d5208b9d457f8400a84f9396ec7eca6737127054af1d6b3885a5f778d9"}},
		"container ID as a name":      {ContainerNames: []string{"8a6f43d5208b9d457f8400a84f9396ec7eca6737127054af1d6b3885a5f778d9"}},
		"container name with a slash": {ContainerNames: []string{"a/b"}},
	}
	for name, grants := range invalid {
		if err := f.policy.SetGrants("app", grants); !errors.Is(err, ErrInvalidGrants) {
			t.Errorf("%s: expected ErrInvalidGrants, got %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.grants, "app.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an invalid grant document was stored: %v", err)
	}
}

func TestUnreadableGrantsRefuseTheStack(t *testing.T) {
	for name, content := range map[string]string{
		"corrupt":       "{not json",
		"unknown field": `{"everything": true}`,
		"invalid entry": `{"host_paths": [{"path": "/"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, everyGrantType)
			f.writeStack(t, "app", map[string]string{"compose.yaml": "services:\n  web:\n    image: busybox\n"})
			if err := os.MkdirAll(f.grants, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.grants, "app.json"), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := f.check(t, "app"); !errors.Is(err, docker.ErrComposePolicy) {
				t.Fatalf("expected the stack to be refused, got %v", err)
			}
		})
	}
}

func TestGrantsAreStoredPrivately(t *testing.T) {
	f := newFixture(t, everyGrantType)
	if err := f.policy.SetGrants("app", Grants{Networks: []string{"proxy"}}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(f.grants, "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("grants file mode %v", info.Mode().Perm())
	}
	stored, err := f.policy.storedGrants("app")
	if err != nil || len(stored.Networks) != 1 || stored.Networks[0] != "proxy" {
		t.Fatalf("stored grants %+v, %v", stored, err)
	}
}

func TestParseCeiling(t *testing.T) {
	if _, err := ParseCeiling("networks,everything"); err == nil {
		t.Fatal("an unknown grant type was accepted")
	}
	none, err := ParseCeiling("none")
	if err != nil || len(none) != 0 {
		t.Fatalf("none: %v %v", none, err)
	}
}
