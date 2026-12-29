package composeeditor

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

func applyRenameServices(root *yaml.Node, renames map[string]string) error {
	servicesNode := findKey(root, "services")
	if servicesNode == nil {
		return fmt.Errorf("no services section found")
	}

	for oldName, newName := range renames {
		found := false
		for i := 0; i < len(servicesNode.Content); i += 2 {
			if servicesNode.Content[i].Value == oldName {
				for j := 0; j < len(servicesNode.Content); j += 2 {
					if servicesNode.Content[j].Value == newName {
						return fmt.Errorf("service already exists: %s", newName)
					}
				}
				servicesNode.Content[i].Value = newName
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("service not found: %s", oldName)
		}

		for i := 0; i < len(servicesNode.Content); i += 2 {
			serviceNode := servicesNode.Content[i+1]
			if serviceNode.Kind != yaml.MappingNode {
				continue
			}

			dependsOnNode := findKey(serviceNode, "depends_on")
			if dependsOnNode == nil {
				continue
			}

			switch dependsOnNode.Kind {
			case yaml.MappingNode:
				for j := 0; j < len(dependsOnNode.Content); j += 2 {
					if dependsOnNode.Content[j].Value == oldName {
						dependsOnNode.Content[j].Value = newName
					}
				}
			case yaml.SequenceNode:
				for j := 0; j < len(dependsOnNode.Content); j++ {
					if dependsOnNode.Content[j].Value == oldName {
						dependsOnNode.Content[j].Value = newName
					}
				}
			}
		}
	}

	return nil
}

func applyDeleteServices(root *yaml.Node, deletes []string) error {
	servicesNode := findKey(root, "services")
	if servicesNode == nil {
		return fmt.Errorf("no services section found")
	}

	for _, serviceName := range deletes {
		deleteKey(servicesNode, serviceName)
	}

	return nil
}

func applyAddServices(root *yaml.Node, services map[string]NewServiceConfig) error {
	servicesNode := findKey(root, "services")
	if servicesNode == nil || servicesNode.Kind != yaml.MappingNode {
		servicesNode = createMappingNode()
		setKey(root, "services", servicesNode)
	}

	for _, name := range sortedKeys(services) {
		if findKey(servicesNode, name) != nil {
			return fmt.Errorf("service already exists: %s", name)
		}
		setKey(servicesNode, name, buildNewServiceNode(services[name]))
	}

	return nil
}

func buildNewServiceNode(cfg NewServiceConfig) *yaml.Node {
	node := createMappingNode()
	setString(node, "image", cfg.Image)
	setPorts(node, cfg.Ports)
	setStringMap(node, "environment", cfg.Environment)
	setMounts(node, cfg.Volumes)
	setString(node, "restart", cfg.Restart)
	return node
}
