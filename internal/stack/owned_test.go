package stack

import (
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/docker"
)

func TestStackResourcesAreSelectedByOwnershipNotName(t *testing.T) {
	declared := declaredNetworkNames(map[string]Network{
		"default": {Name: "default", resolvedName: "zabbix_default"},
		"proxy":   {Name: "proxy", resolvedName: "proxy", External: true},
	})
	labels := func(project, key string) map[string]string {
		return map[string]string{docker.LabelComposeProject: project, labelComposeNetwork: key}
	}

	for _, test := range []struct {
		name    string
		object  string
		labels  map[string]string
		wantKey string
		owned   bool
	}{
		{"own default network", "zabbix_default", labels("zabbix", "default"), "default", true},
		{"own network created by compose", "zabbix_backend", labels("zabbix", "backend"), "backend", true},
		{"declared external network", "proxy", nil, "proxy", true},
		{"another stack whose name contains ours", "zabbix-secrets_default", labels("zabbix-secrets", "default"), "", false},
		{"another stack named with our prefix", "zabbix_old_default", labels("zabbix_old", "default"), "", false},
		{"named like ours but labelled for another project", "zabbix_cache", labels("other", "cache"), "", false},
		{"unlabelled object named like ours", "zabbix_manual", nil, "", false},
	} {
		key, owned := ownedResourceKey(test.object, test.labels, "zabbix", labelComposeNetwork, declared)
		if owned != test.owned || key != test.wantKey {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", test.name, key, owned, test.wantKey, test.owned)
		}
	}
}
