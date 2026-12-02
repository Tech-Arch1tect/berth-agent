package sidecar

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/internal/common"
)

var ErrAgentStackReserved = errors.New("the berth-agent stack holds the agent's token, keys and grants, so this is only available on the host")

func RefuseAgentStack(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if c.Param("stackName") == AgentStackName || c.Param("name") == AgentStackName {
			return common.SendError(c, http.StatusForbidden, ErrAgentStackReserved.Error())
		}
		return next(c)
	}
}
