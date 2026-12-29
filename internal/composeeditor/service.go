package composeeditor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.uber.org/zap"
	"gopkg.in/yaml.v3"
)

var (
	ErrStackNotFound  = errors.New("stack not found")
	ErrInvalidCompose = errors.New("invalid compose change")
)

type Service struct {
	stackLocation string
	logger        *logging.Logger
}

func NewService(cfg *config.Config, logger *logging.Logger) *Service {
	return &Service{
		stackLocation: cfg.StackLocation,
		logger:        logger,
	}
}

func (s *Service) openStack(stackName string) (*os.Root, string, error) {
	stackPath := filepath.Join(s.stackLocation, stackName)

	if _, err := os.Stat(stackPath); os.IsNotExist(err) {
		return nil, "", fmt.Errorf("%w: %s", ErrStackNotFound, stackName)
	}

	root, err := os.OpenRoot(stackPath)
	if err != nil {
		return nil, "", fmt.Errorf("failed to open stack directory: %w", err)
	}
	return root, stackPath, nil
}

func (s *Service) GetComposeConfig(ctx context.Context, stackName string) (*RawComposeConfig, error) {
	root, stackPath, err := s.openStack(stackName)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	composeName, err := s.findComposeFile(stackPath)
	if err != nil {
		return nil, fmt.Errorf("failed to find compose file: %w", err)
	}

	s.logger.Debug("reading compose file",
		zap.String("stack", stackName),
		zap.String("file", composeName),
	)

	content, err := root.ReadFile(composeName)
	if err != nil {
		return nil, fmt.Errorf("failed to read compose file: %w", err)
	}

	var rawConfig map[string]any
	if err := yaml.Unmarshal(content, &rawConfig); err != nil {
		return nil, fmt.Errorf("failed to parse compose file: %w", err)
	}

	result := &RawComposeConfig{
		ComposeFile: composeName,
	}

	if services, ok := rawConfig["services"].(map[string]any); ok {
		result.Services = services
	}
	if networks, ok := rawConfig["networks"].(map[string]any); ok {
		result.Networks = networks
	}
	if volumes, ok := rawConfig["volumes"].(map[string]any); ok {
		result.Volumes = volumes
	}
	if secrets, ok := rawConfig["secrets"].(map[string]any); ok {
		result.Secrets = secrets
	}
	if configs, ok := rawConfig["configs"].(map[string]any); ok {
		result.Configs = configs
	}

	return result, nil
}

func (s *Service) findComposeFile(stackPath string) (string, error) {
	files, err := docker.FindComposeFiles(stackPath)
	if err != nil {
		return "", err
	}
	return files.Main, nil
}

func (s *Service) UpdateCompose(ctx context.Context, stackName string, changes ComposeChanges) error {
	root, stackPath, err := s.openStack(stackName)
	if err != nil {
		return err
	}
	defer root.Close()

	composeName, _, modifiedYaml, err := s.renderChanges(root, stackPath, changes)
	if err != nil {
		return err
	}

	s.logger.Debug("updating compose file",
		zap.String("stack", stackName),
		zap.String("file", composeName),
	)

	if err := root.WriteFile(composeName, []byte(modifiedYaml), 0644); err != nil {
		return fmt.Errorf("failed to write compose file: %w", err)
	}

	return nil
}

func (s *Service) PreviewCompose(ctx context.Context, stackName string, changes ComposeChanges) (originalYaml, modifiedYaml string, err error) {
	root, stackPath, err := s.openStack(stackName)
	if err != nil {
		return "", "", err
	}
	defer root.Close()

	_, originalYaml, modifiedYaml, err = s.renderChanges(root, stackPath, changes)
	return originalYaml, modifiedYaml, err
}

