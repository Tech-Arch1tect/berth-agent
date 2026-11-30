package backup

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
)

func TestSecretsComponentOnlyWhenTheStackHasSecrets(t *testing.T) {
	root := t.TempDir()
	secrets := filepath.Join(root, "secrets")
	backups := filepath.Join(root, "backups")

	component, err := secretsComponent(secrets, backups, "demo")
	if err != nil || component != nil {
		t.Fatalf("no secrets directory: %+v %v", component, err)
	}
	if err := os.MkdirAll(filepath.Join(secrets, "demo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secrets, "demo", ".tmp-1"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	component, err = secretsComponent(secrets, backups, "demo")
	if err != nil || component != nil {
		t.Fatalf("only a temporary file: %+v %v", component, err)
	}
	if err := os.WriteFile(filepath.Join(secrets, "demo", "db_password"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	component, err = secretsComponent(secrets, backups, "demo")
	if err != nil || component == nil {
		t.Fatalf("with a secret: %+v %v", component, err)
	}
	if component.ID != "secrets" || component.Kind != KindSecrets || component.SourcePath != filepath.Join(secrets, "demo") {
		t.Fatalf("component %+v", component)
	}
	mount, err := componentSourceMount(*component)
	if err != nil || mount.Source != component.SourcePath || !mount.ReadOnly {
		t.Fatalf("source mount %+v %v", mount, err)
	}
	if _, err := secretsComponent(secrets, filepath.Join(secrets, "demo", "repo"), "demo"); err == nil {
		t.Fatal("a backup location inside the secrets directory was accepted")
	}
	if _, err := secretsComponent(secrets, backups, "../demo"); err == nil {
		t.Fatal("a traversing stack name was accepted")
	}
}

func TestSecretsRestoreTargetIsLockedAndOrderedEarly(t *testing.T) {
	root := t.TempDir()
	secrets := filepath.Join(root, "secrets")
	if err := os.MkdirAll(secrets, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(secrets, "demo")
	if err := prepareSecretsRestoreTarget(secrets, dir); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{secrets, dir} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v", path, info, err)
		}
	}

	components := []Component{{Kind: KindVolume}, {Kind: KindBindMount}, {Kind: KindSecrets}, {Kind: KindStackDirectory}}
	orderComponentsForRestore(components)
	if components[0].Kind != KindStackDirectory || components[1].Kind != KindSecrets {
		t.Fatalf("restore order %+v", components)
	}
	target, err := restoreTargetMount(Component{ID: "secrets", Kind: KindSecrets, SourcePath: dir})
	if err != nil || target.Source != dir || target.ReadOnly {
		t.Fatalf("restore target %+v %v", target, err)
	}
}

func TestRebuiltSecretsComponentPointsAtTheStacksSecrets(t *testing.T) {
	component := componentFromSnapshot(snapshotJSON{ID: "abc"}, "secrets", "/opt/compose/demo", "/var/lib/berth/secrets/demo")
	if component.Kind != KindSecrets || component.SourcePath != "/var/lib/berth/secrets/demo" {
		t.Fatalf("rebuilt component %+v", component)
	}
}

func TestSecretsComponentCannotBeBrowsedOrDownloaded(t *testing.T) {
	logger, err := logging.NewLogger("error")
	if err != nil {
		t.Fatal(err)
	}
	persistence, err := NewRunPersistence(t.TempDir(), logger)
	if err != nil {
		t.Fatal(err)
	}
	run := &Run{ID: "11111111-1111-1111-1111-111111111111", StackName: "demo", Status: StatusCompleted, Components: []Component{
		{ID: "stack-directory", Kind: KindStackDirectory, SnapshotID: strings.Repeat("a", 64)},
		{ID: "secrets", Kind: KindSecrets, SnapshotID: strings.Repeat("b", 64)},
	}}
	if err := persistence.PersistRun(run); err != nil {
		t.Fatal(err)
	}
	service := &Service{persistence: persistence}

	if _, _, err := service.findSnapshotComponent("demo", run.ID, "secrets"); !errors.Is(err, ErrComponentNotBrowsable) {
		t.Fatalf("secrets component: %v", err)
	}
	if _, component, err := service.findSnapshotComponent("demo", run.ID, "stack-directory"); err != nil || component.ID != "stack-directory" {
		t.Fatalf("stack directory: %v", err)
	}

	recorder := httptest.NewRecorder()
	c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), recorder)
	if err := (&Handler{}).sendBrowseError(c, ErrComponentNotBrowsable); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status %d", recorder.Code)
	}
}
