package operations

import (
	"errors"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/validation"
)

func TestOperationsRefuseServiceNamesThatAreNotNames(t *testing.T) {
	for _, service := range []string{"--build", "-d", "", "web db", "web;id"} {
		err := ValidateOperationRequest(OperationRequest{Command: "up", Services: []string{service}})
		if !errors.Is(err, validation.ErrInvalidServiceName) {
			t.Errorf("service %q: got %v", service, err)
		}
	}
	if err := ValidateOperationRequest(OperationRequest{Command: "up", Services: []string{"web", "db-1", "worker.v2"}}); err != nil {
		t.Fatalf("valid names refused: %v", err)
	}
}
