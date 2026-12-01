package composepolicy

import (
	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/docker"

	"go.uber.org/fx"
)

var Module = fx.Options(
	fx.Provide(New),
	fx.Provide(func(cfg *config.Config, policy *Policy) *docker.CommandExecutor {
		return docker.NewCommandExecutor(cfg.StackLocation, policy)
	}),
	fx.Provide(NewHandler),
)
