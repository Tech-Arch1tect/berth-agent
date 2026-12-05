package stats

import (
	"testing"
	"time"
)

func TestStatsDistinguishMeasuredZeroFromNoValue(t *testing.T) {
	f := newStatsFixture(t, fakeContainers{
		{id: "limited", name: "app-limited-1", service: "limited", pid: 100, startedAt: "2026-12-05T10:00:00.5Z"},
		{id: "open", name: "app-open-1", service: "open", pid: 200},
		{id: "stopped", name: "app-stopped-1", service: "stopped", stopped: "exited", startedAt: "2026-12-05T09:00:00Z"},
	})
	for _, id := range []string{"limited", "open"} {
		writeFile(t, f.cgroupFile(id, "cpu.stat"), "usage_usec 4000000\nuser_usec 2500000\nsystem_usec 1500000\nnr_periods 10\nnr_throttled 0\n")
		writeFile(t, f.cgroupFile(id, "memory.stat"), "anon 600\nfile 400\ninactive_file 250\n")
		writeFile(t, f.cgroupFile(id, "memory.events"), "oom_kill 0\nmax 0\n")
	}
	writeFile(t, f.cgroupFile("limited", "cpu.max"), "50000 100000\n")
	writeFile(t, f.cgroupFile("limited", "memory.max"), "3000\n")
	writeFile(t, f.cgroupFile("limited", "io.stat"), "8:0 rbytes=0 wbytes=0 rios=0 wios=0\n")
	writeFile(t, f.cgroupFile("open", "cpu.max"), "max 100000\n")
	writeFile(t, f.cgroupFile("open", "memory.max"), "max\n")
	f.netDev(t, 100, map[string][2]uint64{"eth0": {0, 0}})
	writeFile(t, f.proc+"/meminfo", "MemTotal:       10 kB\nMemAvailable:    4 kB\n")

	stats, _, err := f.service.collect("app", stackSample{})
	if err != nil {
		t.Fatal(err)
	}

	limited := byName(t, stats, "app-limited-1")
	if limited.CPULimitCores == nil || *limited.CPULimitCores != 0.5 {
		t.Fatalf("cpu limit %v, want 0.5 cores", limited.CPULimitCores)
	}
	if limited.CPUPercentOfLimit == nil {
		t.Fatal("no CPU percent of a set limit")
	}
	if value(limited.MemoryLimitBytes) != 3000 || limited.MemoryPercentOfLimit == nil || *limited.MemoryPercentOfLimit != 25 {
		t.Fatalf("memory limit %v at %v%%, want 3000 at 25%%", limited.MemoryLimitBytes, limited.MemoryPercentOfLimit)
	}
	if limited.CPUUserSeconds == nil || *limited.CPUUserSeconds != 2.5 || limited.CPUSystemSeconds == nil || *limited.CPUSystemSeconds != 1.5 {
		t.Fatalf("cpu seconds user %v system %v, want 2.5 and 1.5", limited.CPUUserSeconds, limited.CPUSystemSeconds)
	}
	if want := time.Date(2026, 12, 5, 10, 0, 0, 500_000_000, time.UTC); limited.StartedAt == nil || !limited.StartedAt.Equal(want) {
		t.Fatalf("started at %v, want %v", limited.StartedAt, want)
	}
	if value(limited.NetworkRxBytes) != 0 || limited.NetworkRxBytesPerSecond == nil || *limited.NetworkRxBytesPerSecond != 0 {
		t.Fatalf("a measured zero network reading became %v / %v", limited.NetworkRxBytes, limited.NetworkRxBytesPerSecond)
	}
	if value(limited.BlockReadBytes) != 0 || value(limited.OOMKills) != 0 {
		t.Fatalf("measured zero block or OOM counters became %v / %v", limited.BlockReadBytes, limited.OOMKills)
	}
	if limited.MemoryPercentOfHost == nil || *limited.MemoryPercentOfHost != 750.0/10240*100 {
		t.Fatalf("memory percent of host %v", limited.MemoryPercentOfHost)
	}

	open := byName(t, stats, "app-open-1")
	if open.CPULimitCores != nil || open.CPUPercentOfLimit != nil || open.MemoryLimitBytes != nil || open.MemoryPercentOfLimit != nil {
		t.Fatalf("an unlimited container reported limits: %+v", open)
	}
	if open.CPUUsageCores == nil || open.MemoryWorkingSetBytes == nil {
		t.Fatalf("an unlimited container lost its usage: %+v", open)
	}
	if open.BlockReadBytes != nil || open.BlockReadBytesPerSecond != nil {
		t.Fatal("block counters reported without a readable io.stat")
	}
	if open.NetworkRxBytes != nil || open.NetworkRxBytesPerSecond != nil {
		t.Fatal("network counters reported without a readable net/dev")
	}
	if open.StartedAt != nil {
		t.Fatalf("a start time appeared without one from Docker: %v", open.StartedAt)
	}

	stopped := byName(t, stats, "app-stopped-1")
	if stopped.State != "exited" || stopped.StartedAt != nil || stopped.CPUUserSeconds != nil || stopped.MemoryWorkingSetBytes != nil || stopped.NetworkRxBytes != nil || stopped.BlockReadBytes != nil || stopped.OOMKills != nil {
		t.Fatalf("a stopped container reported measurements: %+v", stopped)
	}

	if value(stats.Host.MemoryTotalBytes) != 10240 || value(stats.Host.MemoryAvailableBytes) != 4096 {
		t.Fatalf("host memory %v / %v", stats.Host.MemoryTotalBytes, stats.Host.MemoryAvailableBytes)
	}
	if stats.Host.Load1 != nil || stats.Host.CPUCores != nil {
		t.Fatalf("host figures without their source files: load %v cores %v", stats.Host.Load1, stats.Host.CPUCores)
	}
	if stats.SampleWindowSeconds < coldSampleGap.Seconds() {
		t.Fatalf("sample window %v", stats.SampleWindowSeconds)
	}
}
