package composeeditor

import (
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

type listEntry[T any] struct {
	same    func(*yaml.Node, T) bool
	related func(*yaml.Node, T) bool
	write   func(*yaml.Node, T) *yaml.Node
}

func editList[T any](node *yaml.Node, key string, wanted []T, entry listEntry[T]) {
	if len(wanted) == 0 {
		dropKey(node, key, yaml.SequenceNode)
		return
	}
	list := ownValue(node, key)
	if list == nil || list.Kind != yaml.SequenceNode {
		list = createSequenceNode()
		setKey(node, key, list)
	}
	if len(list.Content) == 0 {
		list.Style = 0
	}

	existing := list.Content
	taken := make([]bool, len(existing))
	result := make([]*yaml.Node, len(wanted))
	take := func(matches func(*yaml.Node, T) bool, value T) *yaml.Node {
		for i, candidate := range existing {
			if !taken[i] && matches(resolveAlias(candidate), value) {
				taken[i] = true
				return candidate
			}
		}
		return nil
	}
	for i, value := range wanted {
		result[i] = take(entry.same, value)
	}
	for i, value := range wanted {
		if result[i] != nil {
			continue
		}
		base := take(entry.related, value)
		if base != nil && base.Kind == yaml.AliasNode {
			base = cloneNode(resolveAlias(base))
		}
		result[i] = entry.write(base, value)
	}
	list.Content = result
}

func unrelated[T any](*yaml.Node, T) bool { return false }

func fieldMatches(node *yaml.Node, key, value string) bool {
	field := effectiveValue(node, key)
	return field == nil && value == "" || scalarMatches(field, value)
}

func sharesField(node *yaml.Node, key, value string) bool {
	return value != "" && fieldMatches(node, key, value)
}

func rewriteScalar(node *yaml.Node, value string) *yaml.Node {
	if node == nil || node.Kind != yaml.ScalarNode {
		return createScalarNode(value)
	}
	node.Value, node.Tag = value, "!!str"
	return node
}

func ownEntry(node *yaml.Node) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return createMappingNode()
	}
	flattenMerges(node)
	return node
}

func setStrings(node *yaml.Node, key string, values []string) {
	editList(node, key, values, listEntry[string]{
		same:    scalarMatches,
		related: unrelated[string],
		write:   func(_ *yaml.Node, value string) *yaml.Node { return createScalarNode(value) },
	})
}

func setServiceSecrets(serviceNode *yaml.Node, names []string) {
	editList(serviceNode, "secrets", names, listEntry[string]{
		same: func(node *yaml.Node, name string) bool {
			return scalarMatches(node, name) || sharesField(node, "source", name)
		},
		related: unrelated[string],
		write:   func(_ *yaml.Node, name string) *yaml.Node { return createScalarNode(name) },
	})
}

func setPorts(serviceNode *yaml.Node, ports []PortMapping) {
	editList(serviceNode, "ports", ports, listEntry[PortMapping]{same: isSamePort, related: isRelatedPort, write: writePort})
}

func shortPort(port PortMapping) string {
	short := port.Target
	if port.Published != "" || port.HostIP != "" {
		short = port.Published + ":" + short
	}
	if port.HostIP != "" {
		short = port.HostIP + ":" + short
	}
	if port.Protocol != "" && port.Protocol != "tcp" {
		short += "/" + port.Protocol
	}
	return short
}

func hasProtocol(node *yaml.Node, protocol string) bool {
	return fieldMatches(node, "protocol", protocol) ||
		(protocol == "" || protocol == "tcp") && (fieldMatches(node, "protocol", "") || fieldMatches(node, "protocol", "tcp"))
}

func isSamePort(node *yaml.Node, port PortMapping) bool {
	if node.Kind == yaml.ScalarNode {
		return strings.TrimSuffix(node.Value, "/tcp") == shortPort(port)
	}
	return fieldMatches(node, "target", port.Target) && fieldMatches(node, "published", port.Published) &&
		fieldMatches(node, "host_ip", port.HostIP) && hasProtocol(node, port.Protocol)
}

func isRelatedPort(node *yaml.Node, port PortMapping) bool {
	return sharesField(node, "target", port.Target) || sharesField(node, "published", port.Published)
}

func writePort(base *yaml.Node, port PortMapping) *yaml.Node {
	if base == nil {
		return createScalarNode(shortPort(port))
	}
	node := ownEntry(base)
	setScalar(node, "target", port.Target, "")
	setString(node, "published", port.Published)
	setString(node, "host_ip", port.HostIP)
	if !hasProtocol(node, port.Protocol) {
		setString(node, "protocol", port.Protocol)
	}
	return node
}

