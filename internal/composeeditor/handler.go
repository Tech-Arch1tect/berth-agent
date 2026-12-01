package composeeditor

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{
		service: service,
	}
}

func (h *Handler) GetComposeConfig(c echo.Context) error {
	stackName := c.Param("name")
	if stackName == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{
			"error": "stack name is required",
		})
	}

	config, err := h.service.GetComposeConfig(c.Request().Context(), stackName)
	if err != nil {
		return composeError(c, err)
	}

	return c.JSON(http.StatusOK, config)
}

func (h *Handler) UpdateCompose(c echo.Context) error {
	stackName := c.Param("name")
	if stackName == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{
			"error": "stack name is required",
		})
	}

	var req UpdateComposeRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{
			"error": "invalid request body",
		})
	}

	if req.Preview {
		originalYaml, modifiedYaml, err := h.service.PreviewCompose(c.Request().Context(), stackName, req.Changes)
		if err != nil {
			return composeError(c, err)
		}
		return c.JSON(http.StatusOK, UpdateComposeResponse{
			Success:      true,
			OriginalYaml: originalYaml,
			ModifiedYaml: modifiedYaml,
		})
	}

	if err := h.service.UpdateCompose(c.Request().Context(), stackName, req.Changes); err != nil {
		return composeError(c, err)
	}

	return c.JSON(http.StatusOK, UpdateComposeResponse{
		Success: true,
		Message: "Compose file updated successfully",
	})
}

func composeError(c echo.Context, err error) error {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrStackNotFound), errors.Is(err, docker.ErrNoComposeFile):
		status = http.StatusNotFound
	case errors.Is(err, ErrInvalidCompose), docker.ComposeUnusable(err):
		status = http.StatusUnprocessableEntity
	}
	return c.JSON(status, map[string]string{"error": err.Error()})
}
