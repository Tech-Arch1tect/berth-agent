package stats

import "time"

type ContainerStats struct {
	Name        string     `json:"name"`
	ServiceName string     `json:"service_name"`
	State       string     `json:"state"`
	StartedAt   *time.Time `json:"started_at"`

	CPUUsageCores       *float64 `json:"cpu_usage_cores"`
	CPULimitCores       *float64 `json:"cpu_limit_cores"`
	CPUPercentOfLimit   *float64 `json:"cpu_percent_of_limit"`
	CPUPercentOfHost    *float64 `json:"cpu_percent_of_host"`
	CPUThrottledPercent *float64 `json:"cpu_throttled_percent"`
	CPUUserSeconds      *float64 `json:"cpu_user_seconds"`
	CPUSystemSeconds    *float64 `json:"cpu_system_seconds"`

	MemoryWorkingSetBytes   *uint64  `json:"memory_working_set_bytes"`
	MemoryCurrentBytes      *uint64  `json:"memory_current_bytes"`
	MemoryAnonBytes         *uint64  `json:"memory_anon_bytes"`
	MemoryFileBytes         *uint64  `json:"memory_file_bytes"`
	MemoryInactiveFileBytes *uint64  `json:"memory_inactive_file_bytes"`
	MemorySwapBytes         *uint64  `json:"memory_swap_bytes"`
	MemoryPeakBytes         *uint64  `json:"memory_peak_bytes"`
	MemoryLimitBytes        *uint64  `json:"memory_limit_bytes"`
	MemoryPercentOfLimit    *float64 `json:"memory_percent_of_limit"`
	MemoryPercentOfHost     *float64 `json:"memory_percent_of_host"`
	OOMKills                *uint64  `json:"oom_kills"`
	MemoryLimitHits         *uint64  `json:"memory_limit_hits"`
	PageFaults              *uint64  `json:"page_faults"`
	PageMajorFaults         *uint64  `json:"page_major_faults"`

	NetworkRxBytes          *uint64  `json:"network_rx_bytes"`
	NetworkTxBytes          *uint64  `json:"network_tx_bytes"`
	NetworkRxPackets        *uint64  `json:"network_rx_packets"`
	NetworkTxPackets        *uint64  `json:"network_tx_packets"`
	NetworkRxBytesPerSecond *float64 `json:"network_rx_bytes_per_second"`
	NetworkTxBytesPerSecond *float64 `json:"network_tx_bytes_per_second"`

	BlockReadBytes           *uint64  `json:"block_read_bytes"`
	BlockWriteBytes          *uint64  `json:"block_write_bytes"`
	BlockReadOps             *uint64  `json:"block_read_ops"`
	BlockWriteOps            *uint64  `json:"block_write_ops"`
	BlockReadBytesPerSecond  *float64 `json:"block_read_bytes_per_second"`
	BlockWriteBytesPerSecond *float64 `json:"block_write_bytes_per_second"`
}

type HostStats struct {
	MemoryTotalBytes     *uint64  `json:"memory_total_bytes"`
	MemoryAvailableBytes *uint64  `json:"memory_available_bytes"`
	CPUCores             *int     `json:"cpu_cores"`
	Load1                *float64 `json:"load_1"`
	Load5                *float64 `json:"load_5"`
	Load15               *float64 `json:"load_15"`
}

type StackStats struct {
	StackName           string           `json:"stack_name"`
	CollectedAt         time.Time        `json:"collected_at"`
	SampleWindowSeconds float64          `json:"sample_window_seconds"`
	Host                HostStats        `json:"host"`
	Containers          []ContainerStats `json:"containers"`
}
