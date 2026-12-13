package operations

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/tech-arch1tect/berth-agent/composeoptions"
	"github.com/tech-arch1tect/berth-agent/internal/archive"
	"github.com/tech-arch1tect/berth-agent/internal/registryauth"
	"github.com/tech-arch1tect/berth-agent/internal/validation"
)

var (
	ErrInvalidCommand   = composeoptions.ErrInvalidCommand
	ErrInvalidOption    = composeoptions.ErrInvalidOption
	ErrCommandInjection = composeoptions.ErrCommandInjection
	ErrInvalidRegistry  = errors.New("invalid registry credential")
)

var registryHostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)

func validateRegistryCredential(cred registryauth.Credential) error {
	if !registryHostPattern.MatchString(cred.Registry) {
		return fmt.Errorf("%w: registry %q must be a host name with an optional port", ErrInvalidRegistry, cred.Registry)
	}
	if cred.Username == "" || strings.HasPrefix(cred.Username, "-") || strings.ContainsAny(cred.Username, "\r\n") {
		return fmt.Errorf("%w: the username for %s is not usable", ErrInvalidRegistry, cred.Registry)
	}
	return nil
}

var validCommands = map[string]bool{
	"up":              true,
	"down":            true,
	"start":           true,
	"stop":            true,
	"restart":         true,
	"pull":            true,
	"create-archive":  true,
	"extract-archive": true,
	"create-backup":   true,
	"restore-backup":  true,
	"exec":            true,
}

const (
	maxExecTimeoutSeconds = 86400
	maxExecArguments      = 256
	maxExecOutputBytes    = 64 << 10
)

func ValidateOperationRequest(req OperationRequest, maxScale int) error {
	if !validCommands[req.Command] {
		return ErrInvalidCommand
	}

	isBackupCommand := req.Command == "create-backup" || req.Command == "restore-backup"
	if isBackupCommand && req.BackupPassword == "" {
		return fmt.Errorf("%w: %s requires a backup password; enable backups and set an encryption password for this server in berth", ErrInvalidOption, req.Command)
	}
	if !isBackupCommand && req.BackupPassword != "" {
		return fmt.Errorf("%w: %s does not accept a backup password", ErrInvalidOption, req.Command)
	}
	if !isBackupCommand && req.S3Repository != nil {
		return fmt.Errorf("%w: %s does not accept a backup repository", ErrInvalidOption, req.Command)
	}
	if err := req.S3Repository.Validate(); err != nil {
		return fmt.Errorf("%w: %s", ErrInvalidOption, err)
	}
	if req.Command == "exec" {
		return validateExecRequest(req)
	}
	if req.TimeoutSeconds != 0 {
		return fmt.Errorf("%w: %s does not accept a timeout", ErrInvalidOption, req.Command)
	}

	// Handle archive commands separately
	if req.Command == "create-archive" {
		return archive.ValidateCreateOptions(req.Options)
	}
	if req.Command == "extract-archive" {
		return archive.ValidateExtractOptions(req.Options)
	}
	if req.Command == "create-backup" {
		return validateCreateBackupRequest(req)
	}
	if req.Command == "restore-backup" {
		return validateRestoreBackupRequest(req)
	}

	if err := composeoptions.Validate(req.Command, req.Options, maxScale); err != nil {
		return err
	}

	for _, service := range req.Services {
		if err := validation.ValidateServiceName(service); err != nil {
			return err
		}
	}

	return nil
}

const maxBackupLabelLength = 100

var backupLabelRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._+()/:'-]*$`)

func validBackupLabel(label string) bool {
	if label == "" || len(label) > maxBackupLabelLength {
		return false
	}
	return backupLabelRegex.MatchString(label)
}

func validateCreateBackupRequest(req OperationRequest) error {
	if len(req.Services) > 0 {
		return fmt.Errorf("%w: create-backup applies to the whole stack and accepts no service arguments", ErrInvalidOption)
	}

	stop, pause := false, false
	options := req.Options
	for i := 0; i < len(options); i++ {
		switch options[i] {
		case "--stop":
			stop = true
		case "--pause":
			pause = true
		case "--label":
			if i+1 >= len(options) {
				return fmt.Errorf("%w: --label requires a value", ErrInvalidOption)
			}
			i++
			if !validBackupLabel(strings.TrimSpace(options[i])) {
				return fmt.Errorf("%w: --label must be at most %d characters of letters, numbers, spaces and . _ - + ( ) / : ' only", ErrInvalidOption, maxBackupLabelLength)
			}
		default:
			return fmt.Errorf("%w: %s", ErrInvalidOption, options[i])
		}
	}
	if stop && pause {
		return fmt.Errorf("%w: --stop and --pause are mutually exclusive", ErrInvalidOption)
	}
	return nil
}

func validateExecRequest(req OperationRequest) error {
	if len(req.Services) != 1 {
		return fmt.Errorf("%w: exec runs in exactly one service", ErrInvalidOption)
	}
	if err := validation.ValidateServiceName(req.Services[0]); err != nil {
		return err
	}
	if len(req.Options) == 0 || len(req.Options) > maxExecArguments {
		return fmt.Errorf("%w: exec needs between 1 and %d command arguments", ErrInvalidOption, maxExecArguments)
	}
	if req.Options[0] == "" || slices.ContainsFunc(req.Options, func(argument string) bool { return strings.ContainsRune(argument, 0) }) {
		return fmt.Errorf("%w: exec arguments cannot contain NUL characters and the command cannot be empty", ErrInvalidOption)
	}
	if req.TimeoutSeconds < 1 || req.TimeoutSeconds > maxExecTimeoutSeconds {
		return fmt.Errorf("%w: exec needs a timeout between 1 and %d seconds", ErrInvalidOption, maxExecTimeoutSeconds)
	}
	return nil
}

func validateRestoreBackupRequest(req OperationRequest) error {
	if len(req.Services) > 0 {
		return fmt.Errorf("%w: restore-backup accepts no service arguments; components are selected with --component", ErrInvalidOption)
	}

	backupID := ""
	options := req.Options
	i := 0
	for i < len(options) {
		switch options[i] {
		case "--backup-id":
			if i+1 >= len(options) {
				return fmt.Errorf("%w: --backup-id requires a value", ErrInvalidOption)
			}
			i++
			if _, err := uuid.Parse(options[i]); err != nil {
				return fmt.Errorf("%w: --backup-id must be a backup run id", ErrInvalidOption)
			}
			backupID = options[i]
		case "--component":
			if i+1 >= len(options) {
				return fmt.Errorf("%w: --component requires a value", ErrInvalidOption)
			}
			i++
			if options[i] == "" || composeoptions.ContainsDangerousChars(options[i]) {
				return fmt.Errorf("%w: invalid component id", ErrInvalidOption)
			}
		case "--stop", "--keep-extra-files", "--sparse":
		default:
			return fmt.Errorf("%w: %s", ErrInvalidOption, options[i])
		}
		i++
	}

	if backupID == "" {
		return fmt.Errorf("%w: restore-backup requires --backup-id", ErrInvalidOption)
	}
	return nil
}
