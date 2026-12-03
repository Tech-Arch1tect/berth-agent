package operations

import (
	"errors"
	"strings"
	"testing"
)

func TestScaleIsBoundedByTheConfiguredLimit(t *testing.T) {
	for _, test := range []struct {
		name    string
		options []string
		ok      bool
	}{
		{"at the limit", []string{"--scale", "web=5"}, true},
		{"at the limit with equals", []string{"--scale=web=5"}, true},
		{"above the limit", []string{"--scale", "web=6"}, false},
		{"above the limit with equals", []string{"--scale=web=6"}, false},
		{"not a number that fits", []string{"--scale", "web=99999999999999999999999"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateOperationRequest(OperationRequest{Command: "up", Options: test.options}, 5)
			if test.ok {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidOption) || !strings.Contains(err.Error(), "5") {
				t.Fatalf("got %v", err)
			}
		})
	}
}
