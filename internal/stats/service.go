package stats

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"github.com/tech-arch1tect/berth-agent/internal/validation"

	"github.com/docker/docker/api/types/container"
	"go.uber.org/zap"
)

const (
	cacheTTL        = 900 * time.Millisecond
	maxSampleWindow = 30 * time.Second
	sampleRetention = 5 * time.Minute
	collectTimeout  = 10 * time.Second
	coldSampleGap   = time.Second
)

type containerLister interface {
	ContainerList(ctx context.Context, filterLabels map[string][]string) ([]container.Summary, error)
	ContainerInspect(ctx context.Context, containerID string) (container.InspectResponse, error)
}

type Service struct {
	stackLocation string
	containers    containerLister
	cgroupRoot    string
	procRoot      string
	logger        *logging.Logger

	mu       sync.Mutex
	cache    map[string]cacheEntry
	previous map[string]stackSample
	inflight map[string]*collection
}

type cacheEntry struct {
	stats *StackStats
	at    time.Time
}

type collection struct {
	done  chan struct{}
	stats *StackStats
	err   error
}

type containerSample struct {
	name        string
	serviceName string
	state       string
	startedAt   *time.Time

	cpu     *cpuSample
	memory  *memorySample
	io      *ioSample
	network *networkSample
}

type cpuSample struct {
	usageUsec  uint64
	userUsec   uint64
	systemUsec uint64
	periods    uint64
	throttled  uint64
	limitCores *float64
}

type memorySample struct {
	current      uint64
	anon         uint64
	file         uint64
	inactiveFile uint64
	swap         uint64
	pageFaults   uint64
	majorFaults  uint64
	peak         *uint64
	limit        *uint64
	oomKills     *uint64
	limitHits    *uint64
}

type ioSample struct {
	readBytes  uint64
	writeBytes uint64
	readOps    uint64
	writeOps   uint64
}

type networkSample struct {
	rxBytes   uint64
	txBytes   uint64
	rxPackets uint64
	txPackets uint64
}

type stackSample struct {
	at         time.Time
	containers map[string]containerSample
}

func NewService(cfg *config.Config, dockerClient *docker.Client, logger *logging.Logger) *Service {
	service := &Service{
		stackLocation: cfg.StackLocation,
		containers:    dockerClient,
		cgroupRoot:    "/sys/fs/cgroup",
		procRoot:      "/proc",
		logger:        logger.With(zap.String("component", "stats")),
		cache:         make(map[string]cacheEntry),
		previous:      make(map[string]stackSample),
		inflight:      make(map[string]*collection),
	}

	logger.Info("stats service initialized",
		zap.String("stack_location", cfg.StackLocation),
		zap.String("cgroup_root", service.cgroupRoot),
	)

	return service
}

func (s *Service) GetStackStats(name string) (*StackStats, error) {
	stackPath, err := validation.SanitizeStackPath(s.stackLocation, name)
	if err != nil {
		s.logger.Error("invalid stack name", zap.String("stack", name), zap.Error(err))
		return nil, fmt.Errorf("invalid stack name '%s': %w", name, err)
	}

	if _, err := os.Stat(stackPath); os.IsNotExist(err) {
		return nil, fmt.Errorf("stack '%s' not found", name)
	}

	return s.cachedStats(name)
}

func (s *Service) cachedStats(name string) (*StackStats, error) {
	s.mu.Lock()
	if entry, ok := s.cache[name]; ok && time.Since(entry.at) < cacheTTL {
		s.mu.Unlock()
		return entry.stats, nil
	}

	if inflight, ok := s.inflight[name]; ok {
		s.mu.Unlock()
		<-inflight.done
		return inflight.stats, inflight.err
	}

	inflight := &collection{done: make(chan struct{})}
	s.inflight[name] = inflight
	previous := s.previous[name]
	s.mu.Unlock()

	stats, current, err := s.collect(name, previous)

	s.mu.Lock()
	delete(s.inflight, name)
	if err == nil {
		s.cache[name] = cacheEntry{stats: stats, at: current.at}
		s.previous[name] = current
	}
	s.prune()
	s.mu.Unlock()

	inflight.stats, inflight.err = stats, err
	close(inflight.done)

	return stats, err
}

func (s *Service) prune() {
	cutoff := time.Now().Add(-sampleRetention)
	for name, entry := range s.cache {
		if entry.at.Before(cutoff) {
			delete(s.cache, name)
		}
	}
	for name, sample := range s.previous {
		if sample.at.Before(cutoff) {
			delete(s.previous, name)
		}
	}
}

