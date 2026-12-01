package backup

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/docker/docker/api/types/mount"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
)

func (s *Service) helperImage(ctx context.Context) (string, error) {
	return s.dockerClient.HelperImage(ctx, s.cfg.BackupHelperImage)
}

func (s *Service) repoHostPath(stackName string) string {
	return filepath.Join(s.cfg.BackupLocation, stackName)
}

func repoMount(repoHostPath string, readOnly bool) mount.Mount {
	return mount.Mount{
		Type:     mount.TypeBind,
		Source:   repoHostPath,
		Target:   helperRepoPath,
		ReadOnly: readOnly,
		BindOptions: &mount.BindOptions{
			CreateMountpoint: true,
		},
	}
}

func componentSourceMount(c Component) (mount.Mount, error) {
	target := componentSourceMountPath(c)
	switch c.Kind {
	case KindStackDirectory, KindBindMount, KindSecrets:
		return mount.Mount{Type: mount.TypeBind, Source: c.SourcePath, Target: target, ReadOnly: true}, nil
	case KindVolume, KindAnonymousVolume:
		if c.VolumeName == "" {
			return mount.Mount{}, fmt.Errorf("component %s has no resolved volume name", c.ID)
		}
		return mount.Mount{Type: mount.TypeVolume, Source: c.VolumeName, Target: target, ReadOnly: true}, nil
	default:
		return mount.Mount{}, fmt.Errorf("component %s has unsupported kind %s", c.ID, c.Kind)
	}
}

func (s *Service) helperLabels(stackName, runID string) map[string]string {
	return map[string]string{
		"berth.backup.stack": stackName,
		"berth.backup.run":   runID,
	}
}

func (s *Service) runResticStreaming(ctx context.Context, image, stackName, runID, password string, spec *S3Repository, args []string, mounts []mount.Mount, stdoutLine, stderrLine func(string)) (int, error) {
	if password == "" {
		return 0, fmt.Errorf("no backup password was provided for this operation; backups must be enabled and given an encryption password in this server's settings in berth")
	}

	container := docker.ContainerRunSpec{
		Image:      image,
		Entrypoint: []string{"restic"},
		Cmd:        args,
		Env:        resticEnv(password, spec),
		Mounts:     mountsForRepository(mounts, spec),
		Labels:     s.helperLabels(stackName, runID),
	}

	stdoutReader, stdoutWriter := io.Pipe()
	stderrReader, stderrWriter := io.Pipe()

	redactor := newSecretRedactor(password, spec)
	done := make(chan error, 2)
	go func() {
		done <- streamLines(stdoutReader, redactedLineHandler(redactor, stdoutLine))
	}()
	go func() {
		done <- streamLines(stderrReader, redactedLineHandler(redactor, stderrLine))
	}()

	exitCode, runErr := s.dockerClient.RunContainer(ctx, container, stdoutWriter, stderrWriter)
	stdoutWriter.Close()
	stderrWriter.Close()
	firstReadErr := <-done
	secondReadErr := <-done
	if runErr != nil {
		return exitCode, runErr
	}
	return exitCode, errors.Join(firstReadErr, secondReadErr)
}

type bufferedResticResult struct {
	exitCode int
	output   string
}

func (s *Service) runResticBuffered(ctx context.Context, image, stackName, runID, password string, spec *S3Repository, args []string, mounts []mount.Mount) (bufferedResticResult, error) {
	var buffer bytes.Buffer
	appendLine := bufferedLineAppender(&buffer)
	exitCode, err := s.runResticStreaming(ctx, image, stackName, runID, password, spec, args, mounts, appendLine, appendLine)
	return bufferedResticResult{exitCode: exitCode, output: strings.TrimSpace(buffer.String())}, err
}

func bufferedLineAppender(buffer *bytes.Buffer) func(string) {
	var bufferMu sync.Mutex
	return func(line string) {
		bufferMu.Lock()
		defer bufferMu.Unlock()
		buffer.WriteString(line)
		buffer.WriteByte('\n')
	}
}

func redactedLineHandler(redactor *secretRedactor, next func(string)) func(string) {
	return func(line string) {
		next(redactor.line(line))
	}
}

func mountsForRepository(mounts []mount.Mount, spec *S3Repository) []mount.Mount {
	if spec == nil {
		return mounts
	}
	kept := make([]mount.Mount, 0, len(mounts))
	for _, m := range mounts {
		if m.Target == helperRepoPath {
			continue
		}
		kept = append(kept, m)
	}
	return kept
}

func commandEcho(name string, args []string) string {
	return "Running: " + name + " " + strings.Join(args, " ")
}

func streamLines(reader io.ReadCloser, handle func(string)) error {
	defer reader.Close()
	buffered := bufio.NewReader(reader)
	for {
		line, err := buffered.ReadString('\n')
		if len(line) > 0 {
			if line[len(line)-1] == '\n' {
				line = line[:len(line)-1]
			}
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			handle(line)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
