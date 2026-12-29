package composeeditor

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

func findKey(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func setKey(node *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			node.Content[i+1] = value
			return
		}
	}
	if len(node.Content) == 0 {
		node.Style = 0
	}
	node.Content = append(node.Content, createScalarNode(key), value)
}

func deleteKey(node *yaml.Node, key string) {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			node.Content = slices.Delete(node.Content, i, i+2)
			return
		}
	}
}

func resolveAlias(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node
}

func isMergeKey(node *yaml.Node) bool {
	return node.Value == "<<" && node.ShortTag() == "!!merge"
}

func mergeSources(value *yaml.Node) []*yaml.Node {
	value = resolveAlias(value)
	if value.Kind == yaml.SequenceNode {
		return value.Content
	}
	return []*yaml.Node{value}
}

func effectiveValue(node *yaml.Node, key string) *yaml.Node {
	node = resolveAlias(node)
	if value := findKey(node, key); value != nil {
		return resolveAlias(value)
	}
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if !isMergeKey(node.Content[i]) {
			continue
		}
		for _, source := range mergeSources(node.Content[i+1]) {
			if value := effectiveValue(source, key); value != nil {
				return value
			}
		}
	}
	return nil
}

func cloneNode(node *yaml.Node) *yaml.Node {
	cloned := *node
	cloned.Anchor = ""
	cloned.Content = make([]*yaml.Node, len(node.Content))
	for i, child := range node.Content {
		cloned.Content[i] = cloneNode(child)
	}
	return &cloned
}

func ownValue(node *yaml.Node, key string) *yaml.Node {
	if value := findKey(node, key); value != nil && value.Kind != yaml.AliasNode {
		return value
	}
	inherited := effectiveValue(node, key)
	if inherited == nil {
		return nil
	}
	own := cloneNode(inherited)
	setKey(node, key, own)
	return own
}

func flattenMerges(node *yaml.Node) {
	for i := 0; i+1 < len(node.Content); {
		if !isMergeKey(node.Content[i]) {
			i += 2
			continue
		}
		sources := mergeSources(node.Content[i+1])
		node.Content = slices.Delete(node.Content, i, i+2)
		for _, source := range sources {
			inherited := cloneNode(resolveAlias(source))
			flattenMerges(inherited)
			for j := 0; j+1 < len(inherited.Content); j += 2 {
				if findKey(node, inherited.Content[j].Value) == nil {
					node.Content = append(node.Content, inherited.Content[j], inherited.Content[j+1])
				}
			}
		}
	}
}

func dropKey(node *yaml.Node, key string, empty yaml.Kind) {
	deleteKey(node, key)
	if effectiveValue(node, key) != nil {
		setKey(node, key, &yaml.Node{Kind: empty})
	}
}

func editMapping(node *yaml.Node, key string, edit func(*yaml.Node)) {
	before := findKey(node, key)
	wasEmpty := before != nil && resolveAlias(before).Kind != yaml.SequenceNode && len(resolveAlias(before).Content) == 0

	mapping := ownValue(node, key)
	if mapping == nil || mapping.Kind == yaml.ScalarNode {
		mapping = createMappingNode()
		setKey(node, key, mapping)
	}
	if mapping.Kind == yaml.SequenceNode {
		mapping.Kind, mapping.Tag, mapping.Style = yaml.MappingNode, "", 0
		mapping.Content = convertSequenceContent(mapping.Content, "=")
	}
	flattenMerges(mapping)
	edit(mapping)

	if len(mapping.Content) > 0 {
		return
	}
	if wasEmpty {
		setKey(node, key, before)
	} else {
		dropKey(node, key, yaml.MappingNode)
	}
}

func editEntry(node *yaml.Node, name string, edit func(*yaml.Node)) {
	editMapping(node, name, edit)
	if findKey(node, name) == nil {
		setKey(node, name, createNullNode())
	}
}

func scalarMatches(node *yaml.Node, value string) bool {
	node = resolveAlias(node)
	if node == nil || node.Kind != yaml.ScalarNode {
		return false
	}
	if node.ShortTag() == "!!null" {
		return value == ""
	}
	if node.Value == value {
		return true
	}
	var decoded any
	if err := node.Decode(&decoded); err != nil {
		return false
	}
	encoded, err := json.Marshal(decoded)
	return err == nil && strings.Trim(string(encoded), `"`) == value
}

func setScalar(node *yaml.Node, key, value, tag string) {
	existing := findKey(node, key)
	if scalarMatches(existing, value) {
		return
	}
	if existing == nil || existing.Kind != yaml.ScalarNode {
		setKey(node, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value})
		return
	}
	existing.Value, existing.Tag = value, tag
	if tag == "!!int" || tag == "!!float" || tag == "!!bool" {
		existing.Style = 0
	}
}

func setString(node *yaml.Node, key, value string) {
	if value == "" {
		deleteKey(node, key)
		return
	}
	setScalar(node, key, value, "!!str")
}

func setNumber(node *yaml.Node, key, value, tag string) {
	switch {
	case value != "" && value != "0":
		setScalar(node, key, value, tag)
	case !scalarMatches(findKey(node, key), "0"):
		deleteKey(node, key)
	}
}

func isTrue(node *yaml.Node) bool {
	if node == nil {
		return false
	}
	var value bool
	return node.Kind == yaml.MappingNode || node.Decode(&value) == nil && value
}

func setBool(node *yaml.Node, key string, value bool) {
	if isTrue(effectiveValue(node, key)) == value {
		return
	}
	if !value {
		deleteKey(node, key)
	}
	if isTrue(effectiveValue(node, key)) != value {
		setScalar(node, key, map[bool]string{true: "true", false: "false"}[value], "!!bool")
	}
}

func setStringMap(node *yaml.Node, key string, values map[string]string) {
	if len(values) == 0 {
		dropKey(node, key, yaml.MappingNode)
		return
	}
	editMapping(node, key, func(mapping *yaml.Node) {
		keepKeys(mapping, values)
		for _, name := range sortedKeys(values) {
			setScalar(mapping, name, values[name], "!!str")
		}
	})
}

func applyKeyValueChanges(node *yaml.Node, key string, changes map[string]*string) {
	editMapping(node, key, func(mapping *yaml.Node) {
		for _, name := range sortedKeys(changes) {
			if changes[name] == nil {
				deleteKey(mapping, name)
			} else {
				setScalar(mapping, name, *changes[name], "!!str")
			}
		}
	})
}

func keepKeys[T any](mapping *yaml.Node, wanted map[string]T) {
	for i := 0; i+1 < len(mapping.Content); {
		if _, ok := wanted[mapping.Content[i].Value]; ok {
			i += 2
		} else {
			mapping.Content = slices.Delete(mapping.Content, i, i+2)
		}
	}
}

func sortedKeys[T any](values map[string]T) []string {
	return slices.Sorted(maps.Keys(values))
}

func createMappingNode() *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode}
}

func createSequenceNode() *yaml.Node {
	return &yaml.Node{Kind: yaml.SequenceNode}
}

func createScalarNode(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func createNullNode() *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null"}
}

func convertSequenceContent(content []*yaml.Node, separator string) []*yaml.Node {
	var result []*yaml.Node
	for _, item := range content {
		name, value, found := strings.Cut(resolveAlias(item).Value, separator)
		keyNode, valueNode := createScalarNode(name), createNullNode()
		if found {
			valueNode = createScalarNode(value)
		}
		keyNode.HeadComment, valueNode.LineComment = item.HeadComment, item.LineComment
		result = append(result, keyNode, valueNode)
	}
	return result
}
