package operations

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tech-arch1tect/berth-agent/internal/agentsign"
	"github.com/tech-arch1tect/berth-agent/internal/archive"
	"github.com/tech-arch1tect/berth-agent/internal/audit"
	"github.com/tech-arch1tect/berth-agent/internal/backup"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"github.com/tech-arch1tect/berth-agent/internal/registryauth"
	"github.com/tech-arch1tect/berth-agent/internal/sidecar"
	"github.com/tech-arch1tect/berth-agent/internal/validation"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

type backupOperationService interface {
	ReserveOperation() (backup.OperationReservation, error)
}

type Service struct {
	stackLocation    string
	commandExec      *docker.CommandExecutor
	accessToken      string
	operations       map[string]*Operation
	activeOperations map[string]string
	mutex            sync.RWMutex
	archiveService   *archive.Service
	backupService    backupOperationService
	logger           *logging.Logger
	auditService     *audit.Service
	maxScale         int
}

func NewService(stackLocation, accessToken string, commandExec *docker.CommandExecutor, logger *logging.Logger, auditService *audit.Service, backupService backupOperationService, maxScale int, maxExtractBytes int64) *Service {
	logger.Debug("operations service initialized",
		zap.String("stack_location", stackLocation),
	)
	return &Service{
		stackLocation:    stackLocation,
		commandExec:      commandExec,
		accessToken:      accessToken,
		operations:       make(map[string]*Operation),
		activeOperations: make(map[string]string),
		archiveService:   archive.NewService(maxExtractBytes),
		maxScale:         maxScale,
		backupService:    backupService,
		logger:           logger,
		auditService:     auditService,
	}
}

func (s *Service) StartOperation(ctx context.Context, stackName string, req OperationRequest) (string, error) {
	s.logger.Debug("starting operation request",
		zap.String("stack_name", stackName),
		zap.String("command", req.Command),
		zap.Strings("services", req.Services),
	)

	stackPath, err := validation.SanitizeStackPath(s.stackLocation, stackName)
	if err != nil {
		s.logger.Error("invalid stack path",
			zap.String("stack_name", stackName),
			zap.Error(err),
		)
		return "", fmt.Errorf("invalid stack path: %w", err)
	}

	if _, err := os.Stat(stackPath); os.IsNotExist(err) {
		s.logger.Warn("stack not found",
			zap.String("stack_name", stackName),
			zap.String("stack_path", stackPath),
		)
		return "", fmt.Errorf("stack '%s' not found", stackName)
	}

	if stackName == "berth-agent" && len(req.Services) == 0 {
		s.logger.Warn("stack-wide operation attempted on berth-agent",
			zap.String("stack_name", stackName),
			zap.String("command", req.Command),
		)
		return "", fmt.Errorf("stack-wide operations are not supported for berth-agent stack - please target specific services only")
	}

	if stackName == sidecar.AgentStackName && (req.Command == "create-backup" || req.Command == "restore-backup") {
		return "", sidecar.ErrAgentStackReserved
	}

	s.mutex.Lock()
	if existingOpID, exists := s.activeOperations[stackName]; exists {
		s.mutex.Unlock()
		s.logger.Warn("operation already running on stack",
			zap.String("stack_name", stackName),
			zap.String("existing_operation_id", existingOpID),
		)
		return "", fmt.Errorf("another operation (%s) is already running on stack '%s'", existingOpID, stackName)
	}

	var backupReservation backup.OperationReservation
	if req.Command == "create-backup" || req.Command == "restore-backup" {
		if s.backupService == nil {
			s.mutex.Unlock()
			return "", fmt.Errorf("backup service is unavailable")
		}
		backupReservation, err = s.backupService.ReserveOperation()
		if err != nil {
			s.mutex.Unlock()
			return "", err
		}
	}

	operationID := uuid.New().String()
	isSelfOp := s.isSelfOperation(stackName, req)

	broadcaster := NewBroadcaster()

	operation := &Operation{
		ID:                operationID,
		StackName:         stackName,
		Request:           req,
		StartTime:         time.Now(),
		Status:            "running",
		IsSelfOp:          isSelfOp,
		Broadcaster:       broadcaster,
		backupReservation: backupReservation,
	}

	s.operations[operationID] = operation
	s.activeOperations[stackName] = operationID
	s.mutex.Unlock()

	s.logger.Info("operation started",
		zap.String("operation_id", operationID),
		zap.String("stack_name", stackName),
		zap.String("command", req.Command),
		zap.Bool("is_self_operation", isSelfOp),
		zap.Strings("services", req.Services),
	)

	go s.runOperation(operation)

	return operationID, nil
}

