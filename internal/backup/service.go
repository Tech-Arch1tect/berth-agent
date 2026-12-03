package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types/mount"
	"github.com/google/uuid"
	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/composepolicy"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"github.com/tech-arch1tect/berth-agent/internal/stack"
	"go.uber.org/zap"
)

type stackLister interface {
	ListStacks() ([]stack.Stack, error)
}

type Service struct {
	cfg          *config.Config
	logger       *logging.Logger
	dockerClient *docker.Client
	commandExec  *docker.CommandExecutor
	policy       *composepolicy.Policy
	stacks       stackLister
	persistence  *RunPersistence
	repoLocks    *repoLockTable
	historyGate  sync.RWMutex
}

func NewService(cfg *config.Config, logger *logging.Logger, dockerClient *docker.Client, commandExec *docker.CommandExecutor, policy *composepolicy.Policy, stacks stackLister) (*Service, error) {
	persistence, err := newRunPersistence(cfg.BackupPersistenceDir, []string{cfg.StackLocation, cfg.BackupLocation}, logger)
	if err != nil {
		return nil, err
	}
	return &Service{
		cfg:          cfg,
		logger:       logger,
		dockerClient: dockerClient,
		commandExec:  commandExec,
		policy:       policy,
		stacks:       stacks,
		persistence:  persistence,
		repoLocks:    newRepoLockTable(),
	}, nil
}

func (s *Service) Configured() bool {
	return s.cfg.BackupLocation != ""
}

func (s *Service) validateConfiguration() error {
	if s.cfg.BackupLocation == "" {
		return fmt.Errorf("backups are not configured on this agent: set BACKUP_LOCATION in the agent environment")
	}
	if !filepath.IsAbs(s.cfg.BackupLocation) {
		return fmt.Errorf("BACKUP_LOCATION %q must be an absolute host path", s.cfg.BackupLocation)
	}
	if err := checkNoOverlap(filepath.Clean(s.cfg.BackupLocation), filepath.Clean(s.cfg.StackLocation), "stack location"); err != nil {
		return err
	}
	return nil
}

func (s *Service) CreateBackup(ctx context.Context, stackName, stackPath string, opts CreateOptions, writer ProgressWriter) error {
	reservation, err := s.ReserveOperation()
	if err != nil {
		return err
	}
	defer reservation.Release()
	return reservation.CreateBackup(ctx, stackName, stackPath, opts, writer)
}

func (s *Service) createBackup(ctx context.Context, stackName, stackPath string, opts CreateOptions, writer ProgressWriter) error {
	ctx = context.WithoutCancel(ctx)

	if err := s.validateConfiguration(); err != nil {
		return err
	}
	if opts.StopMode != "" && opts.StopMode != "stop" && opts.StopMode != "pause" {
		return fmt.Errorf("unsupported stop mode %q", opts.StopMode)
	}

	lock := s.repoLocks.get(stackName)
	if !lock.TryRLock() {
		return ErrRepositoryBusy
	}
	defer lock.RUnlock()

	image, err := s.helperImage(ctx)
	if err != nil {
		return err
	}

	writer.WriteProgress("Enumerating backup components from the compose configuration...")
	components, skipped, err := s.enumerateComponents(ctx, stackName, stackPath)
	if err != nil {
		return err
	}
	if err := checkTagValues(components, opts.Label); err != nil {
		return err
	}

	run := &Run{
		ID:         uuid.New().String(),
		StackName:  stackName,
		StartedAt:  time.Now(),
		Status:     StatusRunning,
		Label:      opts.Label,
		StopMode:   opts.StopMode,
		Components: components,
		Skipped:    skipped,
	}

	if err := s.precheckSources(ctx, image, run); err != nil {
		return err
	}

	for _, component := range run.Components {
		writer.WriteStdout("Will back up: " + component.ID)
	}
	for _, skip := range run.Skipped {
		writer.WriteStdout(fmt.Sprintf("Skipping %s mount at %s (%s): %s", skip.Kind, skip.Target, skip.Service, skip.Reason))
	}

	if err := s.persistence.PersistRun(run); err != nil {
		return err
	}

	runErr := s.executeRun(ctx, image, stackPath, opts.Password, opts.Repository, run, writer)
	if runErr == nil {
		runErr = s.verifyRepository(ctx, image, opts.Password, opts.Repository, run, writer)
	}

	now := time.Now()
	run.FinishedAt = &now
	if runErr != nil {
		run.Status = StatusFailed
		run.Error = runErr.Error()
	} else {
		run.Status = StatusCompleted
	}
	if err := s.persistence.PersistRun(run); err != nil {
		s.logger.Error("failed to persist final backup run metadata",
			zap.String("run_id", run.ID),
			zap.String("stack_name", run.StackName),
			zap.Error(err),
		)
		if runErr == nil {
			runErr = err
		}
	}

	if runErr == nil {
		writer.WriteProgress(fmt.Sprintf("Backup %s completed: %d components", run.ID, len(run.Components)))
	}
	return runErr
}

