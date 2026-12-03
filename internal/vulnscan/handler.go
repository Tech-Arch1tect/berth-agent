package vulnscan

import (
	"errors"
	"fmt"
	"github.com/tech-arch1tect/berth-agent/internal/common"
	"github.com/tech-arch1tect/berth-agent/internal/validation"
	"net/http"
	"regexp"
	"strings"

	"github.com/labstack/echo/v4"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{
		service: service,
	}
}

func (h *Handler) StartScan(c echo.Context) error {
	stackName := c.Param("stackName")
	if stackName == "" {
		return common.SendBadRequest(c, "Stack name is required")
	}

	if err := validation.ValidateStackName(stackName); err != nil {
		return common.SendBadRequest(c, "Invalid stack name: "+err.Error())
	}

	var serviceFilter []string
	if servicesParam := c.QueryParam("services"); servicesParam != "" {
		serviceFilter = strings.Split(servicesParam, ",")
		for i := range serviceFilter {
			serviceFilter[i] = strings.TrimSpace(serviceFilter[i])
			if err := validation.ValidateServiceName(serviceFilter[i]); err != nil {
				return common.SendBadRequest(c, fmt.Sprintf("Invalid service name %q", serviceFilter[i]))
			}
		}
	}

	scan, err := h.service.StartScan(c.Request().Context(), stackName, serviceFilter)
	if errors.Is(err, ErrScannerUnavailable) {
		return common.SendError(c, http.StatusServiceUnavailable, err.Error())
	}
	if err != nil {
		return common.SendBadRequest(c, err.Error())
	}

	return common.SendSuccess(c, GetScanResponse{
		ID:             scan.ID,
		StackName:      scan.StackName,
		Status:         scan.Status,
		TotalImages:    scan.TotalImages,
		ScannedImages:  scan.ScannedImages,
		ServiceImages:  scan.ServiceImages,
		StartedAt:      scan.StartedAt,
		CompletedAt:    scan.CompletedAt,
		Error:          scan.Error,
		Results:        scan.Results,
		ScannerVersion: scan.ScannerVersion,
		ScannerDBBuilt: scan.ScannerDBBuilt,
	})
}

func (h *Handler) GetScan(c echo.Context) error {
	scanID := c.Param("scanId")
	if scanID == "" {
		return common.SendBadRequest(c, "Scan ID is required")
	}

	if err := validateScanID(scanID); err != nil {
		return common.SendBadRequest(c, "Invalid scan ID format")
	}

	scan, exists := h.service.GetScan(scanID)
	if !exists {
		return common.SendNotFound(c, "Scan not found")
	}

	return common.SendSuccess(c, GetScanResponse{
		ID:             scan.ID,
		StackName:      scan.StackName,
		Status:         scan.Status,
		TotalImages:    scan.TotalImages,
		ScannedImages:  scan.ScannedImages,
		ServiceImages:  scan.ServiceImages,
		StartedAt:      scan.StartedAt,
		CompletedAt:    scan.CompletedAt,
		Error:          scan.Error,
		Results:        scan.Results,
		ScannerVersion: scan.ScannerVersion,
		ScannerDBBuilt: scan.ScannerDBBuilt,
	})
}

func (h *Handler) GetScannerStatus(c echo.Context) error {
	return common.SendSuccess(c, map[string]bool{
		"available": h.service.IsAvailable(),
	})
}

func validateScanID(scanID string) error {
	uuidRegex := regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-4[0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)
	if !uuidRegex.MatchString(scanID) {
		return validation.ErrInvalidCharacters
	}
	return nil
}