func (s *Service) isSelfOperation(stackName string, req OperationRequest) bool {
	if stackName != "berth-agent" {
		return false
	}

	if req.Command != "up" && req.Command != "restart" {
		return false
	}

	if len(req.Services) == 1 && req.Services[0] == "berth-agent" {
		return true
	}

	return false
}

func (s *Service) GetOperation(operationID string) (*Operation, bool) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	op, exists := s.operations[operationID]
	return op, exists
}

func (s *Service) StreamOperation(ctx context.Context, operationID string, writer io.Writer, frames *agentsign.FrameWriter) error {
	operation, exists := s.GetOperation(operationID)
	if !exists {
		return fmt.Errorf("operation not found")
	}

	if operation.Broadcaster == nil {
		return fmt.Errorf("operation broadcaster not initialized")
	}

	operation.Broadcaster.StreamTo(ctx, writer, frames)
	return nil
}

func (s *Service) runOperation(operation *Operation) {
	ctx := context.Background()
	defer func() {
		if operation.backupReservation != nil {
			operation.backupReservation.Release()
		}
		s.unlockStack(operation.StackName, operation.ID)
	}()

	if operation.IsSelfOp {
		s.handleSelfOperationWithBroadcast(ctx, operation)
		return
	}

	stackPath, err := validation.SanitizeStackPath(s.stackLocation, operation.StackName)
	if err != nil {
		s.updateOperationStatus(operation.ID, "failed", nil)
		operation.Broadcaster.BroadcastError(fmt.Sprintf("Invalid stack path: %v", err))
		return
	}

	switch operation.Request.Command {
	case "create-archive", "extract-archive":
		s.handleArchiveOperationWithBroadcast(ctx, operation, stackPath)
	case "create-backup", "restore-backup":
		s.handleBackupOperationWithBroadcast(ctx, operation, stackPath)
	default:
		s.runComposeOperation(ctx, operation, stackPath)
	}
}

