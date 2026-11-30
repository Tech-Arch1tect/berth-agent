package secrets

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

const (
	DefaultGeneratedLength = 32
	MinGeneratedLength     = 4
	MaxGeneratedLength     = 256

	lowercaseCharacters = "abcdefghijklmnopqrstuvwxyz"
	uppercaseCharacters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	digitCharacters     = "0123456789"
	symbolCharacters    = "!#%&*+-=?@^_~"
	ambiguousCharacters = "0Oo1lI"
)

var (
	ErrGeneratedLength = fmt.Errorf("length must be between %d and %d", MinGeneratedLength, MaxGeneratedLength)
	ErrNoCharacterSet  = errors.New("at least one of lowercase, uppercase, digits or symbols must be enabled")
)

type GenerateOptions struct {
	Length           *int  `json:"length,omitempty"`
	Lowercase        *bool `json:"lowercase,omitempty"`
	Uppercase        *bool `json:"uppercase,omitempty"`
	Digits           *bool `json:"digits,omitempty"`
	Symbols          *bool `json:"symbols,omitempty"`
	ExcludeAmbiguous *bool `json:"exclude_ambiguous,omitempty"`
}

type GenerateSettings struct {
	Length           int
	Lowercase        bool
	Uppercase        bool
	Digits           bool
	Symbols          bool
	ExcludeAmbiguous bool
}

func (o GenerateOptions) Resolve() (GenerateSettings, error) {
	settings := GenerateSettings{
		Length:           valueOr(o.Length, DefaultGeneratedLength),
		Lowercase:        valueOr(o.Lowercase, true),
		Uppercase:        valueOr(o.Uppercase, true),
		Digits:           valueOr(o.Digits, true),
		Symbols:          valueOr(o.Symbols, false),
		ExcludeAmbiguous: valueOr(o.ExcludeAmbiguous, false),
	}
	if settings.Length < MinGeneratedLength || settings.Length > MaxGeneratedLength {
		return GenerateSettings{}, ErrGeneratedLength
	}
	if len(settings.characterSets()) == 0 {
		return GenerateSettings{}, ErrNoCharacterSet
	}
	return settings, nil
}

func (s GenerateSettings) characterSets() []string {
	var sets []string
	for _, set := range []struct {
		enabled    bool
		characters string
	}{
		{s.Lowercase, lowercaseCharacters},
		{s.Uppercase, uppercaseCharacters},
		{s.Digits, digitCharacters},
		{s.Symbols, symbolCharacters},
	} {
		if !set.enabled {
			continue
		}
		characters := set.characters
		if s.ExcludeAmbiguous {
			characters = strings.Map(func(r rune) rune {
				if strings.ContainsRune(ambiguousCharacters, r) {
					return -1
				}
				return r
			}, characters)
		}
		sets = append(sets, characters)
	}
	return sets
}

func generateValue(settings GenerateSettings) ([]byte, error) {
	sets := settings.characterSets()
	alphabet := strings.Join(sets, "")
	limit := big.NewInt(int64(len(alphabet)))
	value := make([]byte, settings.Length)
	for {
		for i := range value {
			index, err := rand.Int(rand.Reader, limit)
			if err != nil {
				return nil, err
			}
			value[i] = alphabet[index.Int64()]
		}
		if containsEverySet(value, sets) {
			return value, nil
		}
	}
}

func containsEverySet(value []byte, sets []string) bool {
	for _, set := range sets {
		if !strings.ContainsAny(string(value), set) {
			return false
		}
	}
	return true
}

func valueOr[T any](value *T, fallback T) T {
	if value == nil {
		return fallback
	}
	return *value
}
