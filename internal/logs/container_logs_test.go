package logs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/internal/docker"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

type allowAllCompose struct{}

func (allowAllCompose) CheckCompose(context.Context, string, string, docker.ComposeFiles, bool) error {
	return nil
}

const (
	otherStackContainerID = "8a6f43d5208b9d457f8400a84f9396ec7eca6737127054af1d6b3885a5f778d9"
	ownContainerID        = "366f093d9288c90db5165511b3454c40418493317a8769bd1571a365a08a6332"
)

func fakeDockerLogsHandler(t *testing.T) (*Handler, string) {
	t.Helper()
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	stackLocation := t.TempDir()
	if err := os.Mkdir(filepath.Join(stackLocation, "attacker"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stackLocation, "attacker", "docker-compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	binDir := t.TempDir()
	calls := filepath.Join(binDir, "calls")
	script := "#!/bin/sh\n" +
		"echo \"$@\" >> " + calls + "\n" +
		"case \" $* \" in\n" +
		"  *\" ps \"*\" --no-trunc \"*) printf '%s\\n' '{\"ID\":\"" + ownContainerID + "\",\"Name\":\"" + otherStackContainerID + "\"}' ;;\n" +
		"  *\" ps \"*) printf '%s\\n' '{\"ID\":\"" + ownContainerID[:12] + "\",\"Name\":\"" + otherStackContainerID + "\"}' ;;\n" +
		"  *) echo 'own log line' ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(binDir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":/usr/bin:/bin")

	return NewHandler(NewService(docker.NewCommandExecutor(stackLocation, allowAllCompose{}), logger)), calls
}

func containerLogsRequest(t *testing.T, handler *Handler, stack, containerName string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/logs", nil), recorder)
	c.SetParamNames("stackName", "containerName")
	c.SetParamValues(stack, containerName)
	if err := handler.GetContainerLogs(c); err != nil {
		t.Fatal(err)
	}
	return recorder
}

func dockerCalls(t *testing.T, calls string) []string {
	t.Helper()
	data, err := os.ReadFile(calls)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestContainerLogsReadTheStackContainerByItsOwnID(t *testing.T) {
	handler, calls := fakeDockerLogsHandler(t)

	recorder := containerLogsRequest(t, handler, "attacker", otherStackContainerID)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status %d body %s", recorder.Code, recorder.Body.String())
	}

	var logsCall string
	for _, call := range dockerCalls(t, calls) {
		if strings.HasPrefix(call, "logs ") {
			logsCall = call
		}
	}
	if !strings.HasSuffix(logsCall, " -- "+ownContainerID) {
		t.Fatalf("docker logs must target the stack's own container ID after --, got %q", logsCall)
	}
}

func TestContainerLogsRefuseAContainerOutsideTheStack(t *testing.T) {
	handler, calls := fakeDockerLogsHandler(t)

	recorder := containerLogsRequest(t, handler, "attacker", "unrelated")
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status %d body %s", recorder.Code, recorder.Body.String())
	}
	for _, call := range dockerCalls(t, calls) {
		if strings.HasPrefix(call, "logs ") {
			t.Fatalf("docker logs ran for a container outside the stack: %q", call)
		}
	}
}

func TestLogsRefuseInvalidStackNames(t *testing.T) {
	handler, calls := fakeDockerLogsHandler(t)

	for _, stack := range []string{"", "../attacker", "-p"} {
		if recorder := containerLogsRequest(t, handler, stack, "web"); recorder.Code != http.StatusBadRequest {
			t.Fatalf("container logs for stack %q: status %d body %s", stack, recorder.Code, recorder.Body.String())
		}

		recorder := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/logs", nil), recorder)
		c.SetParamNames("stackName")
		c.SetParamValues(stack)
		if err := handler.GetStackLogs(c); err != nil {
			t.Fatal(err)
		}
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("stack logs for stack %q: status %d body %s", stack, recorder.Code, recorder.Body.String())
		}
	}
	if got := dockerCalls(t, calls); len(got) != 0 {
		t.Fatalf("docker ran for invalid stack names: %q", got)
	}
}