func (s *Service) collect(name string, previous stackSample) (*StackStats, stackSample, error) {
	ctx, cancel := context.WithTimeout(context.Background(), collectTimeout)
	defer cancel()

	if previous.at.IsZero() || time.Since(previous.at) > maxSampleWindow {
		first, err := s.sampleStack(ctx, name)
		if err != nil {
			return nil, stackSample{}, err
		}
		select {
		case <-time.After(coldSampleGap):
		case <-ctx.Done():
			return nil, stackSample{}, fmt.Errorf("stats collection for stack '%s' timed out", name)
		}
		previous = first
	}

	current, err := s.sampleStack(ctx, name)
	if err != nil {
		return nil, stackSample{}, err
	}

	return s.buildStats(name, current, previous, s.hostStats()), current, nil
}

func (s *Service) sampleStack(ctx context.Context, name string) (stackSample, error) {
	summaries, err := s.containers.ContainerList(ctx, map[string][]string{
		"label": {fmt.Sprintf("%s=%s", docker.LabelComposeProject, name)},
	})
	if err != nil {
		return stackSample{}, fmt.Errorf("failed to list containers for stack '%s': %w", name, err)
	}

	stack := stackSample{at: time.Now(), containers: make(map[string]containerSample, len(summaries))}

	for _, summary := range summaries {
		serviceName := summary.Labels[docker.LabelComposeService]
		if serviceName == "" {
			continue
		}

		sample := containerSample{
			name:        containerName(summary.Names),
			serviceName: serviceName,
			state:       summary.State,
		}

		if summary.State == "running" {
			s.sampleRunning(ctx, &sample, summary.ID)
		}

		stack.containers[summary.ID] = sample
	}

	return stack, nil
}

func containerName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return strings.TrimPrefix(names[0], "/")
}

func (s *Service) sampleRunning(ctx context.Context, sample *containerSample, containerID string) {
	info, err := s.containers.ContainerInspect(ctx, containerID)
	if err != nil || info.ContainerJSONBase == nil || info.State == nil {
		s.logger.Debug("container inspect unavailable", zap.String("container", sample.name), zap.Error(err))
	} else {
		if startedAt, err := time.Parse(time.RFC3339Nano, info.State.StartedAt); err == nil && !startedAt.IsZero() {
			sample.startedAt = &startedAt
		}
		hostNetwork := info.HostConfig != nil && info.HostConfig.NetworkMode.IsHost()
		if info.State.Pid > 0 && !hostNetwork {
			sample.network = s.sampleNetwork(sample.name, info.State.Pid)
		}
	}

	path := s.containerCgroupPath(containerID)
	if _, err := os.Stat(path); err != nil {
		s.logger.Debug("cgroup unavailable",
			zap.String("container", sample.name),
			zap.String("path", path),
			zap.Error(err),
		)
		return
	}

	sample.cpu = s.sampleCPU(path)
	sample.memory = s.sampleMemory(path)
	sample.io = s.sampleIO(path)
}

func (s *Service) sampleCPU(path string) *cpuSample {
	cpu, ok := s.parseKeyedFile(filepath.Join(path, "cpu.stat"))
	if !ok {
		return nil
	}
	return &cpuSample{
		usageUsec:  cpu["usage_usec"],
		userUsec:   cpu["user_usec"],
		systemUsec: cpu["system_usec"],
		periods:    cpu["nr_periods"],
		throttled:  cpu["nr_throttled"],
		limitCores: s.readCPULimit(filepath.Join(path, "cpu.max")),
	}
}

func (s *Service) sampleMemory(path string) *memorySample {
	current, ok := s.readUint(filepath.Join(path, "memory.current"))
	if !ok {
		return nil
	}
	memory, ok := s.parseKeyedFile(filepath.Join(path, "memory.stat"))
	if !ok {
		return nil
	}
	sample := &memorySample{
		current:      current,
		anon:         memory["anon"],
		file:         memory["file"],
		inactiveFile: memory["inactive_file"],
		swap:         memory["swap"],
		pageFaults:   memory["pgfault"],
		majorFaults:  memory["pgmajfault"],
		limit:        s.readMemoryLimit(filepath.Join(path, "memory.max")),
	}
	if peak, ok := s.readUint(filepath.Join(path, "memory.peak")); ok {
		sample.peak = &peak
	}
	if events, ok := s.parseKeyedFile(filepath.Join(path, "memory.events")); ok {
		oomKills, limitHits := events["oom_kill"], events["max"]
		sample.oomKills, sample.limitHits = &oomKills, &limitHits
	}
	return sample
}

func (s *Service) sampleIO(path string) *ioSample {
	io, ok := s.parseIOStat(filepath.Join(path, "io.stat"))
	if !ok {
		return nil
	}
	return &ioSample{
		readBytes:  io["rbytes"],
		writeBytes: io["wbytes"],
		readOps:    io["rios"],
		writeOps:   io["wios"],
	}
}

