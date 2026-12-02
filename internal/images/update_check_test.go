package images

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

func digestSeenBy(user, path string) string {
	sum := sha256.Sum256([]byte(user + " " + path))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestUpdateChecksSendOnlyTheSelectedCredentialToTheRegistry(t *testing.T) {
	registry := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _, ok := r.BasicAuth()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Docker-Content-Digest", digestSeenBy(user, r.URL.Path))
		w.WriteHeader(http.StatusOK)
	}))
	defer registry.Close()
	host := strings.TrimPrefix(registry.URL, "https://")

	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{insecureRegistries: map[string]bool{host: true}, registry: newRegistryClient(logger), logger: logger}
	credentials := []RegistryCredential{
		{Registry: host, Username: "acme", Password: "acme-secret", StackPattern: "*", ImagePattern: host + "/acme/*"},
		{Registry: host, Username: "prod-wide", Password: "wide-secret", StackPattern: "prod-*"},
	}

	for _, test := range []struct {
		stack, repo, user string
	}{
		{"prod-web", "acme/web", "acme"},
		{"dev-web", "acme/web", "acme"},
		{"prod-web", "other/tool", "prod-wide"},
		{"dev-web", "other/tool", ""},
	} {
		container := containerInfo{stackName: test.stack, containerName: "c", imageName: host + "/" + test.repo + ":1"}
		result := service.checkContainerImage(context.Background(), container, credentials, nil)
		if test.user == "" {
			if result.LatestRepoDigest != "" || result.Error == "" {
				t.Errorf("%s %s: expected an unauthenticated failure, got digest %q error %q", test.stack, test.repo, result.LatestRepoDigest, result.Error)
			}
			continue
		}
		if want := digestSeenBy(test.user, "/v2/"+test.repo+"/manifests/1"); result.LatestRepoDigest != want {
			t.Errorf("%s %s: registry saw a different credential than %s (digest %q, error %q)", test.stack, test.repo, test.user, result.LatestRepoDigest, result.Error)
		}
	}
}
