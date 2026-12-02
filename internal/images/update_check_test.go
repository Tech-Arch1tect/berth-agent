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
	"github.com/tech-arch1tect/berth-agent/internal/registryauth"
)

func digestSeenBy(user, path string) string {
	sum := sha256.Sum256([]byte(user + " " + path))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestUpdateChecksSendOnlyTheSelectedCredentialToTheRegistry(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _, ok := r.BasicAuth()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Docker-Content-Digest", digestSeenBy(user, r.URL.Path))
		w.WriteHeader(http.StatusOK)
	})
	registry := httptest.NewTLSServer(handler)
	defer registry.Close()
	uncovered := httptest.NewTLSServer(handler)
	defer uncovered.Close()
	host := strings.TrimPrefix(registry.URL, "https://")
	uncoveredHost := strings.TrimPrefix(uncovered.URL, "https://")

	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{insecureRegistries: map[string]bool{host: true, uncoveredHost: true}, registry: newRegistryClient(logger), logger: logger}
	credentials := []registryauth.Credential{
		{Registry: host, Username: "acme", Password: "acme-secret", StackPattern: "*", ImagePattern: host + "/acme/*"},
		{Registry: host, Username: "any-stack", Password: "any-secret", StackPattern: "*"},
		{Registry: host, Username: "prod-stacks", Password: "prod-secret", StackPattern: "prod-*"},
		{Registry: host, Username: "this-stack", Password: "this-secret", StackPattern: "prod-web"},
	}

	for _, test := range []struct {
		stack, image, repo, user string
	}{
		{"prod-web", host + "/acme/web", "acme/web", "acme"},
		{"dev-web", host + "/acme/web", "acme/web", "acme"},
		{"prod-web", host + "/other/tool", "other/tool", "this-stack"},
		{"prod-api", host + "/other/tool", "other/tool", "prod-stacks"},
		{"dev-web", host + "/other/tool", "other/tool", "any-stack"},
		{"prod-web", uncoveredHost + "/other/tool", "other/tool", ""},
	} {
		container := containerInfo{stackName: test.stack, containerName: "c", imageName: test.image + ":1"}
		result := service.checkContainerImage(context.Background(), container, credentials, nil)
		if test.user == "" {
			if result.LatestRepoDigest != "" || result.Error == "" {
				t.Errorf("%s %s: expected an unauthenticated failure, got digest %q error %q", test.stack, test.image, result.LatestRepoDigest, result.Error)
			}
			continue
		}
		if want := digestSeenBy(test.user, "/v2/"+test.repo+"/manifests/1"); result.LatestRepoDigest != want {
			t.Errorf("%s %s: registry saw a different credential than %s (digest %q, error %q)", test.stack, test.image, test.user, result.LatestRepoDigest, result.Error)
		}
	}
}