func (s *Service) runComposeOperation(ctx context.Context, operation *Operation, stackPath string) {
	operationID := operation.ID

	request := operation.Request
	credentials := registryauth.OrderForStack(operation.StackName, request.RegistryCredentials)
	if len(credentials) > 0 && (request.Command == "up" || request.Command == "pull") {
		if err := s.pullPerCredential(ctx, operation, credentials); err != nil {
			s.updateOperationStatus(operationID, "failed", nil)
			operation.Broadcaster.BroadcastError(fmt.Sprintf("Pulling images failed: %v", err))
			s.auditService.LogOperationEvent(audit.EventOperationFailed, "", operation.StackName, operationID, request.Command, false, err.Error(), time.Since(operation.StartTime).Milliseconds(), map[string]any{
				"services": request.Services,
			})
			return
		}
		if request.Command == "pull" {
			exitCode := 0
			s.updateOperationStatus(operationID, "completed", &exitCode)
			operation.Broadcaster.BroadcastComplete(true, exitCode)
			s.auditService.LogOperationEvent(audit.EventOperationCompleted, "", operation.StackName, operationID, request.Command, true, "", time.Since(operation.StartTime).Milliseconds(), map[string]any{
				"exit_code": 0,
				"services":  request.Services,
			})
			return
		}
		request.Options = withPullNever(request.Options)
		credentials = registryauth.RegistryWide(credentials)
	}

	var tempDockerConfig string
	if len(credentials) > 0 {
		var err error
		tempDockerConfig, err = s.createTempDockerConfigWithBroadcast(ctx, credentials, operation.Broadcaster)
		if err != nil {
			s.updateOperationStatus(operationID, "failed", nil)
			operation.Broadcaster.BroadcastError(fmt.Sprintf("Registry authentication failed: %v", err))
			return
		}
		defer os.RemoveAll(tempDockerConfig)
	}

	commandCtx := ctx
	var output *outputBudget
	if request.Command == "exec" {
		var cancel context.CancelFunc
		commandCtx, cancel = context.WithTimeout(ctx, time.Duration(request.TimeoutSeconds)*time.Second)
		defer cancel()
		output = &outputBudget{remaining: maxExecOutputBytes}
	}

	cmd, err := s.buildCommand(commandCtx, operation.StackName, request)
	if err != nil {
		s.updateOperationStatus(operationID, "failed", nil)
		operation.Broadcaster.BroadcastError(fmt.Sprintf("Failed to prepare the compose command: %v", err))
		return
	}
	operation.Broadcaster.Broadcast(StreamTypeStdout, "Running: "+strings.Join(cmd.Args, " "))

	if tempDockerConfig != "" {
		cmd.Env = append(cmd.Env, fmt.Sprintf("DOCKER_CONFIG=%s", tempDockerConfig))
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		s.updateOperationStatus(operationID, "failed", nil)
		operation.Broadcaster.BroadcastError(fmt.Sprintf("Failed to create stdout pipe: %v", err))
		return
	}

	stderr, err := cmd.StderrPipe()
	if err != nil {
		s.updateOperationStatus(operationID, "failed", nil)
		operation.Broadcaster.BroadcastError(fmt.Sprintf("Failed to create stderr pipe: %v", err))
		return
	}

	s.logger.Debug("starting docker compose command",
		zap.String("operation_id", operationID),
		zap.String("stack_name", operation.StackName),
		zap.String("command", operation.Request.Command),
	)

	if err := cmd.Start(); err != nil {
		s.logger.Error("failed to start command",
			zap.String("operation_id", operationID),
			zap.Error(err),
		)
		s.updateOperationStatus(operationID, "failed", nil)
		operation.Broadcaster.BroadcastError(fmt.Sprintf("Failed to start command: %v", err))
		return
	}

	var wg sync.WaitGroup

	wg.Add(2)
	go func() {
		defer wg.Done()
		s.streamOutputToBroadcaster(ctx, stdout, operation.Broadcaster, StreamTypeStdout, output)
	}()

	go func() {
		defer wg.Done()
		s.streamOutputToBroadcaster(ctx, stderr, operation.Broadcaster, StreamTypeStderr, output)
	}()

	wg.Wait()

	duration := time.Since(operation.StartTime)
	if err := cmd.Wait(); err != nil {
		if errors.Is(commandCtx.Err(), context.DeadlineExceeded) {
			reason := fmt.Sprintf("the command did not finish within %d seconds and was stopped; it may still be running in the container", request.TimeoutSeconds)
			s.updateOperationStatus(operationID, "failed", nil)
			operation.Broadcaster.BroadcastError(reason)
			s.auditService.LogOperationEvent(audit.EventOperationFailed, "", operation.StackName, operationID, operation.Request.Command, false, reason, duration.Milliseconds(), map[string]any{
				"services": operation.Request.Services,
			})
		} else if exitError, ok := err.(*exec.ExitError); ok {
			exitCode := exitError.ExitCode()
			s.logger.Warn("operation completed with non-zero exit code",
				zap.String("operation_id", operationID),
				zap.String("stack_name", operation.StackName),
				zap.Int("exit_code", exitCode),
				zap.Duration("duration", duration),
			)
			s.updateOperationStatus(operationID, "completed", &exitCode)
			operation.Broadcaster.BroadcastComplete(false, exitCode)

			s.auditService.LogOperationEvent(audit.EventOperationCompleted, "", operation.StackName, operationID, operation.Request.Command, false, fmt.Sprintf("exit code: %d", exitCode), duration.Milliseconds(), map[string]any{
				"exit_code": exitCode,
				"services":  operation.Request.Services,
			})
		} else {
			s.logger.Error("operation failed",
				zap.String("operation_id", operationID),
				zap.String("stack_name", operation.StackName),
				zap.Error(err),
				zap.Duration("duration", duration),
			)
			s.updateOperationStatus(operationID, "failed", nil)
			operation.Broadcaster.BroadcastError(fmt.Sprintf("Command execution error: %v", err))

			s.auditService.LogOperationEvent(audit.EventOperationFailed, "", operation.StackName, operationID, operation.Request.Command, false, err.Error(), duration.Milliseconds(), map[string]any{
				"services": operation.Request.Services,
			})
		}
	} else {
		exitCode := 0
		s.logger.Info("operation completed successfully",
			zap.String("operation_id", operationID),
			zap.String("stack_name", operation.StackName),
			zap.String("command", operation.Request.Command),
			zap.Duration("duration", duration),
		)
		s.updateOperationStatus(operationID, "completed", &exitCode)
		operation.Broadcaster.BroadcastComplete(true, exitCode)

		s.auditService.LogOperationEvent(audit.EventOperationCompleted, "", operation.StackName, operationID, operation.Request.Command, true, "", duration.Milliseconds(), map[string]any{
			"exit_code": 0,
			"services":  operation.Request.Services,
		})
	}
}

