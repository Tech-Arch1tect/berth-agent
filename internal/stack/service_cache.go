package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"github.com/tech-arch1tect/berth-agent/internal/stackstate"
	"go.uber.org/zap"
)

const modelRetryInterval = 10 * time.Second

const oneShotLabel = "berth.health.one-shot"

type ComposeModel struct {
	ProjectName string
	Services    []stackstate.ServiceSpec
	Labels      map[string]map[string]string
}

type ComposeModelCache struct {
	mu            sync.RWMutex
	models        map[string]ComposeModel
	failures      map[string]error
	attempts      map[string]time.Time
	stackLocation string
	commandExec   *docker.CommandExecutor
	logger        *logging.Logger
	watcher       *fsnotify.Watcher
	ctx           context.Context
	cancel        context.CancelFunc
}

type composeFileModel struct {
	Name     string                         `json:"name"`
	Services map[string]composeServiceModel `json:"services"`
}

type composeServiceModel struct {
	Profiles  []string                          `json:"profiles"`
	Labels    map[string]string                 `json:"labels"`
	DependsOn map[string]composeDependencyModel `json:"depends_on"`
}

type composeDependencyModel struct {
	Condition string `json:"condition"`
}

func NewComposeModelCache(stackLocation string, commandExec *docker.CommandExecutor, logger *logging.Logger) *ComposeModelCache {
	ctx, cancel := context.WithCancel(context.Background())

	return &ComposeModelCache{
		models:        make(map[string]ComposeModel),
		failures:      make(map[string]error),
		attempts:      make(map[string]time.Time),
		stackLocation: stackLocation,
		commandExec:   commandExec,
		logger:        logger.With(zap.String("component", "compose-model-cache")),
		ctx:           ctx,
		cancel:        cancel,
	}
}

func (c *ComposeModelCache) Start() error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("failed to create file watcher: %w", err)
	}
	c.watcher = watcher

	if err := c.loadAllStackModels(); err != nil {
		c.logger.Warn("Failed to load initial stack models", zap.Error(err))
	}

	if err := c.setupWatchers(); err != nil {
		return fmt.Errorf("failed to setup watchers: %w", err)
	}

	go c.watchLoop()

	return nil
}

func (c *ComposeModelCache) Stop() {
	if c.cancel != nil {
		c.cancel()
	}
	if c.watcher != nil {
		c.watcher.Close()
	}
}

