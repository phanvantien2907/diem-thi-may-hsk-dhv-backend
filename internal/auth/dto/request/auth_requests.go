package request

import (
	"regexp"
	"strings"
)

// RegexIDNumber strictly enforces modern 12-digit CCCD / Căn cước for new registrations: ^\d{12}$
var RegexIDNumber = regexp.MustCompile(`^\d{12}$`)

// RegexLoginIDNumber allows both legacy 9-digit CMND (for existing accounts to log in and upgrade)
// and modern 12-digit CCCD: ^(\d{9}|\d{12})$
var RegexLoginIDNumber = regexp.MustCompile(`^(\d{9}|\d{12})$`)

// RegexDigitsOnly checks if an identifier is purely numeric.
var RegexDigitsOnly = regexp.MustCompile(`^\d+$`)

// RegisterRequest aliases RegisterRequestDTO for external/handler usage.
type RegisterRequest = RegisterRequestDTO

// LoginRequest aliases LoginRequestDTO for external/handler usage.
type LoginRequest = LoginRequestDTO

// IsValidIDNumber validates whether a string is a valid 12-digit CCCD / Căn cước.
func IsValidIDNumber(id string) bool {
	return RegexIDNumber.MatchString(strings.TrimSpace(id))
}

// ValidateLoginIdentifier checks login identifier format:
// If the identifier consists solely of digits, it accepts legacy 9-digit accounts (so existing users
// can still log in and update to 12-digit CCCD) or 12-digit CCCD.
func ValidateLoginIdentifier(identifier string) bool {
	trimmed := strings.TrimSpace(identifier)
	if trimmed == "" {
		return false
	}
	if RegexDigitsOnly.MatchString(trimmed) {
		return RegexLoginIDNumber.MatchString(trimmed)
	}
	return true
}

