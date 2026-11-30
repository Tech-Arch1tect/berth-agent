package secrets

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/internal/audit"
)

type SetSecretRequest struct {
	Value string `json:"value"`
}

type ListSecretsResponse struct {
	Secrets []Secret `json:"secrets"`
}

type Handler struct {
	service      *Service
	auditService *audit.Service
}

func NewHandler(service *Service, auditService *audit.Service) *Handler {
	return &Handler{service: service, auditService: auditService}
}

func (h *Handler) List(c echo.Context) error {
	secrets, err := h.service.List(c.Param("stackName"))
	if err != nil {
		return secretError(c, err)
	}
	return c.JSON(http.StatusOK, ListSecretsResponse{Secrets: secrets})
}

func (h *Handler) Set(c echo.Context) error {
	var req SetSecretRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	return h.change(c, audit.EventSecretSet, h.service.Set(c.Param("stackName"), c.Param("secretName"), []byte(req.Value)))
}

func (h *Handler) Generate(c echo.Context) error {
	return h.change(c, audit.EventSecretGenerate, h.service.Generate(c.Param("stackName"), c.Param("secretName")))
}

func (h *Handler) Delete(c echo.Context) error {
	return h.change(c, audit.EventSecretDelete, h.service.Delete(c.Param("stackName"), c.Param("secretName")))
}

func (h *Handler) change(c echo.Context, event string, err error) error {
	stackName, secretName := c.Param("stackName"), c.Param("secretName")
	metadata := map[string]any{"secret": secretName}
	if err != nil {
		h.auditService.LogStackEvent(event, c.RealIP(), stackName, false, err.Error(), metadata)
		return secretError(c, err)
	}
	h.auditService.LogStackEvent(event, c.RealIP(), stackName, true, "", metadata)
	return c.NoContent(http.StatusNoContent)
}

func secretError(c echo.Context, err error) error {
	status := http.StatusInternalServerError
	message := "failed to manage secret"
	switch {
	case errors.Is(err, ErrStackNotFound), errors.Is(err, ErrSecretNotFound):
		status, message = http.StatusNotFound, err.Error()
	case errors.Is(err, ErrInvalidSecretName), errors.Is(err, ErrValueEmpty),
		errors.Is(err, ErrValueTooLarge), errors.Is(err, ErrUnsafePath):
		status, message = http.StatusBadRequest, err.Error()
	}
	return c.JSON(status, map[string]string{"error": message})
}
