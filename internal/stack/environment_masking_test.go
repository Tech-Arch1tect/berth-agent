package stack

import (
	"strings"
	"testing"
)

func environmentOf(key, value, source string, unmask bool) EnvironmentVariable {
	given := map[string][]ServiceEnvironment{"app": {{
		Variables: []EnvironmentVariable{{
			Key:         key,
			Value:       value,
			Source:      source,
			IsSensitive: (&Service{}).isSensitiveVariable(key),
		}},
	}}}
	none := map[string][]ServiceEnvironment{}
	if source == "compose" {
		return (&Service{}).mergeEnvironmentInformation(given, none, unmask)["app"][0].Variables[0]
	}
	return (&Service{}).mergeEnvironmentInformation(none, given, unmask)["app"][0].Variables[0]
}

func TestCredentialsInsideAValueAreMasked(t *testing.T) {
	tests := map[string]string{
		"postgres://user:s3cret@db/app":                      "postgres://user:***@db/app",
		"redis://:s3cret@cache:6379/0":                       "redis://:***@cache:6379/0",
		"postgres://user:s3c@re/t@db/app":                    "postgres://user:***@db/app",
		"postgres://user:my s3cret@db/app":                   "postgres://user:***@db/app",
		"https://s3cret@sentry.example.com/1":                "https://***@sentry.example.com/1",
		"amqp://a:s3cret@one,amqp://b:s3cret@two":            "amqp://a:***@two",
		"user:s3cret@tcp(db:3306)/app":                       "user:***@tcp(db:3306)/app",
		"Server=db;User Id=app;Password=s3cret;Encrypt=true": "Server=db;User Id=app;Password=***;Encrypt=true",
		"Server=db;Pwd='s3cret; x'":                          "Server=db;Pwd=***",
		"host=db user=app password=s3cret sslmode=require":   "host=db user=app password=*** sslmode=require",
		"https://example.com/hook?token=s3cret&room=1":       "https://example.com/hook?token=***&room=1",
		`{"user":"app","password":"s3cret"}`:                 `{"user":"app","password":***}`,
	}
	for value, want := range tests {
		for _, source := range []string{"compose", "runtime"} {
			got := environmentOf("DATABASE_URL", value, source, false)
			if got.Value != want {
				t.Errorf("%s %q = %q, want %q", source, value, got.Value, want)
			}
			if strings.Contains(got.Value, "s3c") {
				t.Errorf("%s %q still shows the password: %q", source, value, got.Value)
			}
			if !got.IsSensitive {
				t.Errorf("%s %q is not reported as sensitive", source, value)
			}
		}
	}
}

func TestValuesWithoutCredentialsStayReadable(t *testing.T) {
	for _, value := range []string{
		"",
		"production",
		"postgres://db:5432/app",
		"https://example.com:8443/path",
		"https://example.com/@scope/package",
		"admin@example.com",
		"redis:7-alpine",
		"0.0.0.0:8080",
	} {
		got := environmentOf("SETTING", value, "compose", false)
		if got.Value != value || got.IsSensitive {
			t.Errorf("%q became %q (sensitive %t)", value, got.Value, got.IsSensitive)
		}
	}
}

func TestUnmaskingReturnsTheWholeValue(t *testing.T) {
	const value = "postgres://user:s3cret@db/app"
	if got := environmentOf("DATABASE_URL", value, "compose", true); got.Value != value || !got.IsSensitive {
		t.Errorf("got %+v", got)
	}
}