func (s *Service) executeRun(ctx context.Context, image, stackPath, password string, s3Repo *S3Repository, run *Run, writer ProgressWriter) error {
	if run.StopMode != "" {
		stopCommand, startCommand := "stop", "start"
		if run.StopMode == "pause" {
			stopCommand, startCommand = "pause", "unpause"
		}
		writer.WriteProgress(fmt.Sprintf("Running docker compose %s before backup...", stopCommand))
		if err := s.runComposeLifecycle(ctx, run.StackName, stopCommand, writer); err != nil {
			return fmt.Errorf("failed to %s the stack before backup: %w", stopCommand, err)
		}
		defer func() {
			writer.WriteProgress(fmt.Sprintf("Running docker compose %s after backup...", startCommand))
			if err := s.runComposeLifecycle(ctx, run.StackName, startCommand, writer); err != nil {
				writer.WriteStderr(fmt.Sprintf("Failed to %s the stack after backup: %v", startCommand, err))
				s.logger.Error("failed to restart stack after backup",
					zap.String("run_id", run.ID),
					zap.String("stack_name", run.StackName),
					zap.String("command", startCommand),
					zap.Error(err),
				)
			}
		}()
	}

	if err := s.prepareRepository(ctx, image, password, s3Repo, run, writer); err != nil {
		return err
	}

	for i := range run.Components {
		if err := s.backupComponent(ctx, image, password, s3Repo, run, &run.Components[i], writer); err != nil {
			return err
		}
		if err := s.persistence.PersistRun(run); err != nil {
			return err
		}
	}

	return nil
}

func (s *Service) verifyRepository(ctx context.Context, image, password string, s3Repo *S3Repository, run *Run, writer ProgressWriter) error {
	writer.WriteProgress("Verifying repository integrity...")
	writer.WriteStdout(commandEcho("restic", []string{"check"}))
	check, err := s.runResticBuffered(ctx, image, run.StackName, run.ID, password, s3Repo, []string{"check"}, []mount.Mount{repoMount(s.repoHostPath(run.StackName), false)})
	if err != nil {
		return resticFailure("repository integrity verification", check)
	}
	verified := check.exitCode == 0
	run.Verified = &verified
	if !verified {
		failure := resticFailure("repository integrity verification", check)
		run.VerifyError = failure.Error()
		return failure
	}
	writer.WriteStdout("Repository integrity verified")

	writer.WriteStdout(commandEcho("restic", []string{"stats", "--mode", "raw-data", "--json"}))
	stats, err := s.runResticBuffered(ctx, image, run.StackName, run.ID, password, s3Repo, []string{"stats", "--mode", "raw-data", "--json"}, []mount.Mount{repoMount(s.repoHostPath(run.StackName), false)})
	if err != nil || stats.exitCode != 0 {
		s.logger.Warn("failed to measure repository size after backup",
			zap.String("run_id", run.ID),
			zap.String("stack_name", run.StackName),
			zap.Error(err),
		)
		return nil
	}
	if size, ok := parseRepoStatsTotalSize(stats.output); ok {
		run.RepoSizeBytes = size
		writer.WriteStdout("All of this stack's backups now use " + formatBytes(size) + " on disk")
	}
	return nil
}

func parseRepoStatsTotalSize(output string) (uint64, bool) {
	for line := range strings.Lines(output) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var stats struct {
			TotalSize uint64 `json:"total_size"`
		}
		if err := json.Unmarshal([]byte(line), &stats); err == nil {
			return stats.TotalSize, true
		}
	}
	return 0, false
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