type outputBudget struct {
	mu        sync.Mutex
	remaining int
	exhausted bool
}

func (b *outputBudget) admit(line string) (admit, announceTruncation bool) {
	if b == nil {
		return true, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.exhausted {
		return false, false
	}
	if len(line)+1 > b.remaining {
		b.exhausted = true
		return false, true
	}
	b.remaining -= len(line) + 1
	return true, false
}

func (s *Service) streamOutputToBroadcaster(ctx context.Context, reader io.Reader, broadcaster *Broadcaster, streamType StreamMessageType, output *outputBudget) {
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return
		default:
			line := scanner.Text()
			admit, announceTruncation := output.admit(line)
			if admit {
				broadcaster.Broadcast(streamType, line)
			} else if announceTruncation {
				broadcaster.Broadcast(StreamTypeStderr, fmt.Sprintf("output truncated after %d KiB", maxExecOutputBytes>>10))
			}
		}
	}
}

func (s *Service) handleSelfOperationWithBroadcast(ctx context.Context, operation *Operation) error {
	s.logger.Info("self-operation detected, preparing sidecar handoff",
		zap.String("operation_id", operation.ID),
		zap.String("stack_name", operation.StackName),
		zap.String("command", operation.Request.Command),
		zap.Strings("services", operation.Request.Services),
	)

	stackPath, err := validation.SanitizeStackPath(s.stackLocation, operation.StackName)
	if err != nil {
		s.logger.Error("self-operation failed: invalid stack path",
			zap.String("operation_id", operation.ID),
			zap.Error(err),
		)
		s.updateOperationStatus(operation.ID, "failed", nil)
		operation.Broadcaster.BroadcastError(fmt.Sprintf("Invalid stack path: %v", err))
		return fmt.Errorf("invalid stack path: %w", err)
	}

	if err := sidecar.ValidateOperation(operation.Request.Command, operation.Request.Options); err != nil {
		s.logger.Warn("self-operation refused before handoff",
			zap.String("operation_id", operation.ID),
			zap.String("command", operation.Request.Command),
			zap.Strings("options", operation.Request.Options),
			zap.Error(err),
		)
		s.updateOperationStatus(operation.ID, "failed", nil)
		operation.Broadcaster.BroadcastError(err.Error())
		return err
	}

	operation.Broadcaster.Broadcast(StreamTypeStdout, "Detected self-operation, forwarding to sidecar updater...")
	operation.Broadcaster.Broadcast(StreamTypeStdout, fmt.Sprintf("Sidecar will handle %s operation independently", operation.Request.Command))
	operation.Broadcaster.Broadcast(StreamTypeStdout, "Agent update will continue in background after this connection closes")

	exitCode := 0
	s.updateOperationStatus(operation.ID, "completed", &exitCode)
	operation.Broadcaster.BroadcastComplete(true, exitCode)

	s.unlockStack(operation.StackName, operation.ID)

	s.logger.Info("self-operation: client notified, preparing sidecar request",
		zap.String("operation_id", operation.ID),
		zap.String("stack_path", stackPath),
	)

	time.Sleep(500 * time.Millisecond)

	sidecarCtx, sidecarCancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer sidecarCancel()

	client := &http.Client{
		Timeout: 60 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}

	payload := map[string]any{
		"command": operation.Request.Command,
		"options": operation.Request.Options,
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		s.logger.Error("self-operation failed: could not marshal sidecar request",
			zap.String("operation_id", operation.ID),
			zap.Error(err),
		)
		return fmt.Errorf("failed to marshal request: %w", err)
	}

	sidecarURL := "https://berth-updater:8081/operation"
	s.logger.Info("self-operation: sending request to sidecar",
		zap.String("operation_id", operation.ID),
		zap.String("sidecar_url", sidecarURL),
		zap.String("command", operation.Request.Command),
		zap.Strings("options", operation.Request.Options),
		zap.Strings("services", operation.Request.Services),
		zap.String("stack_path", stackPath),
	)

	req, err := http.NewRequestWithContext(sidecarCtx, "POST", sidecarURL, bytes.NewBuffer(jsonData))
	if err != nil {
		s.logger.Error("self-operation failed: could not create sidecar request",
			zap.String("operation_id", operation.ID),
			zap.Error(err),
		)
		return fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.accessToken)

	resp, err := client.Do(req)
	if err != nil {
		s.logger.Error("self-operation failed: could not connect to sidecar",
			zap.String("operation_id", operation.ID),
			zap.String("sidecar_url", sidecarURL),
			zap.Error(err),
		)
		return fmt.Errorf("failed to connect to sidecar: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		s.logger.Error("self-operation failed: sidecar returned non-OK status",
			zap.String("operation_id", operation.ID),
			zap.Int("status_code", resp.StatusCode),
			zap.String("response_body", string(respBody)),
		)
		return fmt.Errorf("sidecar returned status: %d, body: %s", resp.StatusCode, string(respBody))
	}

	s.logger.Info("self-operation: sidecar request successful",
		zap.String("operation_id", operation.ID),
		zap.Int("status_code", resp.StatusCode),
		zap.String("response_body", string(respBody)),
	)

	return nil
}

