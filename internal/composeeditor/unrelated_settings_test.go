package composeeditor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"gopkg.in/yaml.v3"
)

func editCompose(t *testing.T, original, body string) string {
	t.Helper()
	var received, changes ComposeChanges
	if err := json.Unmarshal([]byte(body), &received); err != nil {
		t.Fatal(err)
	}
	forwarded, err := json.Marshal(received)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(forwarded, &changes); err != nil {
		t.Fatal(err)
	}
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stacks := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stacks, "demo", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stacks, "demo", "compose.yml"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	_, modified, err := NewService(&config.Config{StackLocation: stacks}, logger).PreviewCompose(context.Background(), "demo", changes)
	if err != nil {
		t.Fatalf("edit refused: %v", err)
	}
	return modified
}

func decodeCompose(t *testing.T, content string) any {
	t.Helper()
	var decoded map[string]any
	if err := yaml.Unmarshal([]byte(content), &decoded); err != nil {
		t.Fatal(err)
	}
	for key := range decoded {
		if strings.HasPrefix(key, "x-") {
			delete(decoded, key)
		}
	}
	return decoded
}

func TestAnEditKeepsTheSettingsItDoesNotMention(t *testing.T) {
	service := func(section string) string {
		return "services:\n  app:\n    image: busybox\n" + section
	}
	app := func(change string) string {
		return `{"service_changes":{"app":` + change + `}}`
	}
	for _, test := range []struct {
		name, original, changes, want string
	}{
		{
			"network options",
			service("networks:\n  back:\n    internal: true\n    attachable: true\n    ipam:\n      options: {foo: bar}\n      config:\n        - subnet: 10.1.0.0/16\n          aux_addresses: {host: 10.1.0.5}\n"),
			`{"network_changes":{"back":{"ipam":{"config":[{"subnet":"10.1.0.0/16","gateway":"10.1.0.1"}]}},"front":{}}}`,
			service("networks:\n  back:\n    internal: true\n    attachable: true\n    ipam:\n      options: {foo: bar}\n      config:\n        - subnet: 10.1.0.0/16\n          gateway: 10.1.0.1\n          aux_addresses: {host: 10.1.0.5}\n  front:\n"),
		},
		{
			"network without the fields the request carries",
			service("networks:\n  back:\n    internal: true\n    driver: bridge\n"),
			`{"network_changes":{"back":{}}}`,
			service("networks:\n  back:\n    internal: true\n"),
		},
		{
			"plain volume",
			service("volumes:\n  data:\n  logs: {}\n"),
			`{"volume_changes":{"data":{},"logs":{},"cache":{"driver":"local"}}}`,
			service("volumes:\n  data:\n  logs: {}\n  cache:\n    driver: local\n"),
		},
		{
			"secret and config options",
			service("secrets:\n  token:\n    environment: TOKEN\n    x-note: keep\nconfigs:\n  site:\n    content: hello\n"),
			`{"secret_changes":{"token":{"environment":"OTHER"}},"config_changes":{"site":{"name":"renamed"}}}`,
			service("secrets:\n  token:\n    environment: OTHER\n    x-note: keep\nconfigs:\n  site:\n    content: hello\n    name: renamed\n"),
		},
		{
			"deploy",
			service("    deploy:\n      replicas: 1\n      endpoint_mode: dnsrr\n      labels: {tier: web}\n      resources:\n        limits: {memory: 1g, pids: 50}\n        reservations:\n          devices:\n            - driver: nvidia\n              count: 1\n              capabilities: [gpu]\n"),
			app(`{"deploy":{"replicas":3,"resources":{"limits":{"memory":"1g"},"reservations":{}}}}`),
			service("    deploy:\n      replicas: 3\n      endpoint_mode: dnsrr\n      labels: {tier: web}\n      resources:\n        limits: {memory: 1g, pids: 50}\n        reservations:\n          devices:\n            - driver: nvidia\n              count: 1\n              capabilities: [gpu]\n"),
		},
		{
			"deploy without resources in the request",
			service("    deploy:\n      resources:\n        limits: {cpus: '0.5'}\n        reservations:\n          devices:\n            - driver: nvidia\n              count: 1\n              capabilities: [gpu]\n"),
			app(`{"deploy":{"replicas":2}}`),
			service("    deploy:\n      replicas: 2\n      resources:\n        reservations:\n          devices:\n            - driver: nvidia\n              count: 1\n              capabilities: [gpu]\n"),
		},
		{
			"build",
			service("    build:\n      context: ./app\n      network: host\n      shm_size: 128mb\n      labels: {a: b}\n      args:\n        - FROM_HOST\n        - VERSION=1\n"),
			app(`{"build":{"context":"./app","target":"prod","args":{"FROM_HOST":"","VERSION":"1.10"}}}`),
			service("    build:\n      context: ./app\n      target: prod\n      network: host\n      shm_size: 128mb\n      labels: {a: b}\n      args:\n        FROM_HOST:\n        VERSION: '1.10'\n"),
		},
		{
			"build written as a path",
			service("    build: ./app\n"),
			app(`{"build":{"target":"prod"}}`),
			service("    build:\n      context: ./app\n      target: prod\n"),
		},
		{
			"dependency",
			service("    depends_on:\n      db:\n        condition: service_started\n        required: false\n        restart: true\n      cache:\n        condition: service_started\n  db:\n    image: busybox\n  cache:\n    image: busybox\n"),
			app(`{"depends_on":{"db":{"condition":"service_healthy","required":false,"restart":true}}}`),
			service("    depends_on:\n      db:\n        condition: service_healthy\n        required: false\n        restart: true\n  db:\n    image: busybox\n  cache:\n    image: busybox\n"),
		},
		{
			"ports",
			service("    ports:\n      - 9000\n      - 127.0.0.1::81\n      - 53:53/udp\n      - 443:443/tcp\n      - {name: web, target: 80, published: '8080', mode: host, app_protocol: http}\n      - {name: admin, target: 90, published: '9090', mode: host}\n"),
			app(`{"ports":[{"target":"9000","protocol":"tcp"},{"target":"81","host_ip":"127.0.0.1","protocol":"tcp"},{"target":"53","published":"53","protocol":"udp"},{"target":"443","published":"444","protocol":"tcp"},{"target":"80","published":"8080","protocol":"tcp"},{"target":"90","published":"9091","protocol":"tcp"},{"target":"70","published":"7070","protocol":"tcp"}]}`),
			service("    ports:\n      - 9000\n      - 127.0.0.1::81\n      - 53:53/udp\n      - 444:443\n      - {name: web, target: 80, published: '8080', mode: host, app_protocol: http}\n      - {name: admin, target: 90, published: '9091', mode: host}\n      - 7070:70\n"),
		},
		{
			"a removed port does not lend its options to a new one",
			service("    ports:\n      - {name: web, target: 80, published: '8080', mode: host}\n"),
			app(`{"ports":[{"target":"81","published":"8181"}]}`),
			service("    ports:\n      - 8181:81\n"),
		},
		{
			"mounts",
			service("    volumes:\n      - /anonymous\n      - ./conf:/conf:ro,z\n      - ${DIR:-./data}:/data:Z\n      - ./old:/old:z\n      - {type: tmpfs, target: /run, tmpfs: {size: 1000}}\n      - {type: bind, source: ./logs, target: /logs, bind: {create_host_path: false}}\n"),
			app(`{"volumes":[{"type":"bind","source":"/anonymous","target":""},{"type":"bind","source":"./conf","target":"/conf","read_only":true},{"type":"bind","source":"${DIR:-./data}","target":"/data"},{"type":"bind","source":"./old","target":"/new","read_only":true},{"type":"tmpfs","source":"","target":"/run"},{"type":"bind","source":"./logs","target":"/logs","read_only":true},{"type":"tmpfs","source":"","target":"/scratch"},{"type":"volume","source":"","target":"/spare"}]}`),
			service("    volumes:\n      - /anonymous\n      - ./conf:/conf:ro,z\n      - ${DIR:-./data}:/data:Z\n      - ./old:/new:z,ro\n      - {type: tmpfs, target: /run, tmpfs: {size: 1000}}\n      - {type: bind, source: ./logs, target: /logs, read_only: true, bind: {create_host_path: false}}\n      - {type: tmpfs, target: /scratch}\n      - /spare\n"),
		},
		{
			"service networks",
			service("    networks:\n      back:\n        aliases: [one]\n        priority: 5\n        mac_address: 02:42:ac:11:00:02\n      front:\nnetworks:\n  back:\n  front:\n  extra:\n"),
			app(`{"networks":{"back":{"aliases":["one","two"],"priority":5},"front":null,"extra":{}}}`),
			service("    networks:\n      back:\n        aliases: [one, two]\n        priority: 5\n        mac_address: 02:42:ac:11:00:02\n      front:\n      extra:\nnetworks:\n  back:\n  front:\n  extra:\n"),
		},
		{
			"service networks written as a list",
			service("    networks: [back]\nnetworks:\n  back:\n  front:\n"),
			app(`{"networks":{"back":null,"front":null}}`),
			service("    networks:\n      back:\n      front:\nnetworks:\n  back:\n  front:\n"),
		},
		{
			"service secrets",
			service("    secrets:\n      - source: token\n        target: /run/token\n        mode: 0400\nsecrets:\n  token: {environment: TOKEN}\n  other: {environment: OTHER}\n"),
			app(`{"secrets":["token","other"]}`),
			service("    secrets:\n      - source: token\n        target: /run/token\n        mode: 0400\n      - other\nsecrets:\n  token: {environment: TOKEN}\n  other: {environment: OTHER}\n"),
		},
		{
			"variables taken from the host, written as a list",
			service("    environment:\n      - TOKEN\n      - EMPTY=\n      - A=1\n"),
			app(`{"environment":{"TOKEN":"","EMPTY":"","A":"2"}}`),
			service("    environment:\n      TOKEN:\n      EMPTY: ''\n      A: '2'\n"),
		},
		{
			"variables written as a map",
			service("    environment:\n      TOKEN:\n      EMPTY: ''\n      NUMBER: 1.50\n      DAY: 2026-01-02\n"),
			app(`{"environment":{"TOKEN":"","EMPTY":"","NUMBER":"1.5","DAY":"2026-01-02T00:00:00Z","VERSION":"1.10","BLANK":""}}`),
			service("    environment:\n      TOKEN:\n      EMPTY: ''\n      NUMBER: 1.50\n      DAY: 2026-01-02\n      VERSION: '1.10'\n      BLANK: ''\n"),
		},
		{
			"healthcheck written as text",
			service("    healthcheck:\n      test: curl -f localhost\n      interval: 5s\n"),
			app(`{"healthcheck":{"test":["CMD-SHELL","curl -f localhost"],"interval":"10s","retries":3}}`),
			service("    healthcheck:\n      test: curl -f localhost\n      interval: 10s\n      retries: 3\n"),
		},
		{
			"cleared image and restart",
			service("    build: ./app\n    restart: always\n"),
			app(`{"image":"","restart":""}`),
			"services:\n  app:\n    build: ./app\n",
		},
		{
			"sections shared through anchors",
			"x-env: &env\n  A: '1'\n  B: '2'\nx-base: &base\n  image: busybox\n  deploy:\n    replicas: 1\n    endpoint_mode: dnsrr\nservices:\n  app:\n    <<: *base\n    environment:\n      <<: *env\n      C: '3'\n  other:\n    <<: *base\n    environment: *env\n",
			`{"service_changes":{"app":{"deploy":{"replicas":2},"environment":{"A":"9","B":null}},"other":{"environment":{"D":"4"}}}}`,
			"services:\n  app:\n    image: busybox\n    deploy:\n      replicas: 2\n      endpoint_mode: dnsrr\n    environment:\n      A: '9'\n      C: '3'\n  other:\n    image: busybox\n    deploy:\n      replicas: 1\n      endpoint_mode: dnsrr\n    environment:\n      A: '1'\n      B: '2'\n      D: '4'\n",
		},
		{
			"clearing a section inherited through an anchor",
			"x-base: &base\n  image: busybox\n  init: true\n  ports: ['80:80']\nservices:\n  app:\n    <<: *base\n",
			app(`{"ports":[],"init":false}`),
			"services:\n  app:\n    image: busybox\n    ports: []\n    init: false\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			modified := editCompose(t, test.original, test.changes)
			if !reflect.DeepEqual(decodeCompose(t, modified), decodeCompose(t, test.want)) {
				t.Fatalf("got:\n%s\nwant:\n%s", modified, test.want)
			}
		})
	}
}