func (s *Service) containerCgroupPath(containerID string) string {
	scope := filepath.Join(s.cgroupRoot, "system.slice", fmt.Sprintf("docker-%s.scope", containerID))
	if _, err := os.Stat(scope); err == nil {
		return scope
	}
	return filepath.Join(s.cgroupRoot, "docker", containerID)
}

func (s *Service) sampleNetwork(name string, pid int) *networkSample {
	data, err := os.ReadFile(filepath.Join(s.procRoot, strconv.Itoa(pid), "net", "dev"))
	if err != nil {
		s.logger.Debug("network stats unavailable",
			zap.String("container", name),
			zap.Int("pid", pid),
			zap.Error(err),
		)
		return nil
	}

	network := &networkSample{}
	for line := range strings.SplitSeq(string(data), "\n") {
		name, values, found := strings.Cut(line, ":")
		if !found {
			continue
		}

		if strings.TrimSpace(name) == "lo" {
			continue
		}

		fields := strings.Fields(values)
		if len(fields) < 10 {
			continue
		}

		network.rxBytes += parseUint(fields[0])
		network.rxPackets += parseUint(fields[1])
		network.txBytes += parseUint(fields[8])
		network.txPackets += parseUint(fields[9])
	}
	return network
}

func (s *Service) buildStats(name string, current, previous stackSample, host HostStats) *StackStats {
	window := current.at.Sub(previous.at).Seconds()

	stats := &StackStats{
		StackName:           name,
		CollectedAt:         current.at,
		SampleWindowSeconds: window,
		Host:                host,
		Containers:          make([]ContainerStats, 0, len(current.containers)),
	}

	for id, sample := range current.containers {
		entry := ContainerStats{
			Name:        sample.name,
			ServiceName: sample.serviceName,
			State:       sample.state,
			StartedAt:   sample.startedAt,
		}
		prior := previous.containers[id]

		if cpu := sample.cpu; cpu != nil {
			entry.CPULimitCores = cpu.limitCores
			entry.CPUUserSeconds = seconds(cpu.userUsec)
			entry.CPUSystemSeconds = seconds(cpu.systemUsec)
			if prior.cpu != nil {
				applyCPURates(&entry, cpu, prior.cpu, window, host)
			}
		}

		if memory := sample.memory; memory != nil {
			workingSet := saturatingSub(memory.current, memory.inactiveFile)
			entry.MemoryWorkingSetBytes = &workingSet
			entry.MemoryCurrentBytes = &memory.current
			entry.MemoryAnonBytes = &memory.anon
			entry.MemoryFileBytes = &memory.file
			entry.MemoryInactiveFileBytes = &memory.inactiveFile
			entry.MemorySwapBytes = &memory.swap
			entry.MemoryPeakBytes = memory.peak
			entry.MemoryLimitBytes = memory.limit
			entry.OOMKills = memory.oomKills
			entry.MemoryLimitHits = memory.limitHits
			entry.PageFaults = &memory.pageFaults
			entry.PageMajorFaults = &memory.majorFaults
			if memory.limit != nil {
				entry.MemoryPercentOfLimit = ratio(workingSet, *memory.limit)
			}
			if host.MemoryTotalBytes != nil {
				entry.MemoryPercentOfHost = ratio(workingSet, *host.MemoryTotalBytes)
			}
		}

		if network := sample.network; network != nil {
			entry.NetworkRxBytes = &network.rxBytes
			entry.NetworkTxBytes = &network.txBytes
			entry.NetworkRxPackets = &network.rxPackets
			entry.NetworkTxPackets = &network.txPackets
			if prior.network != nil {
				entry.NetworkRxBytesPerSecond = rate(network.rxBytes, prior.network.rxBytes, window)
				entry.NetworkTxBytesPerSecond = rate(network.txBytes, prior.network.txBytes, window)
			}
		}

		if io := sample.io; io != nil {
			entry.BlockReadBytes = &io.readBytes
			entry.BlockWriteBytes = &io.writeBytes
			entry.BlockReadOps = &io.readOps
			entry.BlockWriteOps = &io.writeOps
			if prior.io != nil {
				entry.BlockReadBytesPerSecond = rate(io.readBytes, prior.io.readBytes, window)
				entry.BlockWriteBytesPerSecond = rate(io.writeBytes, prior.io.writeBytes, window)
			}
		}

		stats.Containers = append(stats.Containers, entry)
	}

	sort.Slice(stats.Containers, func(i, j int) bool {
		return stats.Containers[i].Name < stats.Containers[j].Name
	})

	return stats
}