func (c *ComposeModelCache) Model(stackName string) (ComposeModel, error) {
	c.mu.Lock()
	model, loaded := c.models[stackName]
	lastAttempt, attempted := c.attempts[stackName]
	retry := !loaded && (!attempted || time.Since(lastAttempt) >= modelRetryInterval)
	if retry {
		c.attempts[stackName] = time.Now()
	}
	failure := c.failures[stackName]
	c.mu.Unlock()

	if loaded {
		return model, nil
	}
	if !retry {
		return ComposeModel{}, failure
	}

	if err := c.loadStackModel(stackName); err != nil {
		return ComposeModel{}, err
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.models[stackName], c.failures[stackName]
}

func (c *ComposeModelCache) StackForProject(projectName string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for stackName, model := range c.models {
		if model.ProjectName == projectName {
			return stackName, true
		}
	}
	return "", false
}

func (c *ComposeModelCache) loadAllStackModels() error {
	entries, err := os.ReadDir(c.stackLocation)
	if err != nil {
		return fmt.Errorf("failed to read stack location: %w", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		_ = c.loadStackModel(entry.Name())
	}

	return nil
}

func (c *ComposeModelCache) loadStackModel(stackName string) error {
	stackPath := filepath.Join(c.stackLocation, stackName)

	c.mu.Lock()
	c.attempts[stackName] = time.Now()
	c.mu.Unlock()

	if _, err := docker.FindComposeFiles(stackPath); errors.Is(err, docker.ErrNoComposeFile) {
		c.mu.Lock()
		delete(c.models, stackName)
		delete(c.failures, stackName)
		c.mu.Unlock()
		return nil
	}

	model, err := c.loadComposeModel(stackName)
	if err != nil {
		c.mu.Lock()
		c.failures[stackName] = err
		c.mu.Unlock()
		c.logger.Warn("Failed to load compose model", zap.String("stack", stackName), zap.Error(err))
		return err
	}

	c.mu.Lock()
	c.models[stackName] = model
	delete(c.failures, stackName)
	c.mu.Unlock()

	c.logger.Info("Loaded compose model",
		zap.String("stack", stackName),
		zap.String("project", model.ProjectName),
		zap.Int("services", len(model.Services)))
	return nil
}

func (c *ComposeModelCache) loadComposeModel(stackName string) (ComposeModel, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd, err := c.commandExec.ComposeCommand(ctx, stackName, "config", "--format", "json")
	if err != nil {
		return ComposeModel{}, err
	}

	output, err := cmd.Output()
	if err != nil {
		return ComposeModel{}, fmt.Errorf("docker compose config failed: %w", err)
	}

	return parseComposeModel(output)
}

func parseComposeModel(output []byte) (ComposeModel, error) {
	var parsed composeFileModel
	if err := json.Unmarshal(output, &parsed); err != nil {
		return ComposeModel{}, fmt.Errorf("failed to parse compose config: %w", err)
	}

	awaitedToComplete := map[string]bool{}
	for _, definition := range parsed.Services {
		for dependency, condition := range definition.DependsOn {
			if condition.Condition == "service_completed_successfully" {
				awaitedToComplete[dependency] = true
			}
		}
	}

	model := ComposeModel{
		ProjectName: parsed.Name,
		Services:    []stackstate.ServiceSpec{},
		Labels:      map[string]map[string]string{},
	}
	for service, definition := range parsed.Services {
		model.Labels[service] = definition.Labels
		model.Services = append(model.Services, stackstate.ServiceSpec{
			Name:     service,
			OneShot:  awaitedToComplete[service] || definition.Labels[oneShotLabel] == "true",
			Optional: len(definition.Profiles) > 0,
		})
	}
	return model, nil
}

func (c *ComposeModelCache) setupWatchers() error {
	entries, err := os.ReadDir(c.stackLocation)
	if err != nil {
		return fmt.Errorf("failed to read stack location: %w", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		stackDir := filepath.Join(c.stackLocation, entry.Name())
		if err := c.watcher.Add(stackDir); err != nil {
			c.logger.Warn("Failed to watch stack directory", zap.String("path", stackDir), zap.Error(err))
		}
	}

	return c.watcher.Add(c.stackLocation)
}

func (c *ComposeModelCache) watchLoop() {
	for {
		select {
		case <-c.ctx.Done():
			return
		case event, ok := <-c.watcher.Events:
			if !ok {
				return
			}
			c.handleFileEvent(event)
		case err, ok := <-c.watcher.Errors:
			if !ok {
				return
			}
			c.logger.Warn("File watcher error", zap.Error(err))
		}
	}
}

func reloadsComposeModel(path string) bool {
	return strings.HasSuffix(path, ".yml") || strings.HasSuffix(path, ".yaml") || filepath.Base(path) == ".env"
}

func (c *ComposeModelCache) handleFileEvent(event fsnotify.Event) {
	if event.Op&fsnotify.Create == fsnotify.Create {
		if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
			if filepath.Dir(event.Name) == c.stackLocation {
				stackName := filepath.Base(event.Name)
				c.logger.Info("New stack directory created", zap.String("stack", stackName))

				if err := c.watcher.Add(event.Name); err != nil {
					c.logger.Warn("Failed to watch new stack directory", zap.String("path", event.Name), zap.Error(err))
				}

				go func() {
					time.Sleep(500 * time.Millisecond)
					_ = c.loadStackModel(stackName)
				}()
				return
			}
		}
	}

	if !reloadsComposeModel(event.Name) {
		return
	}

	stackDir := filepath.Dir(event.Name)
	stackName := filepath.Base(stackDir)

	expectedDir := filepath.Join(c.stackLocation, stackName)
	if stackDir != expectedDir {
		return
	}

	c.logger.Debug("Compose input changed", zap.String("path", event.Name), zap.String("event", event.Op.String()))

	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = c.loadStackModel(stackName)
	}()
}
