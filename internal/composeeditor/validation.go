package composeeditor

import (
	"context"
	"fmt"

	"github.com/tech-arch1tect/berth-agent/internal/composepolicy"
)

func (s *Service) validateComposeYaml(stackPath, composeName, yamlContent string) error {
	if err := composepolicy.ParseStackContent(context.Background(), stackPath, composeName, yamlContent); err != nil {
		return fmt.Errorf("%w: %s", ErrInvalidCompose, err.Error())
	}
	return nil
}
