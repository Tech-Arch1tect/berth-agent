package terminal

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/tech-arch1tect/berth-agent/internal/agentsign"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
	"github.com/labstack/echo/v4"
	"go.uber.org/zap"

	"github.com/tech-arch1tect/berth-agent/internal/sidecar"
	ws "github.com/tech-arch1tect/berth-agent/internal/websocket"
)

type Handler struct {
	manager      *Manager
	dockerClient *client.Client
	auditLog     *logging.Service
	logger       *logging.Logger
}

type TerminalRequest struct {
	StackName     string   `json:"stack_name"`
	ServiceName   string   `json:"service_name"`
	ContainerName string   `json:"container_name"`
	Command       []string `json:"command,omitempty"`
	Cols          int      `json:"cols"`
	Rows          int      `json:"rows"`
}

const (
	terminalPingInterval = 30 * time.Second
	terminalPongWait     = 60 * time.Second
	terminalWriteWait    = 10 * time.Second
)

func NewHandler(dockerClient *client.Client, auditLog *logging.Service, logger *logging.Logger) *Handler {
	return &Handler{
		manager:      NewManager(dockerClient, logger),
		dockerClient: dockerClient,
		auditLog:     auditLog,
		logger:       logger,
	}
}

func (h *Handler) HandleTerminalWebSocket(c echo.Context) error {
	h.logger.Info("New WebSocket connection for terminal",
		zap.String("source_ip", c.RealIP()),
		zap.String("user_agent", c.Request().UserAgent()),
	)

	frames, unframe, err := agentsign.SessionFor(c, agentsign.DirectionToBerth)
	if err != nil {
		h.logger.Error("terminal session key could not be agreed", zap.Error(err))
		return err
	}

	rawConn, err := websocket.Accept(c.Response(), c.Request(), &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		h.logger.Error("WebSocket upgrade failed",
			zap.String("source_ip", c.RealIP()),
			zap.Error(err),
		)
		return err
	}

	ctx, disconnect := context.WithCancel(c.Request().Context())
	conn := &framedConn{conn: rawConn, ctx: ctx, frames: frames, unframe: unframe}

	done := make(chan struct{})

	defer func() {
		disconnect()
		select {
		case <-done:
		default:
			close(done)
		}
		_ = conn.Close()
		h.logger.Info("WebSocket connection closed",
			zap.String("source_ip", c.RealIP()),
		)
	}()

	go func() {
		ticker := time.NewTicker(terminalPingInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				if err := conn.Ping(); err != nil {
					h.logger.Debug("Ping was not answered, closing the terminal",
						zap.String("source_ip", c.RealIP()),
						zap.Error(err),
					)
					disconnect()
					return
				}
			case <-done:
				return
			}
		}
	}()

	var session *Session
	sessionCreated := false

	for {
		var rawMessage json.RawMessage
		if err := conn.ReadJSON(&rawMessage); err != nil {
			if websocket.CloseStatus(err) == -1 && ctx.Err() == nil {
				h.logger.Error("WebSocket read error",
					zap.String("source_ip", c.RealIP()),
					zap.Error(err),
				)
			}
			break
		}

		var baseMsg ws.BaseMessage
		if err := json.Unmarshal(rawMessage, &baseMsg); err != nil {
			h.sendError(conn, "Invalid message format", err.Error())
			continue
		}

		switch baseMsg.Type {
		case "terminal_start":
			if sessionCreated {
				h.sendError(conn, "Session already created", "")
				continue
			}

			var req TerminalRequest
			if err := json.Unmarshal(rawMessage, &req); err != nil {
				h.sendError(conn, "Invalid terminal start request", err.Error())
				continue
			}

			if req.StackName == sidecar.AgentStackName {
				h.sendError(conn, "Terminal unavailable", sidecar.ErrAgentStackReserved.Error())
				continue
			}

			h.logger.Info("Starting terminal session",
				zap.String("stack_name", req.StackName),
				zap.String("service_name", req.ServiceName),
				zap.String("container_name", req.ContainerName),
			)

			containerID, err := h.findContainerID(req.StackName, req.ServiceName, req.ContainerName, len(req.Command) > 0)
			if err != nil {
				h.logger.Error("Container not found",
					zap.String("stack_name", req.StackName),
					zap.String("service_name", req.ServiceName),
					zap.String("container_name", req.ContainerName),
					zap.Error(err),
				)
				h.sendError(conn, "Container not found", err.Error())
				continue
			}

			session, err = h.manager.CreateSession(req.StackName, req.ServiceName, containerID, req.Cols, req.Rows, req.Command)
			if err != nil {
				h.logger.Error("Failed to create terminal session",
					zap.String("stack_name", req.StackName),
					zap.String("service_name", req.ServiceName),
					zap.String("container_id", containerID),
					zap.Error(err),
				)
				errorMsg := "Failed to create terminal session"
				if strings.Contains(err.Error(), "no compatible shell found") {
					errorMsg = "No compatible shell found in container"
				}
				h.sendError(conn, errorMsg, err.Error())
				continue
			}

			sessionCreated = true
			sessionID := session.ID

			session.SetOutputCallback(func(output []byte) {
				event := ws.TerminalOutputEvent{
					BaseMessage: ws.BaseMessage{
						Type:      ws.MessageTypeTerminalOutput,
						Timestamp: time.Now().Format(time.RFC3339),
					},
					SessionID: sessionID,
					Output:    output,
				}
				if err := conn.WriteJSON(event); err != nil {
					h.logger.Error("Failed to send terminal output to WebSocket",
						zap.String("session_id", sessionID),
						zap.Error(err),
					)
				}
			})

			session.SetCloseCallback(func(exitCode *int, failure error) {
				if failure != nil {
					h.logger.Error("Terminal result unavailable",
						zap.String("session_id", sessionID),
						zap.Error(failure),
					)
					h.sendError(conn, "Terminal result unavailable", "")
					conn.CloseWithError()
					return
				}
				event := ws.TerminalCloseEvent{
					BaseMessage: ws.BaseMessage{
						Type:      ws.MessageTypeTerminalClose,
						Timestamp: time.Now().Format(time.RFC3339),
					},
					SessionID: sessionID,
					ExitCode:  exitCode,
				}
				if err := conn.WriteJSON(event); err != nil {
					h.logger.Error("Failed to send terminal close",
						zap.String("session_id", sessionID),
						zap.Error(err),
					)
					conn.CloseWithError()
					return
				}
				_ = conn.Close()
			})

			if err := h.sendSuccess(conn, "Terminal session started", sessionID); err != nil {
				conn.CloseWithError()
				_ = h.manager.CloseSession(sessionID)
				return err
			}
			h.logTerminalSession(c, req, sessionID, true, "")
			h.logger.Info("Terminal session started successfully",
				zap.String("session_id", sessionID),
				zap.String("stack_name", req.StackName),
				zap.String("service_name", req.ServiceName),
			)
			session.Start()

		case ws.MessageTypeTerminalInput:
			if !sessionCreated || session == nil {
				h.sendError(conn, "No active session", "")
				continue
			}

			var inputEvent ws.TerminalInputEvent
			if err := json.Unmarshal(rawMessage, &inputEvent); err != nil {
				h.sendError(conn, "Invalid input event", err.Error())
				continue
			}

			if inputEvent.SessionID != session.ID {
				h.sendError(conn, "Session ID mismatch", "")
				continue
			}

			if err := session.Write(inputEvent.Input); err != nil {
				h.logger.Error("Failed to write input to terminal",
					zap.String("session_id", session.ID),
					zap.Error(err),
				)
				h.sendError(conn, "Failed to write to terminal", err.Error())
				continue
			}

		case ws.MessageTypeTerminalResize:
			if !sessionCreated || session == nil {
				h.sendError(conn, "No active session", "")
				continue
			}

			var resizeEvent ws.TerminalResizeEvent
			if err := json.Unmarshal(rawMessage, &resizeEvent); err != nil {
				h.sendError(conn, "Invalid resize event", err.Error())
				continue
			}

			if resizeEvent.SessionID != session.ID {
				h.sendError(conn, "Session ID mismatch", "")
				continue
			}

			if err := session.Resize(resizeEvent.Cols, resizeEvent.Rows); err != nil {
				h.logger.Error("Failed to resize terminal",
					zap.String("session_id", session.ID),
					zap.Int("cols", resizeEvent.Cols),
					zap.Int("rows", resizeEvent.Rows),
					zap.Error(err),
				)
				h.sendError(conn, "Failed to resize terminal", err.Error())
				continue
			}

		case ws.MessageTypeTerminalClose:
			if sessionCreated && session != nil {
				var closeEvent ws.TerminalCloseEvent
				if err := json.Unmarshal(rawMessage, &closeEvent); err != nil {
					h.sendError(conn, "Invalid close event", err.Error())
					continue
				}
				if closeEvent.SessionID != session.ID {
					h.sendError(conn, "Session ID mismatch", "")
					continue
				}

				h.logger.Info("Client requested terminal session close",
					zap.String("session_id", session.ID),
				)
				_ = h.manager.CloseSession(session.ID)
				session = nil
			}
			time.Sleep(100 * time.Millisecond)
			return nil

		default:
			h.sendError(conn, "Unknown message type", string(baseMsg.Type))
		}
	}

	if sessionCreated && session != nil {
		_ = h.manager.CloseSession(session.ID)
	}

	return nil
}

