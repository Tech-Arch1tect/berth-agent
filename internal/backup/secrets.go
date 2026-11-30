package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tech-arch1tect/berth-agent/internal/validation"
)

const secretsDirectoryMode = 0o700

var ErrComponentNotBrowsable = errors.New("secrets cannot be browsed or downloaded")

func secretsComponent(secretsLocation, backupLocation, stackName string) (*Component, error) {
	if err := validation.ValidateStackName(stackName); err != nil {
		return nil, err
	}
	dir := filepath.Join(filepath.Clean(secretsLocation), stackName)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the stack's secrets directory: %w", err)
	}
	hasSecret := false
	for _, entry := range entries {
		if entry.Type().IsRegular() && !strings.HasPrefix(entry.Name(), ".") {
			hasSecret = true
			break
		}
	}
	if !hasSecret {
		return nil, nil
	}
	if err := checkNoOverlap(filepath.Clean(backupLocation), dir, "stack secrets directory"); err != nil {
		return nil, err
	}
	return &Component{ID: string(KindSecrets), Kind: KindSecrets, SourcePath: dir}, nil
}

func prepareSecretsRestoreTarget(secretsLocation, dir string) error {
	for _, path := range []string{filepath.Clean(secretsLocation), dir} {
		if err := os.MkdirAll(path, secretsDirectoryMode); err != nil {
			return fmt.Errorf("failed to create the secrets directory %s: %w", path, err)
		}
		if err := os.Chmod(path, secretsDirectoryMode); err != nil {
			return fmt.Errorf("failed to lock the secrets directory %s: %w", path, err)
		}
	}
	return nil
}
