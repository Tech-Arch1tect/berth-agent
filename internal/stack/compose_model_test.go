package stack

import (
	"cmp"
	"slices"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/stackstate"
)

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