func applyCPURates(entry *ContainerStats, cpu, prior *cpuSample, window float64, host HostStats) {
	usage := rate(cpu.usageUsec, prior.usageUsec, window)
	if usage == nil {
		return
	}

	cores := *usage / 1_000_000
	entry.CPUUsageCores = &cores

	if cpu.limitCores != nil {
		percent := cores / *cpu.limitCores * 100
		entry.CPUPercentOfLimit = &percent
	}

	if host.CPUCores != nil && *host.CPUCores > 0 {
		percent := cores / float64(*host.CPUCores) * 100
		entry.CPUPercentOfHost = &percent
	}

	if periods := saturatingSub(cpu.periods, prior.periods); periods > 0 {
		entry.CPUThrottledPercent = ratio(saturatingSub(cpu.throttled, prior.throttled), periods)
	}
}

func seconds(usec uint64) *float64 {
	value := float64(usec) / 1_000_000
	return &value
}

func rate(current, prior uint64, window float64) *float64 {
	if current < prior || window <= 0 {
		return nil
	}

	value := float64(current-prior) / window
	return &value
}

func ratio(part, whole uint64) *float64 {
	if whole == 0 {
		return nil
	}

	value := float64(part) / float64(whole) * 100
	return &value
}

func saturatingSub(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

func (s *Service) hostStats() HostStats {
	host := HostStats{CPUCores: s.hostCPUCores()}

	memory := s.parseMeminfo()
	if total, ok := memory["MemTotal"]; ok {
		bytes := total * 1024
		host.MemoryTotalBytes = &bytes
	}
	if available, ok := memory["MemAvailable"]; ok {
		bytes := available * 1024
		host.MemoryAvailableBytes = &bytes
	}

	host.Load1, host.Load5, host.Load15 = s.parseLoadAverage()
	return host
}

func (s *Service) parseMeminfo() map[string]uint64 {
	values := make(map[string]uint64, 2)

	data, err := os.ReadFile(filepath.Join(s.procRoot, "meminfo"))
	if err != nil {
		s.logger.Debug("host memory unavailable", zap.Error(err))
		return values
	}

	for line := range strings.SplitSeq(string(data), "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}

		if key != "MemTotal" && key != "MemAvailable" {
			continue
		}

		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}

		if parsed, err := strconv.ParseUint(fields[0], 10, 64); err == nil {
			values[key] = parsed
		}
	}

	return values
}

func (s *Service) parseLoadAverage() (*float64, *float64, *float64) {
	data, err := os.ReadFile(filepath.Join(s.procRoot, "loadavg"))
	if err != nil {
		s.logger.Debug("host load average unavailable", zap.Error(err))
		return nil, nil, nil
	}

	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		return nil, nil, nil
	}

	loads := make([]*float64, 3)
	for i := range loads {
		if value, err := strconv.ParseFloat(fields[i], 64); err == nil {
			loads[i] = &value
		}
	}

	return loads[0], loads[1], loads[2]
}

func (s *Service) hostCPUCores() *int {
	data, err := os.ReadFile(filepath.Join(s.procRoot, "stat"))
	if err != nil {
		s.logger.Debug("host cpu count unavailable", zap.Error(err))
		return nil
	}

	cores := 0
	for line := range strings.SplitSeq(string(data), "\n") {
		field, _, _ := strings.Cut(line, " ")
		if len(field) > 3 && strings.HasPrefix(field, "cpu") && field[3] >= '0' && field[3] <= '9' {
			cores++
		}
	}

	return &cores
}

func (s *Service) parseKeyedFile(path string) (map[string]uint64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}

	values := make(map[string]uint64)
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}

		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}

		values[fields[0]] = value
	}

	return values, true
}

func (s *Service) parseIOStat(path string) (map[string]uint64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}

	values := make(map[string]uint64)
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}

		for _, field := range fields[1:] {
			key, value, found := strings.Cut(field, "=")
			if !found {
				continue
			}

			parsed, err := strconv.ParseUint(value, 10, 64)
			if err != nil {
				continue
			}

			values[key] += parsed
		}
	}

	return values, true
}

func (s *Service) readUint(path string) (uint64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}

	value, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func (s *Service) readMemoryLimit(path string) *uint64 {
	limit, ok := s.readUint(path)
	if !ok {
		return nil
	}
	return &limit
}

func (s *Service) readCPULimit(path string) *float64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}

	quota, period, found := strings.Cut(strings.TrimSpace(string(data)), " ")
	if !found || quota == "max" {
		return nil
	}

	quotaUsec := parseUint(quota)
	periodUsec := parseUint(period)
	if quotaUsec == 0 || periodUsec == 0 {
		return nil
	}

	cores := float64(quotaUsec) / float64(periodUsec)
	return &cores
}

func parseUint(value string) uint64 {
	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0
	}

	return parsed
}
