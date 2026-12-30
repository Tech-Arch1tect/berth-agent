package stackfile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var (
	ErrAlreadyExists = errors.New("already exists")
	ErrOutsideStack  = errors.New("path resolves outside stack directory")
)

type Attributes struct {
	Mode os.FileMode
	UID  int
	GID  int
}

func AttributesFor(root *os.Root, rel string, newFileMode os.FileMode) (Attributes, error) {
	attributes := Attributes{Mode: newFileMode, UID: -1, GID: -1}

	info, err := root.Lstat(rel)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return attributes, fmt.Errorf("cannot access file: %w", err)
	}
	if err == nil && info.Mode().IsRegular() {
		attributes.Mode = info.Mode().Perm()
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			attributes.UID, attributes.GID = int(stat.Uid), int(stat.Gid)
		}
	}
	return attributes, nil
}

func (a Attributes) apply(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("cannot access file: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	ownerMatches := ok && (a.UID == -1 || a.UID == int(stat.Uid)) && (a.GID == -1 || a.GID == int(stat.Gid))
	if !ownerMatches {
		if err := file.Chown(a.UID, a.GID); err != nil {
			return fmt.Errorf("cannot set file ownership: %w", err)
		}
	}
	if err := file.Chmod(a.Mode); err != nil {
		return fmt.Errorf("cannot set file permissions: %w", err)
	}
	return nil
}

func Write(root *os.Root, rel string, src io.Reader, attributes Attributes, createOnly bool) (err error) {
	var file *os.File
	path := rel
	if createOnly {
		file, err = root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	} else {
		file, path, err = createTempFile(root, rel)
	}
	if err != nil {
		return RefusedWhenInUse(rel, "cannot create file", err)
	}
	defer func() {
		if err != nil {
			_ = root.Remove(path)
		}
	}()

	_, err = io.Copy(file, src)
	if err == nil {
		err = attributes.apply(file)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("cannot write file: %w", err)
	}

	if !createOnly {
		if err := root.Rename(path, rel); err != nil {
			return fmt.Errorf("cannot move file into place: %w", err)
		}
	}
	return nil
}

func createTempFile(root *os.Root, rel string) (*os.File, string, error) {
	dir, base := filepath.Split(rel)
	if len(base) > 200 {
		base = base[:200]
	}
	for range 16 {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return nil, "", err
		}
		tempPath := dir + "." + base + "." + hex.EncodeToString(suffix[:]) + ".tmp"
		file, err := root.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return file, tempPath, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("cannot create a unique temporary file for %s", rel)
}

func RefusedWhenInUse(rel, action string, err error) error {
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s %w", rel, ErrAlreadyExists)
	}
	return fmt.Errorf("%s: %w", action, err)
}

func ResolveLink(root *os.Root, rel string) (string, error) {
	for range 40 {
		info, err := root.Lstat(rel)
		if err != nil {
			if os.IsNotExist(err) {
				return rel, nil
			}
			return "", fmt.Errorf("cannot resolve path: %w", err)
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			return rel, nil
		}

		target, err := root.Readlink(rel)
		if err != nil {
			return "", fmt.Errorf("cannot resolve path: %w", err)
		}
		if filepath.IsAbs(target) {
			target, err = filepath.Rel(root.Name(), target)
			if err != nil {
				return "", ErrOutsideStack
			}
		} else {
			target = filepath.Join(filepath.Dir(rel), target)
		}

		rel = filepath.Clean(target)
		if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return "", ErrOutsideStack
		}
	}
	return "", errors.New("cannot resolve path: too many levels of symbolic links")
}
