package secrets

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tech-arch1tect/berth-agent/internal/audit"
)

func ptr[T any](value T) *T {
	return &value
}

func TestGenerateOptionsDefaultToLongAlphanumericValues(t *testing.T) {
	settings, err := GenerateOptions{}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	value, err := generateValue(settings)
	if err != nil {
		t.Fatal(err)
	}
	if len(value) != 32 {
		t.Fatalf("length %d", len(value))
	}
	if strings.ContainsAny(string(value), symbolCharacters) {
		t.Fatalf("symbols in a default value %q", value)
	}
	for _, set := range []string{lowercaseCharacters, uppercaseCharacters, digitCharacters} {
		if !strings.ContainsAny(string(value), set) {
			t.Fatalf("value %q lacks one of %q", value, set)
		}
	}
}

func TestGeneratedValuesUseOnlyAndEveryEnabledCharacterSet(t *testing.T) {
	cases := []struct {
		name    string
		options GenerateOptions
		allowed string
		sets    []string
	}{
		{
			name:    "digits only",
			options: GenerateOptions{Length: ptr(6), Lowercase: ptr(false), Uppercase: ptr(false)},
			allowed: digitCharacters,
			sets:    []string{digitCharacters},
		},
		{
			name:    "every set at the minimum length",
			options: GenerateOptions{Length: ptr(MinGeneratedLength), Symbols: ptr(true)},
			allowed: lowercaseCharacters + uppercaseCharacters + digitCharacters + symbolCharacters,
			sets:    []string{lowercaseCharacters, uppercaseCharacters, digitCharacters, symbolCharacters},
		},
		{
			name:    "ambiguous characters excluded",
			options: GenerateOptions{Length: ptr(MaxGeneratedLength), ExcludeAmbiguous: ptr(true)},
			allowed: "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789",
			sets:    []string{lowercaseCharacters, uppercaseCharacters, digitCharacters},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings, err := tc.options.Resolve()
			if err != nil {
				t.Fatal(err)
			}
			for range 50 {
				value, err := generateValue(settings)
				if err != nil {
					t.Fatal(err)
				}
				if len(value) != settings.Length {
					t.Fatalf("length %d, want %d", len(value), settings.Length)
				}
				for _, character := range string(value) {
					if !strings.ContainsRune(tc.allowed, character) {
						t.Fatalf("value %q contains %q", value, character)
					}
				}
				for _, set := range tc.sets {
					if !strings.ContainsAny(string(value), set) {
						t.Fatalf("value %q lacks one of %q", value, set)
					}
				}
			}
		})
	}
}

func TestGenerateOptionsRefuseOutOfRangeLengthsAndNoCharacterSet(t *testing.T) {
	for _, tc := range []struct {
		options GenerateOptions
		want    error
	}{
		{GenerateOptions{Length: ptr(MinGeneratedLength - 1)}, ErrGeneratedLength},
		{GenerateOptions{Length: ptr(MaxGeneratedLength + 1)}, ErrGeneratedLength},
		{GenerateOptions{Lowercase: ptr(false), Uppercase: ptr(false), Digits: ptr(false)}, ErrNoCharacterSet},
	} {
		if _, err := tc.options.Resolve(); !errors.Is(err, tc.want) {
			t.Fatalf("%+v: error %v, want %v", tc.options, err, tc.want)
		}
	}
}

func TestGenerateHandlerAppliesSettingsAndRefusesInvalidOnes(t *testing.T) {
	f := newFixture(t)
	auditService, err := audit.NewService(false, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(f.service, auditService)
	generate := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		request.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		recorder := httptest.NewRecorder()
		c := echo.New().NewContext(request, recorder)
		c.SetParamNames("stackName", "secretName")
		c.SetParamValues("demo", "pin")
		if err := handler.Generate(c); err != nil {
			t.Fatal(err)
		}
		return recorder
	}

	if response := generate(`{"length":8,"lowercase":false,"uppercase":false}`); response.Code != http.StatusNoContent {
		t.Fatalf("status %d body %s", response.Code, response.Body)
	}
	value, err := os.ReadFile(filepath.Join(f.secrets, "demo", "pin"))
	if err != nil {
		t.Fatal(err)
	}
	if len(value) != 8 || strings.Trim(string(value), digitCharacters) != "" {
		t.Fatalf("value %q", value)
	}

	response := generate(`{"length":3}`)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "length must be between 4 and 256") {
		t.Fatalf("status %d body %s", response.Code, response.Body)
	}
	unchanged, _ := os.ReadFile(filepath.Join(f.secrets, "demo", "pin"))
	if string(unchanged) != string(value) {
		t.Fatal("a refused request replaced the value")
	}
}
