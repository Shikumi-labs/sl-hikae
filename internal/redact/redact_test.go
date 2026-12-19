package redact

import (
	"strings"
	"testing"
)

func TestSecretsRedactsLiteralAndURLCredentials(t *testing.T) {
	redact := Secrets("top-secret")
	got := redact("password=top-secret database=postgres://app:other-secret@db/app")
	if strings.Contains(got, "top-secret") || strings.Contains(got, "other-secret") || !strings.Contains(got, "[redacted]") {
		t.Fatalf("redacted output = %q", got)
	}
}
