package composepolicy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var ErrGrantsUnreadable = errors.New("the stack's compose grants file cannot be read")

type store struct {
	dir string
}

func (s store) path(stackName string) string {
	return filepath.Join(s.dir, stackName+".json")
}

func (s store) load(stackName string) (Grants, error) {
	content, err := os.ReadFile(s.path(stackName))
	if errors.Is(err, os.ErrNotExist) {
		return Grants{}, nil
	}
	if err != nil {
		return Grants{}, fmt.Errorf("%w: %v", ErrGrantsUnreadable, err)
	}
	grants, err := decodeGrants(bytes.NewReader(content))
	if err != nil {
		return Grants{}, fmt.Errorf("%w: %v", ErrGrantsUnreadable, err)
	}
	return grants, nil
}

func (s store) others(stackName string) (map[string]Grants, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]Grants{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrGrantsUnreadable, err)
	}
	others := make(map[string]Grants)
	for _, entry := range entries {
		name, isGrants := strings.CutSuffix(entry.Name(), ".json")
		if !isGrants || strings.HasPrefix(name, ".") || name == stackName {
			continue
		}
		grants, err := s.load(name)
		if err != nil {
			return nil, fmt.Errorf("stack %q: %w", name, err)
		}
		others[name] = grants
	}
	return others, nil
}

func (s store) remove(stackName string) (bool, error) {
	err := os.Remove(s.path(stackName))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (s store) save(stackName string, grants Grants) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	content, err := json.MarshalIndent(grants, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(s.dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(content); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Chmod(0o600); err != nil {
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
	return os.Rename(temp.Name(), s.path(stackName))
}

func decodeGrants(reader io.Reader) (Grants, error) {
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	var grants Grants
	if err := decoder.Decode(&grants); err != nil {
		return Grants{}, err
	}
	if decoder.More() {
		return Grants{}, errors.New("unexpected data after the grants document")
	}
	return grants, nil
}
