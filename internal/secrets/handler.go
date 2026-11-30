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
	return h.change(c, audit.EventSecretSet, nil, h.service.Set(c.Param("stackName"), c.Param("secretName"), []byte(req.Value)))
}

func (h *Handler) Generate(c echo.Context) error {
	var options GenerateOptions
	if err := c.Bind(&options); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}
	settings, err := options.Resolve()
	if err != nil {
		return h.change(c, audit.EventSecretGenerate, nil, err)
	}
	return h.change(c, audit.EventSecretGenerate, map[string]any{
		"length":            settings.Length,
		"lowercase":         settings.Lowercase,
		"uppercase":         settings.Uppercase,
		"digits":            settings.Digits,
		"symbols":           settings.Symbols,
		"exclude_ambiguous": settings.ExcludeAmbiguous,
	}, h.service.Generate(c.Param("stackName"), c.Param("secretName"), settings))
}

func (h *Handler) Delete(c echo.Context) error {
	return h.change(c, audit.EventSecretDelete, nil, h.service.Delete(c.Param("stackName"), c.Param("secretName")))
}

func (h *Handler) change(c echo.Context, event string, settings map[string]any, err error) error {
	stackName, secretName := c.Param("stackName"), c.Param("secretName")
	metadata := map[string]any{"secret": secretName}
	for key, value := range settings {
		metadata[key] = value
	}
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
		errors.Is(err, ErrValueTooLarge), errors.Is(err, ErrUnsafePath),
		errors.Is(err, ErrGeneratedLength), errors.Is(err, ErrNoCharacterSet):
		status, message = http.StatusBadRequest, err.Error()
	}
	return c.JSON(status, map[string]string{"error": message})
}
