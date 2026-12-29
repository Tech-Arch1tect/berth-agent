package composeeditor

import (
	"strconv"

	"gopkg.in/yaml.v3"
)

func buildCommandNode(values []string) *yaml.Node {
	if len(values) == 0 {
		return createNullNode()
	}
	if len(values) == 1 {
		return createScalarNode(values[0])
	}
	node := createSequenceNode()
	for _, v := range values {
		node.Content = append(node.Content, createScalarNode(v))
	}
	return node
}

func valueOrZero[T any](value *T) T {
	if value == nil {
		var zero T
		return zero
	}
	return *value
}

func formatInt(value *int) string {
	if value == nil {
		return ""
	}
	return strconv.Itoa(*value)
}

func setOptionalInt(node *yaml.Node, key string, value *int) {
	if value == nil {
		deleteKey(node, key)
		return
	}
	setScalar(node, key, formatInt(value), "!!int")
}

func applyDependsOn(serviceNode *yaml.Node, deps map[string]DependsOnConfig) {
	if len(deps) == 0 {
		dropKey(serviceNode, "depends_on", yaml.MappingNode)
		return
	}
	editMapping(serviceNode, "depends_on", func(node *yaml.Node) {
		keepKeys(node, deps)
		for _, name := range sortedKeys(deps) {
			editEntry(node, name, func(entry *yaml.Node) {
				condition := deps[name].Condition
				if condition == "" && findKey(entry, "condition") == nil {
					condition = "service_started"
				}
				if condition != "" {
					setString(entry, "condition", condition)
				}
				setBool(entry, "restart", deps[name].Restart)
				if deps[name].Required {
					setBool(entry, "required", true)
				}
			})
		}
	})
}

func healthcheckIsEmpty(hc *HealthcheckConfig) bool {
	return len(hc.Test) == 0 && hc.Interval == "" && hc.Timeout == "" && hc.Retries == nil &&
		hc.StartPeriod == "" && hc.StartInterval == "" && !hc.Disable
}

func applyHealthcheck(serviceNode *yaml.Node, hc *HealthcheckConfig) {
	if healthcheckIsEmpty(hc) {
		dropKey(serviceNode, "healthcheck", yaml.MappingNode)
		return
	}
	editMapping(serviceNode, "healthcheck", func(node *yaml.Node) {
		if len(hc.Test) != 2 || hc.Test[0] != "CMD-SHELL" || !scalarMatches(findKey(node, "test"), hc.Test[1]) {
			setStrings(node, "test", hc.Test)
		}
		setString(node, "interval", hc.Interval)
		setString(node, "timeout", hc.Timeout)
		if hc.Retries == nil {
			deleteKey(node, "retries")
		} else {
			setScalar(node, "retries", strconv.FormatUint(*hc.Retries, 10), "!!int")
		}
		setString(node, "start_period", hc.StartPeriod)
		setString(node, "start_interval", hc.StartInterval)
		setBool(node, "disable", hc.Disable)
	})
}

func applyDeploy(serviceNode *yaml.Node, deploy *DeployConfig) {
	editMapping(serviceNode, "deploy", func(node *yaml.Node) {
		setString(node, "mode", valueOrZero(deploy.Mode))
		setOptionalInt(node, "replicas", deploy.Replicas)
		editMapping(node, "resources", func(node *yaml.Node) {
			resources := valueOrZero(deploy.Resources)
			applyResourceLimits(node, "limits", resources.Limits)
			applyResourceLimits(node, "reservations", resources.Reservations)
		})
		editMapping(node, "restart_policy", func(node *yaml.Node) {
			policy := valueOrZero(deploy.RestartPolicy)
			setString(node, "condition", policy.Condition)
			setString(node, "delay", policy.Delay)
			setOptionalInt(node, "max_attempts", policy.MaxAttempts)
			setString(node, "window", policy.Window)
		})
		editMapping(node, "placement", func(node *yaml.Node) {
			placement := valueOrZero(deploy.Placement)
			setStrings(node, "constraints", placement.Constraints)
			setPlacementPreferences(node, placement.Preferences)
		})
		applyUpdateRollback(node, "update_config", deploy.UpdateConfig)
		applyUpdateRollback(node, "rollback_config", deploy.RollbackConfig)
	})
}

func applyResourceLimits(resourcesNode *yaml.Node, key string, limits *ResourceLimits) {
	editMapping(resourcesNode, key, func(node *yaml.Node) {
		wanted := valueOrZero(limits)
		setString(node, "cpus", wanted.CPUs)
		setString(node, "memory", wanted.Memory)
	})
}

func applyUpdateRollback(deployNode *yaml.Node, key string, config *UpdateRollbackConfig) {
	editMapping(deployNode, key, func(node *yaml.Node) {
		wanted := valueOrZero(config)
		setOptionalInt(node, "parallelism", wanted.Parallelism)
		setString(node, "delay", wanted.Delay)
		setString(node, "failure_action", wanted.FailureAction)
		setString(node, "monitor", wanted.Monitor)
		setNumber(node, "max_failure_ratio", strconv.FormatFloat(wanted.MaxFailureRatio, 'g', -1, 64), "!!float")
		setString(node, "order", wanted.Order)
	})
}

func applyBuild(serviceNode *yaml.Node, build *BuildConfig) {
	if path := effectiveValue(serviceNode, "build"); path != nil && path.Kind == yaml.ScalarNode && path.Value != "" {
		node := createMappingNode()
		setString(node, "context", path.Value)
		setKey(serviceNode, "build", node)
	}
	editMapping(serviceNode, "build", func(node *yaml.Node) {
		if build.Context != "" {
			setString(node, "context", build.Context)
		}
		setString(node, "dockerfile", build.Dockerfile)
		setString(node, "target", build.Target)
		setStringMap(node, "args", build.Args)
		setStrings(node, "cache_from", build.CacheFrom)
		setStrings(node, "cache_to", build.CacheTo)
		setStrings(node, "platforms", build.Platforms)
	})
}

func applyServiceNetworks(serviceNode *yaml.Node, networks map[string]*ServiceNetworkConfig) {
	if len(networks) == 0 {
		dropKey(serviceNode, "networks", yaml.MappingNode)
		return
	}
	editMapping(serviceNode, "networks", func(node *yaml.Node) {
		keepKeys(node, networks)
		for _, name := range sortedKeys(networks) {
			editEntry(node, name, func(entry *yaml.Node) {
				cfg := valueOrZero(networks[name])
				setStrings(entry, "aliases", cfg.Aliases)
				setString(entry, "ipv4_address", cfg.Ipv4Address)
				setString(entry, "ipv6_address", cfg.Ipv6Address)
				setNumber(entry, "priority", strconv.Itoa(cfg.Priority), "!!int")
			})
		}
	})
}