func (h *Handler) findContainerID(stackName, serviceName, containerName string, exactName bool) (string, error) {
	ctx := context.Background()

	filterArgs := filters.NewArgs()
	filterArgs.Add("label", "com.docker.compose.project="+stackName)
	filterArgs.Add("label", "com.docker.compose.service="+serviceName)

	if containerName != "" {
		filterArgs.Add("name", containerName)
	}

	containers, err := h.dockerClient.ContainerList(ctx, container.ListOptions{
		All:     true,
		Filters: filterArgs,
	})
	if err != nil {
		return "", fmt.Errorf("failed to list containers: %w", err)
	}

	if len(containers) == 0 {
		return "", fmt.Errorf("no containers found for stack=%s, service=%s, container=%s",
			stackName, serviceName, containerName)
	}

	expectedName := strings.TrimPrefix(containerName, "/")
	for _, c := range containers {
		if exactName && containerName != "" {
			matched := false
			for _, name := range c.Names {
				if strings.TrimPrefix(name, "/") == expectedName {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		if c.State == "running" {
			if err := h.validateContainerStackMatch(c.ID, stackName); err != nil {
				return "", fmt.Errorf("container validation failed: %w", err)
			}
			return c.ID, nil
		}
	}

	return "", fmt.Errorf("no running containers found for stack=%s, service=%s, container=%s",
		stackName, serviceName, containerName)
}

func (h *Handler) validateContainerStackMatch(containerID, expectedStackName string) error {
	ctx := context.Background()

	inspect, err := h.dockerClient.ContainerInspect(ctx, containerID)
	if err != nil {
		return fmt.Errorf("failed to inspect container: %w", err)
	}

	actualStackName, exists := inspect.Config.Labels["com.docker.compose.project"]
	if !exists {
		return fmt.Errorf("container has no Docker Compose project label")
	}

	if actualStackName != expectedStackName {
		return fmt.Errorf("stack mismatch: container belongs to '%s' but claimed stack is '%s'",
			actualStackName, expectedStackName)
	}

	return nil
}

func (h *Handler) logTerminalSession(c echo.Context, req TerminalRequest, sessionID string, success bool, errorMsg string) {
	if h.auditLog == nil {
		return
	}

	entry := logging.NewRequestLogEntry()
	entry.RequestID = c.Response().Header().Get("X-Request-ID")
	entry.Method = "WEBSOCKET"
	entry.Path = "/ws/terminal"
	entry.SourceIP = c.RealIP()
	entry.UserAgent = c.Request().UserAgent()
	entry.StackName = req.StackName
	entry.Metadata["action"] = "terminal_session_created"
	entry.Metadata["session_id"] = sessionID
	entry.Metadata["service_name"] = req.ServiceName

	if req.ContainerName != "" {
		entry.ContainerName = req.ContainerName
	}

	if authTokenHash, ok := c.Get("auth_token_hash").(string); ok {
		entry.AuthTokenHash = authTokenHash
	}
	entry.AuthStatus = "success"

	if success {
		entry.StatusCode = 200
	} else {
		entry.StatusCode = 500
		entry.Error = errorMsg
	}

	h.auditLog.LogRequest(entry)
}

func (h *Handler) sendError(conn *framedConn, message, details string) {
	event := ws.ErrorEvent{
		BaseMessage: ws.BaseMessage{
			Type:      ws.MessageTypeError,
			Timestamp: time.Now().Format(time.RFC3339),
		},
		Error:   message,
		Context: details,
	}
	_ = conn.WriteJSON(event)
}

func (h *Handler) sendSuccess(conn *framedConn, message, sessionID string) error {
	response := map[string]any{
		"type":       "success",
		"message":    message,
		"session_id": sessionID,
		"timestamp":  time.Now().Format(time.RFC3339),
	}
	return conn.WriteJSON(response)
}

func (h *Handler) Shutdown() {
	h.manager.CloseAllSessions()
}
