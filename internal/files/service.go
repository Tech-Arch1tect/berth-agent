package files

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/tech-arch1tect/berth-agent/config"
	"github.com/tech-arch1tect/berth-agent/internal/logging"
	"github.com/tech-arch1tect/berth-agent/internal/validation"

	"go.uber.org/zap"
)

var ErrStackRootPath = errors.New("the stack directory itself cannot be the target")

type Service struct {
	stackLocation string
	maxDownload   int64
	maxUpload     int64
	logger        *logging.Logger
}

func NewService(cfg *config.Config, logger *logging.Logger) *Service {
	return &Service{
		stackLocation: cfg.StackLocation,
		maxDownload:   cfg.MaxDownloadBytes,
		maxUpload:     cfg.MaxUploadBytes,
		logger:        logger.With(zap.String("service", "files")),
	}
}

func (s *Service) openStack(stackName string) (*os.Root, string, error) {
	stackPath, err := validation.SanitizeStackPath(s.stackLocation, stackName)
	if err != nil {
		return nil, "", fmt.Errorf("invalid stack name '%s': %w", stackName, err)
	}

	root, err := os.OpenRoot(stackPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", fmt.Errorf("stack '%s' not found", stackName)
		}
		return nil, "", fmt.Errorf("cannot open stack directory: %w", err)
	}

	return root, stackPath, nil
}

func (s *Service) resolve(stackPath, stackName, requested string) (string, string, error) {
	trimmed := strings.TrimLeft(requested, "/")
	if trimmed == "" {
		return ".", stackPath, nil
	}

	rel := filepath.Clean(trimmed)
	if strings.Contains(rel, "..") {
		s.logger.Warn("path traversal attempt detected",
			zap.String("stack", stackName),
			zap.String("requested_path", requested),
			zap.String("clean_path", rel),
		)
		return "", "", errors.New("path traversal not allowed")
	}

	return rel, filepath.Join(stackPath, rel), nil
}

func (s *Service) resolveSubpath(root *os.Root, stackPath, stackName, requested, action string) (string, string, error) {
	rel, fullPath, err := s.resolve(stackPath, stackName, requested)
	if err != nil {
		return "", "", err
	}
	if isStackRoot(root, rel) {
		return "", "", fmt.Errorf("%w of %s", ErrStackRootPath, action)
	}
	return rel, fullPath, nil
}

func isStackRoot(root *os.Root, rel string) bool {
	if rel == "." {
		return true
	}
	target, err := root.Stat(rel)
	if err != nil {
		return false
	}
	base, err := root.Stat(".")
	if err != nil {
		return false
	}
	return os.SameFile(base, target)
}

func (s *Service) openTarget(stackName, requested string) (*os.Root, string, string, error) {
	root, stackPath, err := s.openStack(stackName)
	if err != nil {
		return nil, "", "", err
	}
	rel, fullPath, err := s.resolve(stackPath, stackName, requested)
	if err != nil {
		_ = root.Close()
		return nil, "", "", err
	}
	return root, rel, fullPath, nil
}

func (s *Service) openSubtarget(stackName, requested, action string) (*os.Root, string, string, error) {
	root, stackPath, err := s.openStack(stackName)
	if err != nil {
		return nil, "", "", err
	}
	rel, fullPath, err := s.resolveSubpath(root, stackPath, stackName, requested, action)
	if err != nil {
		_ = root.Close()
		return nil, "", "", err
	}
	return root, rel, fullPath, nil
}

func (s *Service) openRecursiveTarget(stackName, requested string, recursive bool, action string) (*os.Root, string, string, error) {
	if recursive {
		return s.openSubtarget(stackName, requested, action)
	}
	return s.openTarget(stackName, requested)
}

func readDirectory(root *os.Root, rel string) ([]fs.DirEntry, error) {
	dir, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	return dir.ReadDir(-1)
}

func createTempFile(root *os.Root, rel string, mode os.FileMode) (*os.File, string, error) {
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
		file, err := root.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err == nil {
			return file, tempPath, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("cannot create a unique temporary file for %s", rel)
}

var errOutsideStack = errors.New("path resolves outside stack directory")

func mapRootEscape(err error) error {
	if err != nil && strings.Contains(err.Error(), "path escapes from parent") {
		return errOutsideStack
	}
	return err
}

func resolveFileLink(root *os.Root, rel string) (string, error) {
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
				return "", errOutsideStack
			}
		} else {
			target = filepath.Join(filepath.Dir(rel), target)
		}

		rel = filepath.Clean(target)
		if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return "", errOutsideStack
		}
	}
	return "", errors.New("cannot resolve path: too many levels of symbolic links")
}