func (s *Service) renderChanges(root *os.Root, stackPath string, changes ComposeChanges) (composeName, originalYaml, modifiedYaml string, err error) {
	composeName, err = s.findComposeFile(stackPath)
	if err != nil {
		return "", "", "", fmt.Errorf("failed to find compose file: %w", err)
	}

	content, err := root.ReadFile(composeName)
	if err != nil {
		return "", "", "", fmt.Errorf("failed to read compose file: %w", err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return "", "", "", fmt.Errorf("failed to parse compose file: %w", err)
	}

	if err := applyChanges(&doc, changes); err != nil {
		return "", "", "", fmt.Errorf("%w: %s", ErrInvalidCompose, err.Error())
	}

	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(&doc); err != nil {
		return "", "", "", fmt.Errorf("failed to encode yaml: %w", err)
	}
	encoder.Close()

	modifiedYaml = addBlankLinesBetweenSections(buf.String())

	if err := s.validateComposeYaml(stackPath, composeName, modifiedYaml); err != nil {
		return "", "", "", err
	}

	return composeName, string(content), modifiedYaml, nil
}

var serviceDefRegex = regexp.MustCompile(`(?m)^  [a-zA-Z][a-zA-Z0-9_-]*:\s*$`)

func addBlankLinesBetweenSections(yaml string) string {
	var result []string
	inServices, seenSection, seenService := false, false, false
	separate := func() {
		at := len(result)
		for at > 0 && strings.HasPrefix(strings.TrimSpace(result[at-1]), "#") {
			at--
		}
		result = append(result[:at], append([]string{""}, result[at:]...)...)
	}

	for _, line := range strings.Split(yaml, "\n") {
		if len(line) > 0 && line[0] != ' ' && line[0] != '#' && line[0] != '-' {
			if seenSection {
				separate()
			}
			seenSection = true
			inServices = strings.HasPrefix(line, "services:")
			seenService = false
		} else if inServices && serviceDefRegex.MatchString(line) {
			if seenService {
				separate()
			}
			seenService = true
		}
		result = append(result, line)
	}

	return strings.Join(result, "\n")
}

func applyChanges(doc *yaml.Node, changes ComposeChanges) error {
	root := doc
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		root = doc.Content[0]
	}

	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("invalid compose document structure")
	}

	existing, added := make(map[string]ServiceChanges), make(map[string]ServiceChanges)
	for name, change := range changes.ServiceChanges {
		if _, isNew := changes.AddServices[name]; isNew {
			added[name] = change
		} else {
			existing[name] = change
		}
	}

	if len(existing) > 0 {
		if err := applyServiceChanges(root, existing); err != nil {
			return err
		}
	}
	applyNamedChanges(root, "networks", changes.NetworkChanges, applyNetworkConfig)
	applyNamedChanges(root, "volumes", changes.VolumeChanges, applyVolumeConfig)
	applyNamedChanges(root, "secrets", changes.SecretChanges, applySecretConfig)
	applyNamedChanges(root, "configs", changes.ConfigChanges, applyConfigConfig)
	if changes.RenameServices != nil {
		if err := applyRenameServices(root, changes.RenameServices); err != nil {
			return err
		}
	}
	if changes.DeleteServices != nil {
		if err := applyDeleteServices(root, changes.DeleteServices); err != nil {
			return err
		}
	}
	if changes.AddServices != nil {
		if err := applyAddServices(root, changes.AddServices); err != nil {
			return err
		}
	}
	if len(added) > 0 {
		if err := applyServiceChanges(root, added); err != nil {
			return err
		}
	}

	return nil
}

func applyServiceChanges(root *yaml.Node, serviceChanges map[string]ServiceChanges) error {
	servicesNode := findKey(root, "services")
	if servicesNode == nil {
		return fmt.Errorf("no services section found")
	}

	for _, serviceName := range sortedKeys(serviceChanges) {
		serviceNode := ownValue(servicesNode, serviceName)
		if serviceNode == nil || serviceNode.Kind != yaml.MappingNode {
			return fmt.Errorf("service not found: %s", serviceName)
		}

		svcChanges := serviceChanges[serviceName]
		if svcChanges.Image != nil {
			setString(serviceNode, "image", *svcChanges.Image)
		}
		if svcChanges.Restart != nil {
			setString(serviceNode, "restart", *svcChanges.Restart)
		}
		if svcChanges.Ports != nil {
			setPorts(serviceNode, *svcChanges.Ports)
		}
		if svcChanges.Environment != nil {
			applyKeyValueChanges(serviceNode, "environment", svcChanges.Environment)
		}
		if svcChanges.Volumes != nil {
			setMounts(serviceNode, *svcChanges.Volumes)
		}
		if svcChanges.Command != nil {
			setKey(serviceNode, "command", buildCommandNode(svcChanges.Command.Values))
		}
		if svcChanges.Entrypoint != nil {
			setKey(serviceNode, "entrypoint", buildCommandNode(svcChanges.Entrypoint.Values))
		}
		if svcChanges.Labels != nil {
			applyKeyValueChanges(serviceNode, "labels", svcChanges.Labels)
		}
		if svcChanges.DependsOn != nil {
			applyDependsOn(serviceNode, *svcChanges.DependsOn)
		}
		if svcChanges.Healthcheck != nil {
			applyHealthcheck(serviceNode, svcChanges.Healthcheck)
		}
		if svcChanges.Init != nil {
			setBool(serviceNode, "init", *svcChanges.Init)
		}
		if svcChanges.Deploy != nil {
			applyDeploy(serviceNode, svcChanges.Deploy)
		}
		if svcChanges.Build != nil {
			applyBuild(serviceNode, svcChanges.Build)
		}
		if svcChanges.Networks != nil {
			applyServiceNetworks(serviceNode, *svcChanges.Networks)
		}
		if svcChanges.Secrets != nil {
			setServiceSecrets(serviceNode, *svcChanges.Secrets)
		}
	}

	return nil
}
