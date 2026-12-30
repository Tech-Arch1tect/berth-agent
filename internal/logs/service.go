package logs

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
)

type Service struct {
	commandExec *docker.CommandExecutor
	logger      *logging.Logger
}

func NewService(commandExec *docker.CommandExecutor, logger *logging.Logger) *Service {
	return &Service{
		commandExec: commandExec,
		logger:      logger.With(zap.String("component", "logs")),
	}
}

type LogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Message   string    `json:"message"`
	Source    string    `json:"source"`
	Level     string    `json:"level,omitempty"`
}

type LogRequest struct {
	StackName     string
	ContainerName string
	Tail          int
	Since         string
	Timestamps    bool
}

func (s *Service) GetStackLogs(ctx context.Context, req LogRequest) ([]LogEntry, error) {
	s.logger.Info("Starting stack log retrieval",
		zap.String("stack", req.StackName),
		zap.Int("tail", req.Tail),
		zap.String("since", req.Since),
		zap.Bool("timestamps", req.Timestamps),
	)

	args := []string{"logs"}
	if req.Timestamps {
		args = append(args, "--timestamps")
	}
	if req.Tail > 0 {
		args = append(args, "--tail", strconv.Itoa(req.Tail))
	}
	if req.Since != "" {
		args = append(args, "--since", req.Since)
	}

	s.logger.Debug("Executing docker compose logs",
		zap.String("stack", req.StackName),
		zap.Strings("docker_args", args),
	)

	cmd, err := s.commandExec.ComposeCommand(ctx, req.StackName, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to get stack logs: %w", err)
	}

	output, err := cmd.CombinedOutput()
	if err != nil {
		s.logger.Error("Failed to retrieve stack logs",
			zap.String("stack", req.StackName),
			zap.String("output", string(output)),
			zap.Error(err),
		)
		return nil, fmt.Errorf("failed to get stack logs: %w", err)
	}

	entries := parseLogs(string(output), "", req.Timestamps)

	s.logger.Info("Stack log retrieval completed",
		zap.String("stack", req.StackName),
		zap.Int("entries_count", len(entries)),
	)

	return entries, nil
}

func (s *Service) GetContainerLogs(ctx context.Context, req LogRequest) ([]LogEntry, error) {
	s.logger.Info("Starting container log retrieval",
		zap.String("stack", req.StackName),
		zap.String("container", req.ContainerName),
		zap.Int("tail", req.Tail),
		zap.String("since", req.Since),
		zap.Bool("timestamps", req.Timestamps),
	)

	containerID, err := s.containerIDInStack(ctx, req.StackName, req.ContainerName)
	if err != nil {
		s.logger.Warn("Container stack validation failed",
			zap.String("container", req.ContainerName),
			zap.String("stack", req.StackName),
			zap.Error(err),
		)
		return nil, fmt.Errorf("container %s does not belong to stack %s", req.ContainerName, req.StackName)
	}

	args := []string{"logs"}
	if req.Timestamps {
		args = append(args, "--timestamps")
	}
	if req.Tail > 0 {
		args = append(args, "--tail", strconv.Itoa(req.Tail))
	}
	if req.Since != "" {
		args = append(args, "--since", req.Since)
	}
	args = append(args, "--", containerID)

	s.logger.Debug("Executing docker logs",
		zap.String("container", req.ContainerName),
		zap.Strings("docker_args", args),
	)

	cmd := exec.CommandContext(ctx, "docker", args...)

	output, err := cmd.CombinedOutput()
	if err != nil {
		s.logger.Error("Failed to retrieve container logs",
			zap.String("container", req.ContainerName),
			zap.String("output", string(output)),
			zap.Error(err),
		)
		return nil, fmt.Errorf("failed to get container logs: %w", err)
	}

	entries := parseLogs(string(output), req.ContainerName, req.Timestamps)

	s.logger.Info("Container log retrieval completed",
		zap.String("container", req.ContainerName),
		zap.Int("entries_count", len(entries)),
	)

	return entries, nil
}

func parseLogs(output, containerName string, timestamps bool) []LogEntry {
	var entries []LogEntry
	for line := range strings.Lines(output) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}

		entry := LogEntry{Source: containerName, Message: line, Timestamp: time.Now()}
		if containerName == "" {
			if source, message, found := strings.Cut(line, "| "); found {
				entry.Source, entry.Message = strings.TrimSpace(source), message
			}
		}
		if timestamps {
			stamp, message, _ := strings.Cut(entry.Message, " ")
			if timestamp, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
				entry.Timestamp, entry.Message = timestamp, message
			}
		}
		entry.Level = levelOf(entry.Message)
		entries = append(entries, entry)
	}

	if timestamps {
		slices.SortStableFunc(entries, func(a, b LogEntry) int { return a.Timestamp.Compare(b.Timestamp) })
	}
	return entries
}

func levelOf(message string) string {
	for _, level := range []string{"error", "warn", "info"} {
		if strings.Contains(message, strings.ToUpper(level)) || strings.Contains(message, level) {
			return level
		}
	}
	return ""
}

func (s *Service) containerIDInStack(ctx context.Context, stackName, containerName string) (string, error) {
	cmd, err := s.commandExec.ComposeCommand(ctx, stackName, "ps", "--format", "json", "--no-trunc", "-a")
	if err != nil {
		return "", fmt.Errorf("failed to list stack containers: %w", err)
	}

	output, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return "", fmt.Errorf("failed to list stack containers: %s", string(exitErr.Stderr))
		}
		return "", fmt.Errorf("failed to list stack containers: %w", err)
	}

	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}

		var containerInfo struct {
			ID   string `json:"ID"`
			Name string `json:"Name"`
		}
		if err := json.Unmarshal([]byte(line), &containerInfo); err != nil {
			continue
		}

		if containerInfo.Name == containerName && containerInfo.ID != "" {
			return containerInfo.ID, nil
		}
	}

	return "", fmt.Errorf("container not found in stack")
}
