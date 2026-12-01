package composepolicy

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/audit"
	"github.com/tech-arch1tect/berth-agent/internal/common"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/validation"
)

type Handler struct {
	policy        *Policy
	stackLocation string
	auditService  *audit.Service
}

func NewHandler(cfg *config.Config, policy *Policy, auditService *audit.Service) *Handler {
	return &Handler{policy: policy, stackLocation: cfg.StackLocation, auditService: auditService}
}

func (h *Handler) Get(c echo.Context) error {
	return h.respondWithStatus(c, c.Param("stackName"))
}

func (h *Handler) Put(c echo.Context) error {
	stackName := c.Param("stackName")
	if err := h.checkStack(stackName); err != nil {
		return h.stackError(c, err)
	}
	grants, err := decodeGrants(c.Request().Body)
	if err != nil {
		return common.SendBadRequest(c, "invalid grants document: "+err.Error())
	}
	if err := h.policy.SetGrants(stackName, grants); err != nil {
		h.auditService.LogStackEvent(audit.EventStackSetComposeGrants, c.RealIP(), stackName, false, err.Error(), map[string]any{"grants": grants})
		if errors.Is(err, ErrInvalidGrants) {
			return common.SendBadRequest(c, err.Error())
		}
		return common.SendInternalError(c, err.Error())
	}
	h.auditService.LogStackEvent(audit.EventStackSetComposeGrants, c.RealIP(), stackName, true, "", map[string]any{"grants": grants})
	return h.respondWithStatus(c, stackName)
}

func (h *Handler) respondWithStatus(c echo.Context, stackName string) error {
	if err := h.checkStack(stackName); err != nil {
		return h.stackError(c, err)
	}
	status, err := h.status(c.Request().Context(), stackName)
	if err != nil {
		return common.SendError(c, http.StatusUnprocessableEntity, err.Error())
	}
	return common.SendSuccess(c, status)
}

func (h *Handler) checkStack(stackName string) error {
	stackPath, err := validation.SanitizeStackPath(h.stackLocation, stackName)
	if err != nil {
		return err
	}
	_, err = os.Stat(stackPath)
	return err
}

func (h *Handler) stackError(c echo.Context, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return common.SendNotFound(c, "stack not found")
	}
	return common.SendBadRequest(c, err.Error())
}

func (h *Handler) status(ctx context.Context, stackName string) (Status, error) {
	stackPath, err := validation.SanitizeStackPath(h.stackLocation, stackName)
	if err != nil {
		return Status{}, err
	}
	files, filesErr := docker.FindComposeFiles(stackPath)
	return h.policy.Status(ctx, stackName, loader.NormalizeProjectName(stackName), files, filesErr)
}

type StackStatus struct {
	Name string `json:"name"`
	Status
}

func (h *Handler) List(c echo.Context) error {
	entries, err := os.ReadDir(h.stackLocation)
	if err != nil {
		return common.SendInternalError(c, "failed to read the stack location")
	}
	stacks := []StackStatus{}
	for _, entry := range entries {
		if validation.ValidateStackName(entry.Name()) != nil {
			continue
		}
		stackPath := filepath.Join(h.stackLocation, entry.Name())
		if _, err := docker.FindComposeFiles(stackPath); errors.Is(err, docker.ErrNoComposeFile) {
			continue
		}
		status, err := h.status(c.Request().Context(), entry.Name())
		if err != nil {
			status = Status{Violations: []Violation{}, LoadError: err.Error()}
		}
		stacks = append(stacks, StackStatus{Name: entry.Name(), Status: status})
	}
	return common.SendSuccess(c, map[string]any{"ceiling": ceilingList(h.policy.ceiling), "stacks": stacks})
}
