package operations

import (
	"reflect"
	"slices"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/registryauth"
)

const pullConfig = `{"services":{
	"web":{"image":"ghcr.io/acme/web:1"},
	"db":{"image":"mysql:8","pull_policy":"always"},
	"worker":{"image":"ghcr.io/acme/worker:1","depends_on":{"db":{"condition":"service_started"}}},
	"built":{"build":{"context":"."}}
}}`

type plannedRun struct {
	user     string
	services []string
	options  []string
}

func planFor(t *testing.T, request OperationRequest) []plannedRun {
	t.Helper()
	credentials := []registryauth.Credential{{Registry: "ghcr.io", Username: "acme-bot", ImagePattern: "ghcr.io/acme/*"}}
	runs, err := planPulls([]byte(pullConfig), request, credentials)
	if err != nil {
		t.Fatal(err)
	}
	var planned []plannedRun
	for _, run := range runs {
		user := ""
		if run.credential != nil {
			user = run.credential.Username
		}
		planned = append(planned, plannedRun{user, run.services, run.options})
	}
	return planned
}

func TestPullPlanGroupsServicesByCredentialAndKeepsComposePolicies(t *testing.T) {
	for _, test := range []struct {
		name    string
		request OperationRequest
		want    []plannedRun
	}{
		{"up pulls only missing images unless the service sets a policy", OperationRequest{Command: "up"}, []plannedRun{
			{"", []string{"db"}, []string{"--ignore-buildable"}},
			{"acme-bot", []string{"web", "worker"}, []string{"--ignore-buildable", "--policy", "missing"}},
		}},
		{"up of one service includes its dependencies and the pull option", OperationRequest{Command: "up", Options: []string{"--pull=always", "--dry-run"}, Services: []string{"worker"}}, []plannedRun{
			{"", []string{"db"}, []string{"--ignore-buildable", "--dry-run", "--policy", "always"}},
			{"acme-bot", []string{"worker"}, []string{"--ignore-buildable", "--dry-run", "--policy", "always"}},
		}},
		{"up without dependencies", OperationRequest{Command: "up", Options: []string{"--no-deps"}, Services: []string{"worker"}}, []plannedRun{
			{"acme-bot", []string{"worker"}, []string{"--ignore-buildable", "--policy", "missing"}},
		}},
		{"up that never pulls", OperationRequest{Command: "up", Options: []string{"--pull", "never"}}, nil},
		{"pull keeps the caller's options", OperationRequest{Command: "pull", Options: []string{"--ignore-pull-failures", "--policy", "missing"}, Services: []string{"worker"}}, []plannedRun{
			{"acme-bot", []string{"worker"}, []string{"--ignore-pull-failures", "--policy", "missing"}},
		}},
		{"pull includes dependencies only when asked", OperationRequest{Command: "pull", Options: []string{"--include-deps"}, Services: []string{"worker"}}, []plannedRun{
			{"", []string{"db"}, []string{}},
			{"acme-bot", []string{"worker"}, []string{}},
		}},
	} {
		if got := planFor(t, test.request); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", test.name, got, test.want)
		}
	}

	if _, err := planPulls([]byte(pullConfig), OperationRequest{Command: "up", Services: []string{"absent"}}, nil); err == nil {
		t.Error("planned a pull for a service the compose file does not define")
	}
}

func TestUpAfterPullingNeverPullsAgain(t *testing.T) {
	got := withPullNever([]string{"--pull", "always", "--build", "--pull=missing", "--remove-orphans"})
	want := []string{"--build", "--remove-orphans", "--pull", "never"}
	if !slices.Equal(got, want) {
		t.Fatalf("options %v, want %v", got, want)
	}
}