func (s *Service) prepareRepository(ctx context.Context, image, password string, s3Repo *S3Repository, run *Run, writer ProgressWriter) error {
	repoPath := s.repoHostPath(run.StackName)

	version, err := s.runResticBuffered(ctx, image, run.StackName, run.ID, password, s3Repo, []string{"version"}, nil)
	if err != nil {
		return resticFailure("version check", version)
	}
	if version.exitCode != 0 {
		return resticFailure("version check", version)
	}
	run.ResticVersion = firstLine(version.output)
	writer.WriteStdout("Backup engine: " + run.ResticVersion)

	writer.WriteStdout(commandEcho("restic", []string{"cat", "config"}))
	probe, err := s.runResticBuffered(ctx, image, run.StackName, run.ID, password, s3Repo, []string{"cat", "config"}, []mount.Mount{repoMount(repoPath, false)})
	if err != nil {
		return resticFailure("repository probe", probe)
	}
	switch probe.exitCode {
	case 0:
	case resticExitRepoDoesNotExist:
		hasSnapshots, err := s.persistence.HasRecordedSnapshots(run.StackName)
		if err != nil {
			return err
		}
		if hasSnapshots {
			return fmt.Errorf("%w; earlier backups are recorded; refusing to initialise a replacement repository", resticFailure("repository probe", probe))
		}
		writer.WriteProgress("Initialising new backup repository for this stack...")
		writer.WriteStdout(commandEcho("restic", []string{"init"}))
		initResult, err := s.runResticBuffered(ctx, image, run.StackName, run.ID, password, s3Repo, []string{"init"}, []mount.Mount{repoMount(repoPath, false)})
		if err != nil {
			return resticFailure("repository initialisation", initResult)
		}
		if initResult.exitCode != 0 {
			return resticFailure("repository initialisation", initResult)
		}
	default:
		return resticFailure("repository probe", probe)
	}

	writer.WriteStdout(commandEcho("restic", []string{"unlock"}))
	unlock, err := s.runResticBuffered(ctx, image, run.StackName, run.ID, password, s3Repo, []string{"unlock"}, []mount.Mount{repoMount(repoPath, false)})
	if err != nil {
		return resticFailure("stale lock clearing", unlock)
	}
	if unlock.exitCode != 0 {
		return resticFailure("stale lock clearing", unlock)
	}
	return nil
}

func (s *Service) backupComponent(ctx context.Context, image, password string, s3Repo *S3Repository, run *Run, component *Component, writer ProgressWriter) error {
	writer.WriteProgress("Backing up " + component.ID + "...")

	sourceMount, err := componentSourceMount(*component)
	if err != nil {
		component.Error = err.Error()
		return err
	}
	mounts := []mount.Mount{repoMount(s.repoHostPath(run.StackName), false), sourceMount}

	parser := newResticOutputParser(component.ID, writer)
	var stdoutCause, stderrCause resticFailureCause
	parser.captureFailure = func(line string) {
		if cause := classifyResticFailure(line); cause != resticFailureUnknown {
			stdoutCause = cause
		}
	}
	args := backupArgs(*component, run.StackName, run.ID, run.Label)
	writer.WriteStdout(commandEcho("restic", args))

	exitCode, err := s.runResticStreaming(ctx, image, run.StackName, run.ID, password, s3Repo, args, mounts,
		parser.handleLine,
		func(line string) {
			if cause := classifyResticFailure(line); cause != resticFailureUnknown {
				stderrCause = cause
			}
		},
	)
	if err != nil {
		failure := resticCauseFailure("component upload", exitCode, resticFailureUnknown)
		component.Error = failure.Error()
		writer.WriteStderr(failure.Error())
		return failure
	}
	if exitCode != 0 {
		cause := stdoutCause
		if cause == resticFailureUnknown {
			cause = stderrCause
		}
		failure := resticCauseFailure("component upload", exitCode, cause)
		component.Error = failure.Error()
		writer.WriteStderr(failure.Error())
		if parser.summary != nil && parser.summary.SnapshotID != "" {
			s.forgetPartialSnapshot(ctx, image, password, s3Repo, run, parser.summary.SnapshotID, writer)
		}
		return failure
	}
	if parser.summary == nil {
		component.Error = "restic reported success but no snapshot summary was seen"
		return fmt.Errorf("backup of %s produced no snapshot summary; refusing to record it as successful", component.ID)
	}

	component.SnapshotID = parser.summary.SnapshotID
	component.FilesNew = parser.summary.FilesNew
	component.FilesChanged = parser.summary.FilesChanged
	component.FilesUnmodified = parser.summary.FilesUnmodified
	component.BytesAdded = parser.summary.DataAdded
	component.BytesProcessed = parser.summary.TotalBytesProcessed
	component.DurationSecs = parser.summary.TotalDuration

	writer.WriteStdout(fmt.Sprintf("%s: snapshot %s (%s added, %d new / %d changed / %d unmodified files)",
		component.ID, component.SnapshotID, formatBytes(component.BytesAdded),
		component.FilesNew, component.FilesChanged, component.FilesUnmodified))
	return nil
}

