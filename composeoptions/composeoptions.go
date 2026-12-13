package composeoptions

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	ErrInvalidCommand   = errors.New("invalid command")
	ErrInvalidOption    = errors.New("invalid option")
	ErrCommandInjection = errors.New("command injection detected")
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

func Validate(command string, options []string, maxScale int) error {
	commandOptions, exists := validOptions[command]
	if !exists {
		return ErrInvalidCommand
	}
	return validateOptions(options, commandOptions, maxScale)
}

func validateOptions(options []string, validOpts map[string]bool, maxScale int) error {
	i := 0
	for i < len(options) {
		option := options[i]

		if ContainsDangerousChars(option) {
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

	if ContainsDangerousChars(value) {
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

func ContainsDangerousChars(input string) bool {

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