func (s *Service) handleArchiveOperationWithBroadcast(ctx context.Context, operation *Operation, stackPath string) error {
	progressWriter := NewBroadcasterProgressWriter(operation.Broadcaster)

	var err error
	switch operation.Request.Command {
	case "create-archive":
		err = s.handleCreateArchive(ctx, operation, stackPath, progressWriter)
	case "extract-archive":
		err = s.handleExtractArchive(ctx, operation, stackPath, progressWriter)
	default:
		s.updateOperationStatus(operation.ID, "failed", nil)
		operation.Broadcaster.BroadcastError(fmt.Sprintf("Unknown archive command: %s", operation.Request.Command))
		return fmt.Errorf("unknown archive command: %s", operation.Request.Command)
	}

	if err != nil {
		s.updateOperationStatus(operation.ID, "failed", nil)
		operation.Broadcaster.BroadcastError(fmt.Sprintf("Archive operation failed: %v", err))
		return err
	}

	exitCode := 0
	s.updateOperationStatus(operation.ID, "completed", &exitCode)
	operation.Broadcaster.Broadcast(StreamTypeStdout, "Archive operation completed successfully")
	operation.Broadcaster.BroadcastComplete(true, exitCode)

	return nil
}

func (s *Service) handleBackupOperationWithBroadcast(ctx context.Context, operation *Operation, stackPath string) error {
	progressWriter := NewBroadcasterProgressWriter(operation.Broadcaster)

	if operation.backupReservation == nil {
		err := fmt.Errorf("backup operation has no history reservation")
		s.updateOperationStatus(operation.ID, "failed", nil)
		operation.Broadcaster.BroadcastError(fmt.Sprintf("Backup operation failed: %v", err))
		operation.Broadcaster.BroadcastComplete(false, 1)
		return err
	}

	var err error
	switch operation.Request.Command {
	case "create-backup":
		opts := backup.CreateOptions{Password: operation.Request.BackupPassword, Repository: operation.Request.S3Repository}
		for i := 0; i < len(operation.Request.Options); i++ {
			switch operation.Request.Options[i] {
			case "--stop":
				opts.StopMode = "stop"
			case "--pause":
				opts.StopMode = "pause"
			case "--label":
				if i+1 < len(operation.Request.Options) {
					i++
					opts.Label = strings.TrimSpace(operation.Request.Options[i])
				}
			}
		}
		err = operation.backupReservation.CreateBackup(ctx, operation.StackName, stackPath, opts, progressWriter)
	case "restore-backup":
		opts := backup.RestoreOptions{Password: operation.Request.BackupPassword, Repository: operation.Request.S3Repository}
		options := operation.Request.Options
		for i := 0; i < len(options); i++ {
			switch options[i] {
			case "--backup-id":
				if i+1 < len(options) {
					i++
					opts.BackupID = options[i]
				}
			case "--component":
				if i+1 < len(options) {
					i++
					opts.ComponentIDs = append(opts.ComponentIDs, options[i])
				}
			case "--stop":
				opts.StopMode = "stop"
			case "--keep-extra-files":
				opts.KeepExtraFiles = true
			case "--sparse":
				opts.Sparse = true
			}
		}
		err = operation.backupReservation.RestoreBackup(ctx, operation.StackName, stackPath, opts, progressWriter)
	default:
		err = fmt.Errorf("unknown backup command: %s", operation.Request.Command)
	}

	if err != nil {
		s.updateOperationStatus(operation.ID, "failed", nil)
		operation.Broadcaster.BroadcastError(fmt.Sprintf("Backup operation failed: %v", err))
		operation.Broadcaster.BroadcastComplete(false, 1)
		return err
	}

	exitCode := 0
	s.updateOperationStatus(operation.ID, "completed", &exitCode)
	operation.Broadcaster.BroadcastComplete(true, exitCode)

	return nil
}