func TestAnEditLeavesUntouchedLinesAsWritten(t *testing.T) {
	original := `services:
  app:
    image: busybox
    ports:
      # public site
      - "8080:80" # behind the proxy
      - target: 90
        published: "9090" # admin
        mode: host
    deploy:
      replicas: 1 # scaled by hand
      resources:
        limits:
          cpus: 0.50
`
	want := strings.NewReplacer(`"9090"`, `"9091"`, "replicas: 1", "replicas: 2").Replace(original)
	got := editCompose(t, original, `{"service_changes":{"app":{
		"ports":[{"target":"80","published":"8080","protocol":"tcp"},{"target":"90","published":"9091","protocol":"tcp"}],
		"deploy":{"replicas":2,"resources":{"limits":{"cpus":"0.5"}}}}}}`)
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestChangesToAServiceAddedInTheSameRequestAreApplied(t *testing.T) {
	for name, test := range map[string]struct{ original, changes string }{
		"new service": {
			"services:\n  app:\n    image: busybox\n",
			`{"add_services":{"new":{"image":"redis:7","environment":{"A":"1","B":"2"}}},"service_changes":{"new":{"image":"redis:8","init":true,"environment":{"A":null}},"app":{"depends_on":{"new":{"condition":"service_started"}}}}}`,
		},
		"replaces a deleted service": {
			"services:\n  app:\n    image: busybox\n  new:\n    image: old\n    privileged: true\n",
			`{"delete_services":["new"],"add_services":{"new":{"image":"redis:7","environment":{"A":"1","B":"2"}}},"service_changes":{"new":{"image":"redis:8","init":true,"environment":{"A":null}},"app":{"depends_on":{"new":{"condition":"service_started"}}}}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			want := "services:\n  app:\n    image: busybox\n    depends_on:\n      new:\n        condition: service_started\n  new:\n    image: redis:8\n    environment:\n      B: '2'\n    init: true\n"
			got := editCompose(t, test.original, test.changes)
			if !reflect.DeepEqual(decodeCompose(t, got), decodeCompose(t, want)) {
				t.Fatalf("got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestAServiceIsAddedToAnEmptyServicesSection(t *testing.T) {
	for _, original := range []string{"services:\n", "services: {}\n", "name: demo\n"} {
		got := editCompose(t, original, `{"add_services":{"new":{"image":"nginx"}}}`)
		if !strings.Contains(got, "services:\n  new:\n    image: nginx\n") {
			t.Fatalf("from %q got:\n%s", original, got)
		}
	}
}

func TestAddedServicesListTheirVariablesInAStableOrder(t *testing.T) {
	got := editCompose(t, "services:\n  app:\n    image: busybox\n", `{"add_services":{"new":{"image":"nginx","environment":{"C":"3","A":"1.10","B":""},"ports":[{"target":"80","published":"8080"}],"volumes":[{"type":"volume","source":"","target":"/data"}],"restart":"always"}}}`)
	want := "  new:\n    image: nginx\n    ports:\n      - 8080:80\n    environment:\n      A: \"1.10\"\n      B: \"\"\n      C: \"3\"\n    volumes:\n      - /data\n    restart: always\n"
	if !strings.HasSuffix(got, want) {
		t.Fatalf("got:\n%s\nwant it to end:\n%s", got, want)
	}
}