func (s *Service) ListDirectory(stackName, path string) (_ *DirectoryListing, err error) {
	defer func() { err = mapRootEscape(err) }()
	root, rel, fullPath, err := s.openTarget(stackName, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	stat, err := root.Stat(rel)
	if err != nil {
		if os.IsNotExist(err) {
			s.logger.Error("directory not found",
				zap.String("operation", "list_directory"),
				zap.String("stack", stackName),
				zap.String("path", path),
				zap.String("full_path", fullPath),
			)
			return nil, fmt.Errorf("path not found: %s", path)
		}
		s.logger.Error("cannot access directory",
			zap.String("operation", "list_directory"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return nil, fmt.Errorf("cannot access path: %w", err)
	}

	if !stat.IsDir() {
		s.logger.Error("path is not a directory",
			zap.String("operation", "list_directory"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.String("full_path", fullPath),
		)
		return nil, fmt.Errorf("path is not a directory: %s", path)
	}

	entries, err := readDirectory(root, rel)
	if err != nil {
		s.logger.Error("cannot read directory",
			zap.String("operation", "list_directory"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return nil, fmt.Errorf("cannot read directory: %w", err)
	}

	s.logger.Debug("listing directory",
		zap.String("operation", "list_directory"),
		zap.String("stack", stackName),
		zap.String("path", path),
		zap.String("full_path", fullPath),
		zap.Int("entry_count", len(entries)),
	)

	var fileEntries []FileEntry
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}

		relativePath := filepath.Join(path, entry.Name())
		if path == "" {
			relativePath = entry.Name()
		}

		fileEntry := FileEntry{
			Name:        entry.Name(),
			Path:        relativePath,
			Size:        info.Size(),
			IsDirectory: entry.IsDir(),
			ModTime:     info.ModTime(),
			Mode:        info.Mode().String(),
		}

		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			fileEntry.OwnerID = stat.Uid
			fileEntry.GroupID = stat.Gid

			if ownerName, err := getUserName(stat.Uid); err == nil {
				fileEntry.Owner = ownerName
			}

			if groupName, err := getGroupName(stat.Gid); err == nil {
				fileEntry.Group = groupName
			}
		}

		if !entry.IsDir() {
			ext := filepath.Ext(entry.Name())
			if ext != "" {
				fileEntry.Extension = strings.ToLower(ext[1:])
			}
		}

		fileEntries = append(fileEntries, fileEntry)
	}

	sort.Slice(fileEntries, func(i, j int) bool {
		if fileEntries[i].IsDirectory != fileEntries[j].IsDirectory {
			return fileEntries[i].IsDirectory
		}
		return fileEntries[i].Name < fileEntries[j].Name
	})

	return &DirectoryListing{
		Path:    path,
		Entries: fileEntries,
	}, nil
}

func (s *Service) ReadFile(stackName, path string) (_ *FileContent, err error) {
	defer func() { err = mapRootEscape(err) }()
	root, rel, fullPath, err := s.openTarget(stackName, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	stat, err := root.Stat(rel)
	if err != nil {
		if os.IsNotExist(err) {
			s.logger.Error("file not found",
				zap.String("operation", "read_file"),
				zap.String("stack", stackName),
				zap.String("path", path),
				zap.String("full_path", fullPath),
			)
			return nil, fmt.Errorf("file not found: %s", path)
		}
		s.logger.Error("cannot access file",
			zap.String("operation", "read_file"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return nil, fmt.Errorf("cannot access file: %w", err)
	}

	if stat.IsDir() {
		s.logger.Error("path is a directory, not a file",
			zap.String("operation", "read_file"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.String("full_path", fullPath),
		)
		return nil, fmt.Errorf("path is a directory, not a file: %s", path)
	}

	if !stat.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}

	if stat.Size() > 10*1024*1024 {
		s.logger.Error("file too large to read",
			zap.String("operation", "read_file"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.String("full_path", fullPath),
			zap.Int64("size", stat.Size()),
			zap.Int64("max_size", 10*1024*1024),
		)
		return nil, errors.New("file too large (>10MB)")
	}

	content, err := root.ReadFile(rel)
	if err != nil {
		s.logger.Error("cannot read file",
			zap.String("operation", "read_file"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return nil, fmt.Errorf("cannot read file: %w", err)
	}

	encoding := "utf-8"
	contentStr := ""

	if utf8.Valid(content) {
		contentStr = string(content)
	} else {
		encoding = "base64"
		contentStr = base64.StdEncoding.EncodeToString(content)
	}

	s.logger.Info("file read successfully",
		zap.String("operation", "read_file"),
		zap.String("stack", stackName),
		zap.String("path", path),
		zap.String("full_path", fullPath),
		zap.Int64("size", stat.Size()),
		zap.String("encoding", encoding),
	)

	return &FileContent{
		Path:     path,
		Content:  contentStr,
		Size:     stat.Size(),
		Encoding: encoding,
	}, nil
}

func (s *Service) OpenFile(stackName, path string) (_ *os.File, _ os.FileInfo, err error) {
	defer func() { err = mapRootEscape(err) }()
	root, rel, _, err := s.openTarget(stackName, path)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = root.Close() }()

	stat, err := root.Stat(rel)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, fmt.Errorf("file not found: %s", path)
		}
		return nil, nil, fmt.Errorf("cannot access file: %w", err)
	}
	if stat.IsDir() {
		return nil, nil, fmt.Errorf("path is a directory, not a file: %s", path)
	}
	if !stat.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s is not a regular file", path)
	}
	if s.maxDownload > 0 && stat.Size() > s.maxDownload {
		s.logger.Warn("file too large to download",
			zap.String("operation", "download_file"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.Int64("size", stat.Size()),
			zap.Int64("max_size", s.maxDownload),
		)
		return nil, nil, fmt.Errorf("file too large (>%dMB)", s.maxDownload/(1024*1024))
	}

	file, err := root.Open(rel)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot read file: %w", err)
	}
	return file, stat, nil
}

func (s *Service) WriteFile(stackName string, req WriteFileRequest) (err error) {
	defer func() { err = mapRootEscape(err) }()
	root, rel, fullPath, err := s.openTarget(stackName, req.Path)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	rel, err = resolveFileLink(root, rel)
	if err != nil {
		return err
	}

	var content []byte
	if req.Encoding == "base64" {
		decoded, err := base64.StdEncoding.DecodeString(req.Content)
		if err != nil {
			s.logger.Error("invalid base64 content",
				zap.String("operation", "write_file"),
				zap.String("stack", stackName),
				zap.String("path", req.Path),
				zap.Error(err),
			)
			return fmt.Errorf("invalid base64 content: %w", err)
		}
		content = decoded
	} else {
		content = []byte(req.Content)
	}

	dir := filepath.Dir(rel)
	if err := root.MkdirAll(dir, 0755); err != nil {
		s.logger.Error("cannot create parent directory",
			zap.String("operation", "write_file"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("directory", dir),
			zap.Error(err),
		)
		return fmt.Errorf("cannot create directory: %w", err)
	}

	fileMode := os.FileMode(0644)
	if req.Mode != nil {
		parsed, err := parseFileMode(*req.Mode)
		if err != nil {
			s.logger.Error("invalid file mode",
				zap.String("operation", "write_file"),
				zap.String("stack", stackName),
				zap.String("path", req.Path),
				zap.String("mode", *req.Mode),
				zap.Error(err),
			)
			return fmt.Errorf("invalid file mode: %w", err)
		}
		fileMode = parsed
	}

	tempFile, tempPath, err := createTempFile(root, rel, fileMode)
	if err == nil {
		_, err = tempFile.Write(content)
		if closeErr := tempFile.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = root.Remove(tempPath)
		}
	}
	if err != nil {
		s.logger.Error("cannot write file",
			zap.String("operation", "write_file"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("full_path", fullPath),
			zap.Int("size", len(content)),
			zap.Error(err),
		)
		return fmt.Errorf("cannot write file: %w", err)
	}

	if err := root.Rename(tempPath, rel); err != nil {
		_ = root.Remove(tempPath)
		s.logger.Error("cannot move file into place",
			zap.String("operation", "write_file"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot move file into place: %w", err)
	}

	if req.OwnerID != nil || req.GroupID != nil {
		uid := -1
		gid := -1

		if req.OwnerID != nil {
			uid = int(*req.OwnerID)
		}
		if req.GroupID != nil {
			gid = int(*req.GroupID)
		}

		if err := root.Chown(rel, uid, gid); err != nil {
			s.logger.Error("cannot change ownership",
				zap.String("operation", "write_file"),
				zap.String("stack", stackName),
				zap.String("path", req.Path),
				zap.String("full_path", fullPath),
				zap.Int("uid", uid),
				zap.Int("gid", gid),
				zap.Error(err),
			)
			return fmt.Errorf("cannot change ownership: %w", err)
		}
	}

	s.logger.Info("file written successfully",
		zap.String("operation", "write_file"),
		zap.String("stack", stackName),
		zap.String("path", req.Path),
		zap.String("full_path", fullPath),
		zap.Int("size", len(content)),
		zap.String("mode", fileMode.String()),
	)

	return nil
}

func (s *Service) CreateDirectory(stackName string, req CreateDirectoryRequest) (err error) {
	defer func() { err = mapRootEscape(err) }()
	root, rel, fullPath, err := s.openTarget(stackName, req.Path)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	dirMode := os.FileMode(0755)
	if req.Mode != nil {
		parsed, err := parseFileMode(*req.Mode)
		if err != nil {
			s.logger.Error("invalid directory mode",
				zap.String("operation", "create_directory"),
				zap.String("stack", stackName),
				zap.String("path", req.Path),
				zap.String("mode", *req.Mode),
				zap.Error(err),
			)
			return fmt.Errorf("invalid directory mode: %w", err)
		}
		dirMode = parsed
	}

	if err := root.MkdirAll(rel, dirMode); err != nil {
		s.logger.Error("cannot create directory",
			zap.String("operation", "create_directory"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot create directory: %w", err)
	}

	if req.OwnerID != nil || req.GroupID != nil {
		uid := -1
		gid := -1

		if req.OwnerID != nil {
			uid = int(*req.OwnerID)
		}
		if req.GroupID != nil {
			gid = int(*req.GroupID)
		}

		if err := root.Chown(rel, uid, gid); err != nil {
			s.logger.Error("cannot change ownership",
				zap.String("operation", "create_directory"),
				zap.String("stack", stackName),
				zap.String("path", req.Path),
				zap.String("full_path", fullPath),
				zap.Int("uid", uid),
				zap.Int("gid", gid),
				zap.Error(err),
			)
			return fmt.Errorf("cannot change ownership: %w", err)
		}
	}

	s.logger.Info("directory created successfully",
		zap.String("operation", "create_directory"),
		zap.String("stack", stackName),
		zap.String("path", req.Path),
		zap.String("full_path", fullPath),
		zap.String("mode", dirMode.String()),
	)

	return nil
}

func (s *Service) GetDirectoryStats(stackName string, req DirectoryStatsRequest) (_ *DirectoryStats, err error) {
	defer func() { err = mapRootEscape(err) }()
	root, rel, _, err := s.openTarget(stackName, req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	entries, err := readDirectory(root, rel)
	if err != nil {
		return nil, fmt.Errorf("cannot read directory: %w", err)
	}

	ownerCounts := make(map[uint32]int)
	groupCounts := make(map[uint32]int)
	modeCounts := make(map[string]int)

	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}

		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			continue
		}

		ownerCounts[stat.Uid]++
		groupCounts[stat.Gid]++
		modeCounts[fmt.Sprintf("%o", info.Mode().Perm())]++
	}

	var mostCommonOwner uint32
	var mostCommonGroup uint32
	var mostCommonMode string
	maxOwnerCount := 0
	maxGroupCount := 0
	maxModeCount := 0

	for uid, count := range ownerCounts {
		if count > maxOwnerCount {
			maxOwnerCount = count
			mostCommonOwner = uid
		}
	}

	for gid, count := range groupCounts {
		if count > maxGroupCount {
			maxGroupCount = count
			mostCommonGroup = gid
		}
	}

	for mode, count := range modeCounts {
		if count > maxModeCount {
			maxModeCount = count
			mostCommonMode = mode
		}
	}

	ownerName, _ := getUserName(mostCommonOwner)
	groupName, _ := getGroupName(mostCommonGroup)

	return &DirectoryStats{
		Path:            req.Path,
		MostCommonOwner: mostCommonOwner,
		MostCommonGroup: mostCommonGroup,
		MostCommonMode:  mostCommonMode,
		OwnerName:       ownerName,
		GroupName:       groupName,
	}, nil
}

func (s *Service) Delete(stackName string, req DeleteRequest) (err error) {
	defer func() { err = mapRootEscape(err) }()
	root, rel, fullPath, err := s.openSubtarget(stackName, req.Path, "a delete")
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	stat, err := root.Lstat(rel)
	if err != nil {
		if os.IsNotExist(err) {
			s.logger.Debug("path already deleted",
				zap.String("operation", "delete"),
				zap.String("stack", stackName),
				zap.String("path", req.Path),
				zap.String("full_path", fullPath),
			)
			return nil
		}
		s.logger.Error("cannot access path for deletion",
			zap.String("operation", "delete"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot access path: %w", err)
	}

	isDirectory := stat.IsDir()

	if isDirectory {
		if err := root.RemoveAll(rel); err != nil {
			s.logger.Error("cannot delete directory",
				zap.String("operation", "delete"),
				zap.String("stack", stackName),
				zap.String("path", req.Path),
				zap.String("full_path", fullPath),
				zap.Error(err),
			)
			return fmt.Errorf("cannot delete directory: %w", err)
		}
	} else {
		if err := root.Remove(rel); err != nil {
			s.logger.Error("cannot delete file",
				zap.String("operation", "delete"),
				zap.String("stack", stackName),
				zap.String("path", req.Path),
				zap.String("full_path", fullPath),
				zap.Error(err),
			)
			return fmt.Errorf("cannot delete file: %w", err)
		}
	}

	s.logger.Info("deleted successfully",
		zap.String("operation", "delete"),
		zap.String("stack", stackName),
		zap.String("path", req.Path),
		zap.String("full_path", fullPath),
		zap.Bool("is_directory", isDirectory),
	)

	return nil
}

func (s *Service) Rename(stackName string, req RenameRequest) (err error) {
	defer func() { err = mapRootEscape(err) }()
	root, stackPath, err := s.openStack(stackName)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	oldRel, oldFullPath, err := s.resolveSubpath(root, stackPath, stackName, req.OldPath, "a rename")
	if err != nil {
		return fmt.Errorf("invalid source path: %w", err)
	}

	newRel, newFullPath, err := s.resolveSubpath(root, stackPath, stackName, req.NewPath, "a rename")
	if err != nil {
		return fmt.Errorf("invalid destination path: %w", err)
	}

	if _, err := root.Lstat(oldRel); os.IsNotExist(err) {
		s.logger.Error("source path not found for rename",
			zap.String("operation", "rename"),
			zap.String("stack", stackName),
			zap.String("old_path", req.OldPath),
			zap.String("new_path", req.NewPath),
		)
		return fmt.Errorf("source path not found: %s", req.OldPath)
	}

	if _, err := root.Lstat(newRel); err == nil {
		s.logger.Error("destination path already exists",
			zap.String("operation", "rename"),
			zap.String("stack", stackName),
			zap.String("old_path", req.OldPath),
			zap.String("new_path", req.NewPath),
		)
		return fmt.Errorf("destination path already exists: %s", req.NewPath)
	}

	dir := filepath.Dir(newRel)
	if err := root.MkdirAll(dir, 0755); err != nil {
		s.logger.Error("cannot create destination directory for rename",
			zap.String("operation", "rename"),
			zap.String("stack", stackName),
			zap.String("old_path", req.OldPath),
			zap.String("new_path", req.NewPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot create destination directory: %w", err)
	}

	if err := root.Rename(oldRel, newRel); err != nil {
		s.logger.Error("cannot rename path",
			zap.String("operation", "rename"),
			zap.String("stack", stackName),
			zap.String("old_path", req.OldPath),
			zap.String("new_path", req.NewPath),
			zap.String("old_full_path", oldFullPath),
			zap.String("new_full_path", newFullPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot rename: %w", err)
	}

	s.logger.Info("renamed successfully",
		zap.String("operation", "rename"),
		zap.String("stack", stackName),
		zap.String("old_path", req.OldPath),
		zap.String("new_path", req.NewPath),
		zap.String("old_full_path", oldFullPath),
		zap.String("new_full_path", newFullPath),
	)

	return nil
}

func (s *Service) Copy(stackName string, req CopyRequest) (err error) {
	defer func() { err = mapRootEscape(err) }()
	root, stackPath, err := s.openStack(stackName)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	sourceRel, sourceFullPath, err := s.resolveSubpath(root, stackPath, stackName, req.SourcePath, "a copy")
	if err != nil {
		return fmt.Errorf("invalid source path: %w", err)
	}

	targetRel, targetFullPath, err := s.resolveSubpath(root, stackPath, stackName, req.TargetPath, "a copy")
	if err != nil {
		return fmt.Errorf("invalid target path: %w", err)
	}

	sourceStat, err := root.Stat(sourceRel)
	if err != nil {
		if os.IsNotExist(err) {
			s.logger.Error("source path not found for copy",
				zap.String("operation", "copy"),
				zap.String("stack", stackName),
				zap.String("source_path", req.SourcePath),
				zap.String("target_path", req.TargetPath),
			)
			return fmt.Errorf("source path not found: %s", req.SourcePath)
		}
		s.logger.Error("cannot access source path for copy",
			zap.String("operation", "copy"),
			zap.String("stack", stackName),
			zap.String("source_path", req.SourcePath),
			zap.String("target_path", req.TargetPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot access source path: %w", err)
	}

	if !sourceStat.IsDir() && !sourceStat.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", req.SourcePath)
	}

	if targetRel == sourceRel || strings.HasPrefix(targetRel, sourceRel+string(filepath.Separator)) {
		return fmt.Errorf("cannot copy %s into itself: %s", req.SourcePath, req.TargetPath)
	}

	if sourceStat.IsDir() && targetInsideSource(root, sourceStat, targetRel) {
		return fmt.Errorf("cannot copy %s into itself: %s", req.SourcePath, req.TargetPath)
	}

	if _, err := root.Lstat(targetRel); err == nil {
		s.logger.Error("target path already exists",
			zap.String("operation", "copy"),
			zap.String("stack", stackName),
			zap.String("source_path", req.SourcePath),
			zap.String("target_path", req.TargetPath),
		)
		return fmt.Errorf("target path already exists: %s", req.TargetPath)
	}

	dir := filepath.Dir(targetRel)
	if err := root.MkdirAll(dir, 0755); err != nil {
		s.logger.Error("cannot create target directory for copy",
			zap.String("operation", "copy"),
			zap.String("stack", stackName),
			zap.String("source_path", req.SourcePath),
			zap.String("target_path", req.TargetPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot create target directory: %w", err)
	}

	isDirectory := sourceStat.IsDir()

	var copyErr error
	if isDirectory {
		copyErr = s.copyDirectory(root, sourceRel, targetRel)
	} else {
		copyErr = s.copyFile(root, sourceRel, targetRel)
	}

	if copyErr != nil {
		s.logger.Error("cannot copy path",
			zap.String("operation", "copy"),
			zap.String("stack", stackName),
			zap.String("source_path", req.SourcePath),
			zap.String("target_path", req.TargetPath),
			zap.String("source_full_path", sourceFullPath),
			zap.String("target_full_path", targetFullPath),
			zap.Bool("is_directory", isDirectory),
			zap.Error(copyErr),
		)
		return copyErr
	}

	s.logger.Info("copied successfully",
		zap.String("operation", "copy"),
		zap.String("stack", stackName),
		zap.String("source_path", req.SourcePath),
		zap.String("target_path", req.TargetPath),
		zap.String("source_full_path", sourceFullPath),
		zap.String("target_full_path", targetFullPath),
		zap.Bool("is_directory", isDirectory),
	)

	return nil
}

func targetInsideSource(root *os.Root, sourceStat os.FileInfo, targetRel string) bool {
	for dir := filepath.Dir(targetRel); ; dir = filepath.Dir(dir) {
		if info, err := root.Stat(dir); err == nil && os.SameFile(info, sourceStat) {
			return true
		}
		if dir == "." {
			return false
		}
	}
}

func (s *Service) copyFile(root *os.Root, src, dst string) error {
	sourceFile, err := root.Open(src)
	if err != nil {
		return fmt.Errorf("cannot open source file: %w", err)
	}
	defer func() { _ = sourceFile.Close() }()

	sourceInfo, err := sourceFile.Stat()
	if err != nil {
		return fmt.Errorf("cannot get source file info: %w", err)
	}

	destFile, err := root.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return fmt.Errorf("cannot create destination file: %w", err)
	}
	defer func() { _ = destFile.Close() }()

	if _, err := io.Copy(destFile, sourceFile); err != nil {
		return fmt.Errorf("cannot copy file: %w", err)
	}

	if err := destFile.Chmod(sourceInfo.Mode().Perm()); err != nil {
		return fmt.Errorf("cannot set file permissions: %w", err)
	}

	return nil
}

func (s *Service) copyDirectory(root *os.Root, src, dst string) error {
	sourceInfo, err := root.Stat(src)
	if err != nil {
		return fmt.Errorf("cannot get source directory info: %w", err)
	}

	if err := root.MkdirAll(dst, sourceInfo.Mode().Perm()); err != nil {
		return fmt.Errorf("cannot create destination directory: %w", err)
	}

	entries, err := readDirectory(root, src)
	if err != nil {
		return fmt.Errorf("cannot read source directory: %w", err)
	}

	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			s.logger.Debug("skipping symlink during directory copy",
				zap.String("path", filepath.Join(src, entry.Name())),
			)
			continue
		}

		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())

		if entry.IsDir() {
			if err := s.copyDirectory(root, srcPath, dstPath); err != nil {
				return err
			}
		} else if !entry.Type().IsRegular() {
			s.logger.Debug("skipping special file during directory copy",
				zap.String("path", srcPath),
			)
		} else {
			if err := s.copyFile(root, srcPath, dstPath); err != nil {
				return err
			}
		}
	}

	return nil
}

func (s *Service) WriteUploadedFile(stackName, path string, src io.Reader, size int64, mode *string, ownerID *uint32, groupID *uint32) (err error) {
	defer func() { err = mapRootEscape(err) }()
	root, rel, fullPath, err := s.openTarget(stackName, path)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	rel, err = resolveFileLink(root, rel)
	if err != nil {
		return err
	}

	if s.maxUpload > 0 && size > s.maxUpload {
		s.logger.Error("uploaded file too large",
			zap.String("operation", "upload_file"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.Int64("size", size),
			zap.Int64("max_size", s.maxUpload),
		)
		return fmt.Errorf("file too large (>%dMB)", s.maxUpload/(1024*1024))
	}

	dir := filepath.Dir(rel)
	if err := root.MkdirAll(dir, 0755); err != nil {
		s.logger.Error("cannot create directory for upload",
			zap.String("operation", "upload_file"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.String("directory", dir),
			zap.Error(err),
		)
		return fmt.Errorf("cannot create directory: %w", err)
	}

	destFile, tempPath, err := createTempFile(root, rel, 0o666)
	if err != nil {
		s.logger.Error("cannot create upload file",
			zap.String("operation", "upload_file"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot create file: %w", err)
	}
	defer func() { _ = destFile.Close() }()

	if _, err := io.Copy(destFile, src); err != nil {
		_ = root.Remove(tempPath)
		s.logger.Error("cannot write uploaded file",
			zap.String("operation", "upload_file"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot write file: %w", err)
	}

	if err := destFile.Close(); err != nil {
		_ = root.Remove(tempPath)
		s.logger.Error("cannot close uploaded file",
			zap.String("operation", "upload_file"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot close file: %w", err)
	}

	if err := root.Rename(tempPath, rel); err != nil {
		_ = root.Remove(tempPath)
		s.logger.Error("cannot move uploaded file into place",
			zap.String("operation", "upload_file"),
			zap.String("stack", stackName),
			zap.String("path", path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot move file into place: %w", err)
	}

	if mode != nil {
		parsed, err := parseFileMode(*mode)
		if err != nil {
			s.logger.Error("invalid file mode for upload",
				zap.String("operation", "upload_file"),
				zap.String("stack", stackName),
				zap.String("path", path),
				zap.String("mode", *mode),
				zap.Error(err),
			)
			return fmt.Errorf("invalid file mode: %w", err)
		}
		if err := root.Chmod(rel, parsed); err != nil {
			s.logger.Error("cannot set permissions on uploaded file",
				zap.String("operation", "upload_file"),
				zap.String("stack", stackName),
				zap.String("path", path),
				zap.String("full_path", fullPath),
				zap.Error(err),
			)
			return fmt.Errorf("cannot set file permissions: %w", err)
		}
	}

	if ownerID != nil || groupID != nil {
		uid := -1
		gid := -1

		if ownerID != nil {
			uid = int(*ownerID)
		}
		if groupID != nil {
			gid = int(*groupID)
		}

		if err := root.Chown(rel, uid, gid); err != nil {
			s.logger.Error("cannot change ownership of uploaded file",
				zap.String("operation", "upload_file"),
				zap.String("stack", stackName),
				zap.String("path", path),
				zap.String("full_path", fullPath),
				zap.Int("uid", uid),
				zap.Int("gid", gid),
				zap.Error(err),
			)
			return fmt.Errorf("cannot change ownership: %w", err)
		}
	}

	s.logger.Info("file uploaded successfully",
		zap.String("operation", "upload_file"),
		zap.String("stack", stackName),
		zap.String("path", path),
		zap.String("full_path", fullPath),
		zap.Int64("size", size),
	)

	return nil
}
func (s *Service) Chmod(stackName string, req ChmodRequest) (err error) {
	defer func() { err = mapRootEscape(err) }()
	root, rel, fullPath, err := s.openRecursiveTarget(stackName, req.Path, req.Recursive, "a recursive chmod")
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	stat, err := root.Stat(rel)
	if os.IsNotExist(err) {
		s.logger.Error("path not found for chmod",
			zap.String("operation", "chmod"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("full_path", fullPath),
		)
		return fmt.Errorf("path not found: %s", req.Path)
	}
	if err != nil {
		s.logger.Error("cannot stat path for chmod",
			zap.String("operation", "chmod"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot stat path: %w", err)
	}

	mode, err := parseFileMode(req.Mode)
	if err != nil {
		s.logger.Error("invalid file mode for chmod",
			zap.String("operation", "chmod"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("mode", req.Mode),
			zap.Error(err),
		)
		return fmt.Errorf("invalid file mode '%s': %w", req.Mode, err)
	}

	if req.Recursive && stat.IsDir() {
		err := s.chmodRecursive(root, rel, mode)
		if err != nil {
			return err
		}
		s.logger.Info("permissions changed recursively",
			zap.String("operation", "chmod"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("full_path", fullPath),
			zap.String("mode", mode.String()),
			zap.Bool("recursive", true),
		)
		return nil
	}

	if err := root.Chmod(rel, mode); err != nil {
		s.logger.Error("cannot change permissions",
			zap.String("operation", "chmod"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("full_path", fullPath),
			zap.String("mode", mode.String()),
			zap.Error(err),
		)
		return fmt.Errorf("cannot change permissions: %w", err)
	}

	s.logger.Info("permissions changed",
		zap.String("operation", "chmod"),
		zap.String("stack", stackName),
		zap.String("path", req.Path),
		zap.String("full_path", fullPath),
		zap.String("mode", mode.String()),
		zap.Bool("recursive", false),
	)

	return nil
}

func (s *Service) chmodRecursive(root *os.Root, rel string, mode os.FileMode) error {
	return fs.WalkDir(root.FS(), rel, func(walkPath string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.Type()&fs.ModeSymlink != 0 {
			s.logger.Debug("skipping symlink during recursive chmod",
				zap.String("path", walkPath),
			)
			return nil
		}

		if chmodErr := root.Chmod(walkPath, mode); chmodErr != nil {
			return fmt.Errorf("cannot change permissions for %s: %w", walkPath, chmodErr)
		}

		return nil
	})
}

func (s *Service) Chown(stackName string, req ChownRequest) (err error) {
	defer func() { err = mapRootEscape(err) }()
	root, rel, fullPath, err := s.openRecursiveTarget(stackName, req.Path, req.Recursive, "a recursive chown")
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	stat, err := root.Stat(rel)
	if os.IsNotExist(err) {
		s.logger.Error("path not found for chown",
			zap.String("operation", "chown"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("full_path", fullPath),
		)
		return fmt.Errorf("path not found: %s", req.Path)
	}
	if err != nil {
		s.logger.Error("cannot stat path for chown",
			zap.String("operation", "chown"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("full_path", fullPath),
			zap.Error(err),
		)
		return fmt.Errorf("cannot stat path: %w", err)
	}

	var uid, gid int = -1, -1

	if req.OwnerID != nil {
		uid = int(*req.OwnerID)
	}

	if req.GroupID != nil {
		gid = int(*req.GroupID)
	}

	if uid == -1 && gid == -1 {
		s.logger.Error("no owner or group specified for chown",
			zap.String("operation", "chown"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
		)
		return fmt.Errorf("either owner_id or group_id must be specified")
	}

	if req.Recursive && stat.IsDir() {
		err := s.chownRecursive(root, rel, uid, gid)
		if err != nil {
			return err
		}
		s.logger.Info("ownership changed recursively",
			zap.String("operation", "chown"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("full_path", fullPath),
			zap.Int("uid", uid),
			zap.Int("gid", gid),
			zap.Bool("recursive", true),
		)
		return nil
	}

	if err := root.Chown(rel, uid, gid); err != nil {
		s.logger.Error("cannot change ownership",
			zap.String("operation", "chown"),
			zap.String("stack", stackName),
			zap.String("path", req.Path),
			zap.String("full_path", fullPath),
			zap.Int("uid", uid),
			zap.Int("gid", gid),
			zap.Error(err),
		)
		return fmt.Errorf("cannot change ownership: %w", err)
	}

	s.logger.Info("ownership changed",
		zap.String("operation", "chown"),
		zap.String("stack", stackName),
		zap.String("path", req.Path),
		zap.String("full_path", fullPath),
		zap.Int("uid", uid),
		zap.Int("gid", gid),
		zap.Bool("recursive", false),
	)

	return nil
}

func (s *Service) chownRecursive(root *os.Root, rel string, uid, gid int) error {
	return fs.WalkDir(root.FS(), rel, func(walkPath string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.Type()&fs.ModeSymlink != 0 {
			s.logger.Debug("skipping symlink during recursive chown",
				zap.String("path", walkPath),
			)
			return nil
		}

		if chownErr := root.Chown(walkPath, uid, gid); chownErr != nil {
			return fmt.Errorf("cannot change ownership for %s: %w", walkPath, chownErr)
		}

		return nil
	})
}

func parseFileMode(modeStr string) (os.FileMode, error) {
	if len(modeStr) != 3 && len(modeStr) != 4 {
		return 0, fmt.Errorf("mode must be 3 or 4 digit octal number (e.g., 755, 0644)")
	}

	mode, err := strconv.ParseUint(modeStr, 8, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid octal mode: %w", err)
	}

	parsed := os.FileMode(mode)
	if parsed&^os.ModePerm != 0 {
		return 0, fmt.Errorf("special permission bits (setuid, setgid, sticky) are not allowed")
	}

	return parsed, nil
}

func getUserName(uid uint32) (string, error) {
	u, err := user.LookupId(fmt.Sprintf("%d", uid))
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

func getGroupName(gid uint32) (string, error) {
	g, err := user.LookupGroupId(fmt.Sprintf("%d", gid))
	if err != nil {
		return "", err
	}
	return g.Name, nil
}
