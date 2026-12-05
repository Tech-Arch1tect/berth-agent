package composepolicy

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/sidecar"
)

type hostResolver func(ctx context.Context, paths []string) (map[string]string, error)

type Policy struct {
	protected     protectedLocations
	store         store
	ceiling       map[string]bool
	resolveOnHost hostResolver
}

type Status struct {
	Grants     Grants      `json:"grants"`
	Ceiling    []string    `json:"ceiling"`
	Violations []Violation `json:"violations"`
	LoadError  string      `json:"load_error,omitempty"`
}

func New(cfg *config.Config, client *docker.Client) (*Policy, error) {
	ceiling, err := ParseCeiling(cfg.ComposeGrantTypes)
	if err != nil {
		return nil, err
	}
	policy := &Policy{
		protected: protectedLocations{
			stackLocation:   resolvedLocation(cfg.StackLocation),
			secretsLocation: resolvedLocation(cfg.SecretsLocation),
			backupLocation:  resolvedLocation(cfg.BackupLocation),
		},
		store:   store{dir: cfg.ComposeGrantsDir},
		ceiling: ceiling,
	}
	if client != nil {
		policy.resolveOnHost = func(ctx context.Context, paths []string) (map[string]string, error) {
			image, err := client.HelperImage(ctx, cfg.BackupHelperImage)
			if err != nil {
				return nil, err
			}
			probes, err := client.ProbeHostPaths(ctx, image, map[string]string{"berth.compose-policy.probe": "true"}, paths)
			if err != nil {
				return nil, err
			}
			resolved := make(map[string]string, len(probes))
			for path, probe := range probes {
				resolved[path] = probe.Resolved
			}
			return resolved, nil
		}
	}
	return policy, nil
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
	evaluator := &Evaluator{
		stackPath:       filepath.Join(p.protected.stackLocation, stackName),
		ownSecrets:      filepath.Join(p.protected.secretsLocation, stackName),
		projectName:     projectName,
		grants:          grants.withinCeiling(p.ceiling),
		protected:       p.protected,
		exempt:          stackName == sidecar.AgentStackName,
		alreadyReported: make(map[Violation]bool),
	}
	overlaps, err := p.hostPathOverlaps(stackName, evaluator.grants.HostPaths)
	if err != nil {
		return nil, err
	}
	for _, overlap := range overlaps {
		evaluator.add(overlap)
	}
	return evaluator, nil
}

func (p *Policy) CheckCompose(ctx context.Context, stackName, projectName string, files docker.ComposeFiles, startsContainers bool) error {
	if stackName == sidecar.AgentStackName {
		return nil
	}
	evaluator, err := p.evaluate(ctx, stackName, projectName, files)
	if err != nil {
		return fmt.Errorf("%w: %v", docker.ErrComposePolicy, err)
	}
	if err := evaluator.Err(); err != nil {
		return err
	}
	if startsContainers {
		return p.VerifyOnHost(ctx, evaluator)
	}
	return nil
}

func (p *Policy) VerifyOnHost(ctx context.Context, evaluator *Evaluator) error {
	if evaluator.exempt || len(evaluator.hostSources) == 0 {
		return evaluator.Err()
	}
	if p.resolveOnHost == nil {
		return fmt.Errorf("%w: paths under host path grants cannot be checked on the host", docker.ErrComposePolicy)
	}
	seen := map[string]bool{}
	var paths []string
	for _, source := range evaluator.hostSources {
		for _, path := range []string{source.path, source.root} {
			if !seen[path] {
				seen[path] = true
				paths = append(paths, path)
			}
		}
	}
	resolved, err := p.resolveOnHost(ctx, paths)
	if err != nil {
		return fmt.Errorf("%w: %v", docker.ErrComposePolicy, err)
	}
	for _, source := range evaluator.hostSources {
		real, root := resolved[source.path], resolved[source.root]
		if real == "" || root == "" {
			evaluator.reportReason(source.service, source.key, source.path, "it cannot be resolved on the host")
			continue
		}
		if !within(real, root) {
			evaluator.reportReason(source.service, source.key, source.path, fmt.Sprintf("on the host it resolves to %q, outside %q", real, source.root))
		}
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

func (p *Policy) DiscardGrants(stackName string) (bool, error) {
	return p.store.remove(stackName)
}

func (p *Policy) SetGrants(stackName string, grants Grants) error {
	if err := grants.validate(p.ceiling, p.protected); err != nil {
		return err
	}
	overlaps, err := p.hostPathOverlaps(stackName, grants.HostPaths)
	if err != nil {
		return err
	}
	if len(overlaps) > 0 {
		return fmt.Errorf("%w: host path %q: %s", ErrInvalidGrants, overlaps[0].Value, overlaps[0].Reason)
	}
	return p.store.save(stackName, grants)
}

func (p *Policy) hostPathOverlaps(stackName string, own []HostPathGrant) ([]Violation, error) {
	if len(own) == 0 {
		return nil, nil
	}
	others, err := p.store.others(stackName)
	if err != nil {
		return nil, err
	}
	var overlaps []Violation
	for _, other := range sortedKeys(others) {
		for _, theirs := range others[other].HostPaths {
			for _, mine := range own {
				if within(mine.Path, theirs.Path) || within(theirs.Path, mine.Path) {
					overlaps = append(overlaps, Violation{
						Key:    "host_paths grant",
						Value:  mine.Path,
						Reason: fmt.Sprintf("it overlaps stack %q's host path grant %q, so one stack could change what the other mounts", other, theirs.Path),
					})
				}
			}
		}
	}
	return overlaps, nil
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
	project, read, err := loadProject(ctx, evaluator.stackPath, projectName, files)
	if err != nil {
		return nil, err
	}
	for _, path := range read {
		evaluator.readByCompose(path)
	}
	evaluator.checkProject(project)
	return evaluator, nil
}