func (s *Service) createTempDockerConfigWithBroadcast(ctx context.Context, credentials []registryauth.Credential, broadcaster *Broadcaster) (string, error) {
	tempDir, err := os.MkdirTemp("", "berth-docker-config-*")
	if err != nil {
		return "", fmt.Errorf("failed to create temp docker config directory: %w", err)
	}

	if err := os.Chmod(tempDir, 0700); err != nil {
		os.RemoveAll(tempDir)
		return "", fmt.Errorf("failed to set permissions on temp docker config: %w", err)
	}

	for _, cred := range credentials {
		cred.Registry = registryauth.NormaliseRegistry(cred.Registry)
		if err := validateRegistryCredential(cred); err != nil {
			os.RemoveAll(tempDir)
			return "", err
		}
		broadcaster.Broadcast(StreamTypeProgress, fmt.Sprintf("Authenticating to %s...", cred.Registry))

		cmd := exec.CommandContext(ctx, "docker", "login", "--username="+cred.Username, "--password-stdin", cred.Registry)
		cmd.Env = []string{
			fmt.Sprintf("DOCKER_CONFIG=%s", tempDir),
			"PATH=/usr/local/bin:/usr/bin:/bin",
			"HOME=/tmp",
		}
		cmd.Stdin = strings.NewReader(cred.Password)

		var stderr bytes.Buffer
		cmd.Stderr = &stderr

		if err := cmd.Run(); err != nil {
			errorMsg := stderr.String()
			if errorMsg == "" {
				errorMsg = err.Error()
			}
			os.RemoveAll(tempDir)
			return "", fmt.Errorf("docker login to %s failed: %s", cred.Registry, errorMsg)
		}

		broadcaster.Broadcast(StreamTypeProgress, fmt.Sprintf("Successfully authenticated to %s", cred.Registry))
	}

	return tempDir, nil
}

