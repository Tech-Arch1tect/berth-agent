package stats

import (
	"context"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
)

type countingContainers struct {
	fakeContainers
	lists int
}

func (c *countingContainers) ContainerList(ctx context.Context, filters map[string][]string) ([]container.Summary, error) {
	c.lists++
	return c.fakeContainers.ContainerList(ctx, filters)
}

func TestTheFirstReadingOfAStackCarriesRates(t *testing.T) {
	containers := &countingContainers{fakeContainers: fakeContainers{{id: "web", name: "app-web-1", service: "web", pid: 4242}}}
	f := newStatsFixture(t, containers.fakeContainers)
	f.service.containers = containers
	f.netDev(t, 4242, map[string][2]uint64{"eth0": {1000, 400}})
	writeFile(t, f.cgroupFile("web", "cpu.stat"), "usage_usec 1000000\nnr_periods 0\n")
	writeFile(t, f.cgroupFile("web", "io.stat"), "8:0 rbytes=0 wbytes=0 rios=0 wios=0\n")

	stats, err := f.service.cachedStats("app")
	if err != nil {
		t.Fatal(err)
	}
	if stats.SampleWindowSeconds < coldSampleGap.Seconds() {
		t.Fatalf("sample window %v, want at least %v s", stats.SampleWindowSeconds, coldSampleGap.Seconds())
	}
	web := byName(t, stats, "app-web-1")
	if web.CPUUsageCores == nil || web.NetworkRxBytesPerSecond == nil || web.NetworkTxBytesPerSecond == nil || web.BlockReadBytesPerSecond == nil {
		t.Fatalf("a first reading has no rates: %+v", web)
	}
	if containers.lists != 2 {
		t.Fatalf("a first reading sampled the stack %d times, want 2", containers.lists)
	}

	time.Sleep(cacheTTL)
	if _, err := f.service.cachedStats("app"); err != nil {
		t.Fatal(err)
	}
	if containers.lists != 3 {
		t.Fatalf("a reading after a recent one sampled %d times in total, want 3", containers.lists)
	}
}
