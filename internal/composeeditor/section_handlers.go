package composeeditor

import (
	"gopkg.in/yaml.v3"
)

func applyNamedChanges[T any](root *yaml.Node, key string, changes map[string]*T, apply func(*yaml.Node, T)) {
	if len(changes) == 0 {
		return
	}
	editMapping(root, key, func(section *yaml.Node) {
		for _, name := range sortedKeys(changes) {
			if changes[name] == nil {
				deleteKey(section, name)
				continue
			}
			editEntry(section, name, func(entry *yaml.Node) { apply(entry, *changes[name]) })
		}
	})
}

func applyNetworkConfig(node *yaml.Node, cfg NetworkConfig) {
	applyVolumeConfig(node, VolumeConfig{Driver: cfg.Driver, DriverOpts: cfg.DriverOpts, External: cfg.External, Name: cfg.Name, Labels: cfg.Labels})
	editMapping(node, "ipam", func(node *yaml.Node) {
		ipam := valueOrZero(cfg.Ipam)
		setString(node, "driver", ipam.Driver)
		setIpamPools(node, ipam.Config)
	})
}

func applyVolumeConfig(node *yaml.Node, cfg VolumeConfig) {
	setString(node, "driver", cfg.Driver)
	setStringMap(node, "driver_opts", cfg.DriverOpts)
	setBool(node, "external", cfg.External)
	setString(node, "name", cfg.Name)
	setStringMap(node, "labels", cfg.Labels)
}

func applySecretConfig(node *yaml.Node, cfg SecretConfig) {
	setString(node, "file", cfg.File)
	setString(node, "environment", cfg.Environment)
	setBool(node, "external", cfg.External)
	setString(node, "name", cfg.Name)
}

func applyConfigConfig(node *yaml.Node, cfg ConfigConfig) {
	applySecretConfig(node, SecretConfig(cfg))
}