func (s *Service) buildCommand(ctx context.Context, stackName string, req OperationRequest) (*exec.Cmd, error) {
	if req.Command == "exec" {
		return s.commandExec.ComposeCommand(ctx, stackName, append([]string{"exec", "-T", req.Services[0]}, req.Options...)...)
	}

	args := []string{req.Command}

	filteredOptions := make([]string, 0, len(req.Options))
	for _, option := range req.Options {
		if option != "-d" && option != "--detach" {
			filteredOptions = append(filteredOptions, option)
		}
	}

	if req.Command == "up" {
		filteredOptions = append(filteredOptions, "-d")
	}

	args = append(args, filteredOptions...)
	args = append(args, req.Services...)

	return s.commandExec.ComposeCommand(ctx, stackName, args...)
}

func (s *Service) handleCreateArchive(ctx context.Context, operation *Operation, stackPath string, writer archive.ProgressWriter) error {
	opts := archive.CreateOptions{
		Format:      "zip",
		Compression: "gzip",
	}

	options := operation.Request.Options
	for i, opt := range options {
		switch opt {
		case "--format":
			if i+1 < len(options) {
				opts.Format = options[i+1]
			}
		case "--output":
			if i+1 < len(options) {
				opts.OutputPath = options[i+1]
			}
		case "--include":
			if i+1 < len(options) {
				opts.IncludePaths = append(opts.IncludePaths, options[i+1])
			}
		case "--exclude":
			if i+1 < len(options) {
				opts.ExcludePatterns = append(opts.ExcludePatterns, options[i+1])
			}
		case "--compression":
			if i+1 < len(options) {
				opts.Compression = options[i+1]
			}
		}
	}

	return s.archiveService.CreateArchive(ctx, stackPath, opts, writer)
}

func (s *Service) handleExtractArchive(ctx context.Context, operation *Operation, stackPath string, writer archive.ProgressWriter) error {
	opts := archive.ExtractOptions{
		DestinationPath: ".",
	}

	options := operation.Request.Options
	for i, opt := range options {
		switch opt {
		case "--archive":
			if i+1 < len(options) {
				opts.ArchivePath = options[i+1]
			}
		case "--destination":
			if i+1 < len(options) {
				opts.DestinationPath = options[i+1]
			}
		case "--overwrite":
			opts.Overwrite = true
		case "--create-dirs":
			opts.CreateDirs = true
		}
	}

	return s.archiveService.ExtractArchive(ctx, stackPath, opts, writer)
}

const completedOperationRetention = 30 * time.Minute

func (s *Service) updateOperationStatus(operationID, status string, exitCode *int) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if op, exists := s.operations[operationID]; exists {
		op.Status = status
		op.ExitCode = exitCode
		if status == "completed" || status == "failed" {
			op.Request.BackupPassword = ""
			op.Request.RegistryCredentials = nil
			op.Request.S3Repository = nil
			time.AfterFunc(completedOperationRetention, func() {
				s.removeOperation(operationID)
			})
		}
	}
}

func (s *Service) removeOperation(operationID string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	op, exists := s.operations[operationID]
	if !exists {
		return
	}
	delete(s.operations, operationID)
	if currentOpID, active := s.activeOperations[op.StackName]; active && currentOpID == operationID {
		delete(s.activeOperations, op.StackName)
	}
}

func (s *Service) unlockStack(stackName, operationID string) {
	s.mutex.Lock()
	if currentOpID, exists := s.activeOperations[stackName]; exists && currentOpID == operationID {
		delete(s.activeOperations, stackName)
	}
	s.mutex.Unlock()
}