func (s *Service) forgetPartialSnapshot(ctx context.Context, image, password string, s3Repo *S3Repository, run *Run, snapshotID string, writer ProgressWriter) {
	writer.WriteProgress("Removing partial snapshot " + snapshotID + " left by the failed component...")
	writer.WriteStdout(commandEcho("restic", []string{"forget", "--prune", snapshotID}))
	result, err := s.runResticBuffered(ctx, image, run.StackName, run.ID, password, s3Repo,
		[]string{"forget", "--prune", snapshotID},
		[]mount.Mount{repoMount(s.repoHostPath(run.StackName), false)})
	if err != nil {
		writer.WriteStderr(fmt.Sprintf("Failed to remove partial snapshot %s: %v", snapshotID, err))
		return
	}
	if result.exitCode != 0 {
		writer.WriteStderr(fmt.Sprintf("Removing partial snapshot %s failed with exit code %d", snapshotID, result.exitCode))
	}
}

type composeEnumeration struct {
	projectName string
	components  []Component
	skipped     []SkippedMount
}

func (s *Service) composeComponents(stackName, stackPath string) (composeEnumeration, error) {
	cmd, err := s.commandExec.ComposeCommand(context.Background(), stackName, "config", "--format", "json")
	if err != nil {
		return composeEnumeration{}, err
	}
	output, err := cmd.Output()
	if err != nil {
		detail := ""
		if exitErr, ok := err.(*exec.ExitError); ok {
			detail = ": " + strings.TrimSpace(string(exitErr.Stderr))
		}
		return composeEnumeration{}, fmt.Errorf("failed to read the stack's compose configuration: %w%s", err, detail)
	}

	project, err := parseComposeProject(output)
	if err != nil {
		return composeEnumeration{}, err
	}

	components, skipped, err := BuildComponents(project, stackPath, s.cfg.BackupLocation)
	if err != nil {
		return composeEnumeration{}, err
	}
	return composeEnumeration{projectName: project.Name, components: components, skipped: skipped}, nil
}

func (s *Service) enumerateComponents(ctx context.Context, stackName, stackPath string) ([]Component, []SkippedMount, error) {
	enumeration, err := s.composeComponents(stackName, stackPath)
	if err != nil {
		return nil, nil, err
	}

	identity := stackIdentity{
		ProjectName: enumeration.projectName,
		StackPath:   filepath.Clean(stackPath),
		Identified:  enumeration.projectName != "",
	}

	components, skipped, err := s.resolveAnonymousVolumes(ctx, identity, enumeration.components, enumeration.skipped)
	if err != nil {
		return nil, nil, err
	}

	s.enrichVolumeDefinitions(ctx, components)
	secrets, err := secretsComponent(s.cfg.SecretsLocation, s.cfg.BackupLocation, stackName)
	if err != nil {
		return nil, nil, err
	}
	if secrets != nil {
		components = append(components, *secrets)
	}
	return components, skipped, nil
}

func (s *Service) enrichVolumeDefinitions(ctx context.Context, components []Component) {
	for i := range components {
		component := &components[i]
		if component.Kind != KindVolume || component.VolumeDef == nil || component.VolumeDef.External || component.VolumeName == "" {
			continue
		}
		vol, err := s.dockerClient.InspectVolume(ctx, component.VolumeName)
		if err != nil {
			continue
		}
		if vol.Driver != "" {
			component.VolumeDef.Driver = vol.Driver
		}
		if len(vol.Options) > 0 {
			component.VolumeDef.DriverOpts = vol.Options
		}
		if len(vol.Labels) > 0 {
			component.VolumeDef.Labels = vol.Labels
		}
	}
}

