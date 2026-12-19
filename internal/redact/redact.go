// Package redact removes credentials from diagnostic output.
package redact

import (
	"regexp"
	"strings"
)

var credentialURL = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://[^:/\s@]+:)[^@/\s]+(@)`)

// Secrets returns a redactor that replaces the supplied secret values and URL credentials.
func Secrets(values ...string) func(string) string {
	secrets := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			secrets = append(secrets, value)
		}
	}
	return func(value string) string {
		for _, secret := range secrets {
			value = strings.ReplaceAll(value, secret, "[redacted]")
		}
		return credentialURL.ReplaceAllString(value, "$1[redacted]$2")
	}
}