func setMounts(serviceNode *yaml.Node, mounts []VolumeMount) {
	editList(serviceNode, "volumes", mounts, listEntry[VolumeMount]{same: isSameMount, related: isRelatedMount, write: writeMount})
}

func splitMount(short string) (source, target string, options []string) {
	var parts []string
	depth, start := 0, 0
	for i := range len(short) {
		switch {
		case strings.HasPrefix(short[i:], "${"):
			depth++
		case short[i] == '}' && depth > 0:
			depth--
		case short[i] == ':' && depth == 0:
			parts = append(parts, short[start:i])
			start = i + 1
		}
	}
	parts = append(parts, short[start:])
	if len(parts) == 1 {
		return "", parts[0], nil
	}
	if len(parts) > 2 {
		options = strings.Split(strings.Join(parts[2:], ":"), ",")
	}
	return parts[0], parts[1], options
}

func isAnonymousMount(mount VolumeMount, target string) bool {
	return mount.Source == "" && mount.Target == target || mount.Source == target && mount.Target == ""
}

func isSameMount(node *yaml.Node, mount VolumeMount) bool {
	if node.Kind == yaml.ScalarNode {
		source, target, options := splitMount(node.Value)
		if mount.Type == "tmpfs" || slices.Contains(options, "ro") != mount.ReadOnly {
			return false
		}
		return source == "" && isAnonymousMount(mount, target) || source == mount.Source && target == mount.Target
	}
	return (mount.Type == "" || fieldMatches(node, "type", mount.Type)) &&
		fieldMatches(node, "source", mount.Source) && fieldMatches(node, "target", mount.Target) &&
		isTrue(effectiveValue(node, "read_only")) == mount.ReadOnly
}

func isRelatedMount(node *yaml.Node, mount VolumeMount) bool {
	if node.Kind == yaml.ScalarNode {
		source, target, _ := splitMount(node.Value)
		return mount.Type != "tmpfs" && (target == mount.Target || source != "" && source == mount.Source)
	}
	return sharesField(node, "target", mount.Target) || sharesField(node, "source", mount.Source)
}

func writeMount(base *yaml.Node, mount VolumeMount) *yaml.Node {
	if base != nil && base.Kind == yaml.MappingNode || mount.Type == "tmpfs" {
		return writeLongMount(ownEntry(base), mount)
	}
	short := mount.Target
	if mount.Source != "" {
		short = strings.TrimSuffix(mount.Source+":"+mount.Target, ":")
	}
	var options []string
	if base != nil {
		_, _, options = splitMount(base.Value)
		options = slices.DeleteFunc(options, func(option string) bool { return option == "ro" || option == "rw" })
	}
	if mount.ReadOnly {
		options = append(options, "ro")
	}
	if len(options) > 0 {
		short += ":" + strings.Join(options, ",")
	}
	return rewriteScalar(base, short)
}

func writeLongMount(node *yaml.Node, mount VolumeMount) *yaml.Node {
	if mount.Type != "" && !fieldMatches(node, "type", mount.Type) {
		setString(node, "type", mount.Type)
		for _, options := range []string{"bind", "volume", "tmpfs", "image"} {
			if options != mount.Type {
				deleteKey(node, options)
			}
		}
	}
	setString(node, "source", mount.Source)
	setString(node, "target", mount.Target)
	setBool(node, "read_only", mount.ReadOnly)
	return node
}

func setIpamPools(node *yaml.Node, pools []IpamPool) {
	editList(node, "config", pools, listEntry[IpamPool]{
		same: func(node *yaml.Node, pool IpamPool) bool {
			return fieldMatches(node, "subnet", pool.Subnet) && fieldMatches(node, "gateway", pool.Gateway) && fieldMatches(node, "ip_range", pool.IpRange)
		},
		related: func(node *yaml.Node, pool IpamPool) bool {
			return sharesField(node, "subnet", pool.Subnet)
		},
		write: func(base *yaml.Node, pool IpamPool) *yaml.Node {
			node := ownEntry(base)
			setString(node, "subnet", pool.Subnet)
			setString(node, "gateway", pool.Gateway)
			setString(node, "ip_range", pool.IpRange)
			return node
		},
	})
}

func setPlacementPreferences(node *yaml.Node, preferences []PlacementPreference) {
	editList(node, "preferences", preferences, listEntry[PlacementPreference]{
		same: func(node *yaml.Node, preference PlacementPreference) bool {
			return fieldMatches(node, "spread", preference.Spread)
		},
		related: unrelated[PlacementPreference],
		write: func(_ *yaml.Node, preference PlacementPreference) *yaml.Node {
			node := createMappingNode()
			setString(node, "spread", preference.Spread)
			return node
		},
	})
}
