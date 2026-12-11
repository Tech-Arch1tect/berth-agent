package operations

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/tech-arch1tect/berth-agent/internal/archive"
	"github.com/tech-arch1tect/berth-agent/internal/registryauth"
	"github.com/tech-arch1tect/berth-agent/internal/validation"
)

var (
	ErrInvalidCommand   = errors.New("invalid command")
	ErrInvalidOption    = errors.New("invalid option")
	ErrCommandInjection = errors.New("command injection detected")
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

var validOptions = map[string]map[string]bool{
	"up": {
		"-d":                     true,
		"--detach":               true,
		"--always-recreate-deps": true,
		"--build":                true,
		"--dry-run":              true,
		"--force-recreate":       true,
		"--no-build":             true,
		"--no-deps":              true,
		"--no-recreate":          true,
		"--no-start":             true,
		"--pull":                 true,
		"--quiet-build":          true,
		"--quiet-pull":           true,
		"--remove-orphans":       true,
		"-V":                     true,
		"--renew-anon-volumes":   true,
		"--scale":                true,
		"-t":                     true,
		"--timeout":              true,
		"--wait":                 true,
		"--wait-timeout":         true,
		"--yes":                  true,
	},
	"down": {
		"--dry-run":        true,
		"--remove-orphans": true,
		"--rmi":            true,
		"-v":               true,
		"--volumes":        true,
		"-t":               true,
		"--timeout":        true,
	},
	"start": {
		"--dry-run":      true,
		"--wait":         true,
		"--wait-timeout": true,
	},
	"stop": {
		"-t":        true,
		"--timeout": true,
		"--dry-run": true,
	},
	"restart": {
		"-t":        true,
		"--timeout": true,
		"--no-deps": true,
		"--dry-run": true,
	},
	"pull": {
		"-q":                     true,
		"--quiet":                true,
		"--ignore-buildable":     true,
		"--ignore-pull-failures": true,
		"--include-deps":         true,
		"--policy":               true,
		"--dry-run":              true,
	},
}

var validOptionValues = map[string]map[string]bool{
	"--pull": {
		"always":  true,
		"missing": true,
		"never":   true,
	},
	"--rmi": {
		"local": true,
		"all":   true,
	},
	"--policy": {
		"missing": true,
		"always":  true,
	},
}

var numericValueRegex = regexp.MustCompile(`^\d+$`)

var scaleValueRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*=\d+$`)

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

	// Handle Docker commands
	commandOptions, exists := validOptions[req.Command]
	if !exists {
		return ErrInvalidCommand
	}

	if err := validateOptions(req.Options, commandOptions, maxScale); err != nil {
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
			if options[i] == "" || containsDangerousChars(options[i]) {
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

func validateOptions(options []string, validOpts map[string]bool, maxScale int) error {
	i := 0
	for i < len(options) {
		option := options[i]

		if containsDangerousChars(option) {
			return ErrCommandInjection
		}

		if strings.HasPrefix(option, "--") && strings.Contains(option, "=") {

			parts := strings.SplitN(option, "=", 2)
			if len(parts) != 2 {
				return ErrInvalidOption
			}

			optionName := parts[0]
			optionValue := parts[1]

			if !validOpts[optionName] {
				return ErrInvalidOption
			}

			if err := validateOptionValue(optionName, optionValue, maxScale); err != nil {
				return err
			}
		} else if validOpts[option] {

			if requiresValue(option) {
				if i+1 >= len(options) {
					return fmt.Errorf("%w: %s requires a value", ErrInvalidOption, option)
				}
				i++
				value := options[i]
				if err := validateOptionValue(option, value, maxScale); err != nil {
					return err
				}
			}
		} else {
			return ErrInvalidOption
		}

		i++
	}

	return nil
}

func validateOptionValue(option, value string, maxScale int) error {

	if containsDangerousChars(value) {
		return ErrCommandInjection
	}

	if validValues, exists := validOptionValues[option]; exists {
		if !validValues[value] {
			return ErrInvalidOption
		}
	}

	if option == "-t" || option == "--timeout" || option == "--wait-timeout" {
		if !numericValueRegex.MatchString(value) {
			return ErrInvalidOption
		}
	}

	if option == "--scale" {
		if !scaleValueRegex.MatchString(value) {
			return ErrInvalidOption
		}
		count, err := strconv.Atoi(value[strings.LastIndex(value, "=")+1:])
		if err != nil || count > maxScale {
			return fmt.Errorf("%w: --scale replica count must be a number no greater than %d", ErrInvalidOption, maxScale)
		}
	}

	return nil
}

func requiresValue(option string) bool {
	valueOptions := []string{
		"-t", "--timeout", "--wait-timeout",
		"--pull", "--rmi", "--policy", "--scale",
	}

	return slices.Contains(valueOptions, option)
}

func containsDangerousChars(input string) bool {

	dangerousPatterns := []string{
		";", "&", "|", "&&", "||", "$", "`",
		"$(", ")", "{", "}", "<", ">", ">>",
		"\\", "'", "\"", "\n", "\r", "\t",
	}

	for _, pattern := range dangerousPatterns {
		if strings.Contains(input, pattern) {
			return true
		}
	}

	return false
}
