package secrets

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"github.com/tech-arch1tect/berth-agent/internal/validation"
	"go.uber.org/zap"
)

const (
	MaxValueBytes   = 64 * 1024
	generatedBytes  = 32
	directoryMode   = 0o700
	secretFileMode  = 0o644
	temporaryPrefix = ".tmp-"
)

var (
	ErrStackNotFound     = errors.New("stack not found")
	ErrInvalidSecretName = errors.New("secret name must be 1 to 128 letters, digits, dots, dashes or underscores and must not start with a dot")
	ErrSecretNotFound    = errors.New("secret not found")
	ErrValueTooLarge     = fmt.Errorf("secret value must be at most %d bytes", MaxValueBytes)
	ErrValueEmpty        = errors.New("secret value must not be empty")
	ErrUnsafePath        = errors.New("secret path is not a regular file or directory inside the secrets location")

	secretNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,127}$`)
)

type Secret struct {
	Name      string    `json:"name"`
	UpdatedAt time.Time `json:"updated_at"`
	Path      string    `json:"path"`
}

type Service struct {
	stackLocation   string
	secretsLocation string
	logger          *logging.Logger
}

func NewService(cfg *config.Config, logger *logging.Logger) *Service {
	return &Service{
		stackLocation:   cfg.StackLocation,
		secretsLocation: cfg.SecretsLocation,
		logger:          logger.With(zap.String("service", "secrets")),
	}
}

func (s *Service) List(stackName string) ([]Secret, error) {
	dir, err := s.stackSecretsDir(stackName)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Secret{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := []Secret{}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !secretNamePattern.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		result = append(result, Secret{Name: entry.Name(), UpdatedAt: info.ModTime().UTC(), Path: filepath.Join(dir, entry.Name())})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

func (s *Service) Set(stackName, name string, value []byte) error {
	if len(value) == 0 {
		return ErrValueEmpty
	}
	if len(value) > MaxValueBytes {
		return ErrValueTooLarge
	}
	return s.write(stackName, name, value)
}

func (s *Service) Generate(stackName, name string) error {
	raw := make([]byte, generatedBytes)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	return s.write(stackName, name, []byte(base64.RawURLEncoding.EncodeToString(raw)))
}

func (s *Service) Delete(stackName, name string) error {
	path, err := s.secretPath(stackName, name)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return ErrSecretNotFound
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrUnsafePath
	}
	return os.Remove(path)
}

func (s *Service) write(stackName, name string, value []byte) error {
	path, err := s.secretPath(stackName, name)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return ErrUnsafePath
	}
	dir := filepath.Dir(path)
	if err := ensurePrivateDir(s.secretsLocation); err != nil {
		return err
	}
	if err := ensurePrivateDir(dir); err != nil {
		return err
	}

	temp, err := os.CreateTemp(dir, temporaryPrefix+"*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if _, err := temp.Write(value); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Chmod(secretFileMode); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		return err
	}
	s.logger.Info("secret written", zap.String("stack", stackName), zap.String("secret", name))
	return nil
}

func (s *Service) stackSecretsDir(stackName string) (string, error) {
	stackPath, err := validation.SanitizeStackPath(s.stackLocation, stackName)
	if err != nil {
		return "", ErrStackNotFound
	}
	if info, err := os.Stat(stackPath); err != nil || !info.IsDir() {
		return "", ErrStackNotFound
	}
	dir := filepath.Join(s.secretsLocation, stackName)
	if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
		return "", ErrUnsafePath
	}
	return dir, nil
}

func (s *Service) secretPath(stackName, name string) (string, error) {
	if !secretNamePattern.MatchString(name) {
		return "", ErrInvalidSecretName
	}
	dir, err := s.stackSecretsDir(stackName)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

func ensurePrivateDir(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, directoryMode); err != nil {
			return err
		}
		return os.Chmod(dir, directoryMode)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return ErrUnsafePath
	}
	if info.Mode().Perm() != directoryMode {
		return os.Chmod(dir, directoryMode)
	}
	return nil
}
