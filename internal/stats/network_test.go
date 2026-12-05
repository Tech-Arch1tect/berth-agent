package stats

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

type fakeContainer struct {
	id, name, service, networkMode, startedAt, stopped string
	pid                                                int
}

func (c fakeContainer) state() string {
	if c.stopped != "" {
		return c.stopped
	}
	return "running"
}

type fakeContainers []fakeContainer

func (f fakeContainers) ContainerList(context.Context, map[string][]string) ([]container.Summary, error) {
	summaries := make([]container.Summary, 0, len(f))
	for _, c := range f {
		summaries = append(summaries, container.Summary{
			ID:     c.id,
			Names:  []string{"/" + c.name},
			State:  c.state(),
			Labels: map[string]string{docker.LabelComposeService: c.service},
		})
	}
	return summaries, nil
}

func (f fakeContainers) ContainerInspect(_ context.Context, id string) (container.InspectResponse, error) {
	for _, c := range f {
		if c.id == id {
			return container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{
				State:      &container.State{Pid: c.pid, StartedAt: c.startedAt},
				HostConfig: &container.HostConfig{NetworkMode: container.NetworkMode(c.networkMode)},
			}}, nil
		}
	}
	return container.InspectResponse{}, fmt.Errorf("no such container %s", id)
}

type statsFixture struct {
	service *Service
	proc    string
	cgroup  string
}

func newStatsFixture(t *testing.T, containers fakeContainers) *statsFixture {
	t.Helper()
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	cgroup, proc := t.TempDir(), t.TempDir()
	for _, c := range containers {
		scope := filepath.Join(cgroup, "system.slice", "docker-"+c.id+".scope")
		writeFile(t, filepath.Join(scope, "cgroup.procs"), "0\n0\n")
		writeFile(t, filepath.Join(scope, "memory.current"), "1000\n")
	}
	return &statsFixture{
		service: &Service{
			containers: containers,
			cgroupRoot: cgroup,
			procRoot:   proc,
			logger:     logger,
			cache:      make(map[string]cacheEntry),
			previous:   make(map[string]stackSample),
			inflight:   make(map[string]*collection),
		},
		proc:   proc,
		cgroup: cgroup,
	}
}

func (f *statsFixture) cgroupFile(id, name string) string {
	return filepath.Join(f.cgroup, "system.slice", "docker-"+id+".scope", name)
}

func (f *statsFixture) netDev(t *testing.T, pid int, interfaces map[string][2]uint64) {
	t.Helper()
	content := "Inter-|   Receive                                                |  Transmit\n" +
		" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n"
	for name, counters := range interfaces {
		content += fmt.Sprintf("%6s: %d 10 0 0 0 0 0 0 %d 20 0 0 0 0 0 0\n", name, counters[0], counters[1])
	}
	writeFile(t, filepath.Join(f.proc, strconv.Itoa(pid), "net", "dev"), content)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func byName(t *testing.T, stats *StackStats, name string) ContainerStats {
	t.Helper()
	for _, c := range stats.Containers {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("container %s missing from %+v", name, stats.Containers)
	return ContainerStats{}
}

func TestNetworkCountersComeFromTheContainerProcess(t *testing.T) {
	f := newStatsFixture(t, fakeContainers{
		{id: "web", name: "app-web-1", service: "web", pid: 4242},
		{id: "proxy", name: "app-proxy-1", service: "proxy", pid: 4343, networkMode: "host"},
	})
	f.netDev(t, 4242, map[string][2]uint64{"lo": {999999, 999999}, "eth0": {1000, 400}, "eth1": {500, 100}})
	f.netDev(t, 4343, map[string][2]uint64{"eth0": {777777, 888888}})

	first, current, err := f.service.collect("app", stackSample{})
	if err != nil {
		t.Fatal(err)
	}
	web := byName(t, first, "app-web-1")
	if got := []uint64{value(web.NetworkRxBytes), value(web.NetworkTxBytes), value(web.NetworkRxPackets), value(web.NetworkTxPackets)}; got[0] != 1500 || got[1] != 500 || got[2] != 20 || got[3] != 40 {
		t.Fatalf("web counters rx, tx, rx packets, tx packets: %v", got)
	}
	if proxy := byName(t, first, "app-proxy-1"); proxy.NetworkRxBytes != nil || proxy.NetworkTxBytes != nil || proxy.NetworkRxBytesPerSecond != nil {
		t.Fatalf("a host-network container reported host traffic: %+v", proxy)
	}

	f.netDev(t, 4242, map[string][2]uint64{"lo": {0, 0}, "eth0": {3000, 400}, "eth1": {500, 100}})
	current.at = current.at.Add(-2 * time.Second)
	second, _, err := f.service.collect("app", current)
	if err != nil {
		t.Fatal(err)
	}
	web = byName(t, second, "app-web-1")
	if web.NetworkRxBytesPerSecond == nil || web.NetworkTxBytesPerSecond == nil {
		t.Fatal("no network rates between two samples")
	}
	if rx := *web.NetworkRxBytesPerSecond; rx < 900 || rx > 1000 {
		t.Fatalf("receive rate %v, want about 1000 B/s", rx)
	}
	if *web.NetworkTxBytesPerSecond != 0 {
		t.Fatalf("transmit rate %v, want 0", *web.NetworkTxBytesPerSecond)
	}
}

func value(pointer *uint64) uint64 {
	if pointer == nil {
		return 1<<64 - 1
	}
	return *pointer
}
