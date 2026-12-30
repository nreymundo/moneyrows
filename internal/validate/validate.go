package validate

import (
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"
)

const MaxNameRunes = 200

type (
	FieldError      struct{ Field, Code string }
	ValidationError struct{ Errors []FieldError }
)

func (e *ValidationError) Error() string { return "validation failed" }

func DisplayName(raw string) (string, string) {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return "", "invalid_name"
	}
	display := norm.NFC.String(strings.Join(strings.Fields(raw), " "))
	if display == "" {
		return "", "required"
	}
	if utf8.RuneCountInString(display) > MaxNameRunes {
		return "", "too_long"
	}
	return display, ""
}

func ParseUUIDv4(raw string, allowUpper bool) (string, bool) {
	if len(raw) != 36 {
		return "", false
	}
	id, err := uuid.Parse(raw)
	return id.String(), err == nil && id.Version() == 4 && id.Variant() == uuid.RFC4122 && (allowUpper || raw == id.String())
}
