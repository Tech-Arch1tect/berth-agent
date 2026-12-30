package stack

import (
	"cmp"
	"slices"
	"testing"

	dockercontainer "github.com/docker/docker/api/types/container"
	"github.com/tech-arch1tect/berth-agent/internal/stackstate"
)

func TestComposeModelKeepsTheLabelsOfEachService(t *testing.T) {
	model, err := parseComposeModel([]byte(`{"name":"app","services":{
		"web":{"labels":{"traefik.enable":"true"}},
		"db":{}
	}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := model.Labels["web"]["traefik.enable"]; got != "true" {
		t.Errorf("web label = %q, want true", got)
	}
	if got := model.Labels["db"]; len(got) != 0 {
		t.Errorf("db labels = %v, want none", got)
	}
}

func TestPortsKeepTheAddressTheyAreBoundTo(t *testing.T) {
	got := portsFrom([]dockercontainer.Port{
		{PrivatePort: 443, Type: "tcp"},
		{IP: "::", PrivatePort: 80, PublicPort: 8080, Type: "tcp"},
		{IP: "127.0.0.1", PrivatePort: 80, PublicPort: 8080, Type: "tcp"},
	})
	want := []Port{
		{Private: 80, Public: 8080, HostIP: "127.0.0.1", Type: "tcp"},
		{Private: 80, Public: 8080, HostIP: "::", Type: "tcp"},
		{Private: 443, Type: "tcp"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("ports = %+v, want %+v", got, want)
	}
}

func TestComposeModelMarksOneShotAndOptionalServices(t *testing.T) {
	output := []byte(`{"name":"app","services":{
		"migrate":{},
		"seed":{"labels":{"berth.health.one-shot":"true"}},
		"cache":{"labels":{"berth.health.one-shot":"false"}},
		"db":{},
		"debug":{"profiles":["debug"]},
		"web":{"depends_on":{
			"migrate":{"condition":"service_completed_successfully","required":true},
			"db":{"condition":"service_healthy","required":true},
			"cache":{"condition":"service_started","required":true}
		}}
	}}`)

	model, err := parseComposeModel(output)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(model.Services, func(a, b stackstate.ServiceSpec) int { return cmp.Compare(a.Name, b.Name) })
	want := []stackstate.ServiceSpec{
		{Name: "cache"},
		{Name: "db"},
		{Name: "debug", Optional: true},
		{Name: "migrate", OneShot: true},
		{Name: "seed", OneShot: true},
		{Name: "web"},
	}
	if model.ProjectName != "app" || !slices.Equal(model.Services, want) {
		t.Fatalf("model %+v", model)
	}
}
