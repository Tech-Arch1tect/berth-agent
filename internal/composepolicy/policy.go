package composepolicy

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/sidecar"
)

type Policy struct {
	protected protectedLocations
	store     store
	ceiling   map[string]bool
}

type Status struct {
	Grants     Grants      `json:"grants"`
	Ceiling    []string    `json:"ceiling"`
	Violations []Violation `json:"violations"`
	LoadError  string      `json:"load_error,omitempty"`
}

func New(cfg *config.Config) (*Policy, error) {
	ceiling, err := ParseCeiling(cfg.ComposeGrantTypes)
	if err != nil {
		return nil, err
	}
	return &Policy{
		protected: protectedLocations{
			stackLocation:   resolvedLocation(cfg.StackLocation),
			secretsLocation: resolvedLocation(cfg.SecretsLocation),
			backupLocation:  resolvedLocation(cfg.BackupLocation),
		},
		store:   store{dir: cfg.ComposeGrantsDir},
		ceiling: ceiling,
	}, nil
}

func resolvedLocation(location string) string {
	if location == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(location); err == nil {
		return resolved
	}
	return filepath.Clean(location)
}

func (p *Policy) Evaluator(stackName, projectName string) (*Evaluator, error) {
	grants, err := p.storedGrants(stackName)
	if err != nil {
		return nil, err
	}
	return &Evaluator{
		stackPath:       filepath.Join(p.protected.stackLocation, stackName),
		ownSecrets:      filepath.Join(p.protected.secretsLocation, stackName),
		projectName:     projectName,
		grants:          grants.withinCeiling(p.ceiling),
		protected:       p.protected,
		exempt:          stackName == sidecar.AgentStackName,
		alreadyReported: make(map[Violation]bool),
	}, nil
}

func (p *Policy) CheckCompose(ctx context.Context, stackName, projectName string, files docker.ComposeFiles) error {
	if stackName == sidecar.AgentStackName {
		return nil
	}
	evaluator, err := p.evaluate(ctx, stackName, projectName, files)
	if err != nil {
		return fmt.Errorf("%w: %v", docker.ErrComposePolicy, err)
	}
	return evaluator.Err()
}

func (p *Policy) Status(ctx context.Context, stackName, projectName string, files docker.ComposeFiles, filesErr error) (Status, error) {
	grants, err := p.storedGrants(stackName)
	if err != nil {
		return Status{}, err
	}
	status := Status{Grants: grants.withEmptyLists(), Ceiling: ceilingList(p.ceiling), Violations: []Violation{}}
	if filesErr != nil {
		status.LoadError = filesErr.Error()
		return status, nil
	}
	evaluator, err := p.evaluate(ctx, stackName, projectName, files)
	if err != nil {
		status.LoadError = err.Error()
		return status, nil
	}
	status.Violations = evaluator.Violations()
	return status, nil
}

func (p *Policy) SetGrants(stackName string, grants Grants) error {
	if err := grants.validate(p.ceiling, p.protected); err != nil {
		return err
	}
	return p.store.save(stackName, grants)
}

func (p *Policy) storedGrants(stackName string) (Grants, error) {
	grants, err := p.store.load(stackName)
	if err != nil {
		return Grants{}, err
	}
	everyKind := make(map[string]bool, len(grantKinds))
	for _, kind := range grantKinds {
		everyKind[kind] = true
	}
	if err := grants.validate(everyKind, p.protected); err != nil {
		return Grants{}, fmt.Errorf("%w: %v", ErrGrantsUnreadable, err)
	}
	return grants, nil
}

func (p *Policy) evaluate(ctx context.Context, stackName, projectName string, files docker.ComposeFiles) (*Evaluator, error) {
	evaluator, err := p.Evaluator(stackName, projectName)
	if err != nil {
		return nil, err
	}
	project, err := loadProject(ctx, evaluator.stackPath, projectName, files)
	if err != nil {
		return nil, err
	}
	evaluator.checkProject(project)
	return evaluator, nil
}