func (s *Service) resolveAnonymousVolumes(ctx context.Context, identity stackIdentity, components []Component, skipped []SkippedMount) ([]Component, []SkippedMount, error) {
	if !anyAnonymousVolumes(components) {
		return components, skipped, nil
	}

	stackContainers, err := s.listStackContainers(ctx, identity)
	if err != nil {
		return nil, nil, err
	}

	var resolved []Component
	for _, component := range components {
		if component.Kind != KindAnonymousVolume {
			resolved = append(resolved, component)
			continue
		}

		containers := containersForService(stackContainers, component.Service)

		found := false
		for _, summary := range containers {
			info, err := s.dockerClient.ContainerInspect(ctx, summary.ID)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to inspect container %s while resolving anonymous volumes: %w", summary.ID, err)
			}
			for _, containerMount := range info.Mounts {
				if string(containerMount.Type) != "volume" || containerMount.Destination != component.Target || containerMount.Name == "" {
					continue
				}
				instance := component
				instance.VolumeName = containerMount.Name
				if number := info.Config.Labels[docker.LabelComposeContainerNumber]; number != "" && len(containers) > 1 {
					instance.ID = component.ID + ":" + number
					instance.ContainerNumber = number
				}
				resolved = append(resolved, instance)
				found = true
			}
		}

		if !found {
			skipped = append(skipped, SkippedMount{
				Kind:    string(KindAnonymousVolume),
				Service: component.Service,
				Target:  component.Target,
				Reason:  "no container exists for this service yet, so its anonymous volume has not been created",
			})
		}
	}
	return resolved, skipped, nil
}

func (s *Service) precheckSources(ctx context.Context, image string, run *Run) error {
	var hostPaths []string
	for _, component := range run.Components {
		if component.Kind == KindStackDirectory || component.Kind == KindBindMount || component.Kind == KindSecrets {
			hostPaths = append(hostPaths, component.SourcePath)
		}
	}

	backupLocation := filepath.Clean(s.cfg.BackupLocation)
	types, err := s.dockerClient.ProbeHostPaths(ctx, image, s.helperLabels(run.StackName, run.ID), append(hostPaths, backupLocation))
	if err != nil {
		return err
	}
	if err := s.verifySourcesOnHost(ctx, run.StackName, run.Components); err != nil {
		return err
	}

	backupProbe := types[backupLocation]
	resolvedBackupLocation := backupLocation
	if backupProbe.Resolved != "" {
		resolvedBackupLocation = backupProbe.Resolved
	}
	var missing []string
	for i := range run.Components {
		component := &run.Components[i]
		if component.Kind != KindStackDirectory && component.Kind != KindBindMount && component.Kind != KindSecrets {
			continue
		}
		probe := types[component.SourcePath]
		switch probe.Type {
		case "file":
			if component.Kind == KindBindMount {
				component.IsFile = true
			}
		case "dir", "other":
		default:
			missing = append(missing, component.SourcePath)
		}

		resolved := probe.Resolved
		if resolved == "" {
			resolved = component.SourcePath
		}
		if err := checkNoOverlap(resolvedBackupLocation, resolved, "resolved "+string(component.Kind)+" source path"); err != nil {
			return fmt.Errorf("refusing to back up %q: %w", component.SourcePath, err)
		}
		if probe.Overlaps(backupProbe) {
			return fmt.Errorf("refusing to back up %q: it and the backup location %q are the same directory or one contains the other on the host", component.SourcePath, backupLocation)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("refusing to back up: the following mount source paths do not exist on the host: %s", strings.Join(missing, ", "))
	}

	for i := range run.Components {
		component := &run.Components[i]
		if component.VolumeDef == nil {
			continue
		}
		device := component.VolumeDef.DriverOpts["device"]
		if device == "" {
			continue
		}
		if err := checkNoOverlap(resolvedBackupLocation, filepath.Clean(device), "device path of volume "+component.VolumeName); err != nil {
			return fmt.Errorf("refusing to back up: %w", err)
		}
	}
	return nil
}

func (s *Service) runComposeLifecycle(ctx context.Context, stackName, command string, writer ProgressWriter) error {
	cmd, err := s.commandExec.ComposeCommand(ctx, stackName, command)
	if err != nil {
		return err
	}
	writer.WriteStdout(commandEcho("docker", cmd.Args[1:]))

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	done := make(chan error, 2)
	go func() {
		done <- streamLines(stdout, writer.WriteStdout)
	}()
	go func() {
		done <- streamLines(stderr, writer.WriteStderr)
	}()
	firstReadErr := <-done
	secondReadErr := <-done
	waitErr := cmd.Wait()
	if waitErr != nil {
		return waitErr
	}
	return errors.Join(firstReadErr, secondReadErr)
}

func firstLine(s string) string {
	if index := strings.IndexByte(s, '\n'); index >= 0 {
		return strings.TrimSpace(s[:index])
	}
	return strings.TrimSpace(s)
}
