package utils

import (
	"regexp"

	"github.com/go-playground/validator/v10"
)

// Validate is a shared, cached validator instance.
// Use utils.Validate.Struct(dto) in handlers.
var Validate *validator.Validate

// MsgDocumentExpired is the canonical rejection message for deprecated CMND documents
// (expired as of Jan 1, 2025 under Vietnam Law on Identification 2023).
const MsgDocumentExpired = "Giấy tờ này không còn hiệu lực."

// RegexCCCD12 strictly matches valid 12-digit CCCD / Căn cước numbers.
var RegexCCCD12 = regexp.MustCompile(`^\d{12}$`)

// RegexLegacyCMND9 matches deprecated 9-digit CMND numbers for explicit rejection messaging.
var RegexLegacyCMND9 = regexp.MustCompile(`^\d{9}$`)

// RegexCCCDOrCMND is kept as an alias enforcing valid 12-digit CCCD on all write endpoints
// (legacy 9-digit CMND is deprecated as of 01/01/2025).
var RegexCCCDOrCMND = RegexCCCD12

// RegexDigitsOnly checks if a string consists solely of numeric digits.
var RegexDigitsOnly = regexp.MustCompile(`^\d+$`)

// IsValidCCCD12 returns true if id is strictly 12 digits (CCCD / Căn cước).
func IsValidCCCD12(id string) bool {
	return RegexCCCD12.MatchString(id)
}

// IsLegacyCMND9 returns true if id is strictly 9 digits (deprecated legacy CMND).
func IsLegacyCMND9(id string) bool {
	return RegexLegacyCMND9.MatchString(id)
}

// IsValidCCCDOrCMND returns true if id is strictly 12 digits (CCCD / Căn cước).
func IsValidCCCDOrCMND(id string) bool {
	return RegexCCCD12.MatchString(id)
}

func init() {
	Validate = validator.New()

	// Register cccd_or_cmnd validation rule: strictly 12-digit CCCD (^\d{12}$)
	_ = Validate.RegisterValidation("cccd_or_cmnd", func(fl validator.FieldLevel) bool {
		return RegexCCCD12.MatchString(fl.Field().String())
	})

	// Register complex_password validation rule
	_ = Validate.RegisterValidation("complex_password", func(fl validator.FieldLevel) bool {
		password := fl.Field().String()
		if len(password) < 8 {
			return false
		}
		// Must contain lowercase
		if !regexp.MustCompile(`[a-z]`).MatchString(password) {
			return false
		}
		// Must contain uppercase
		if !regexp.MustCompile(`[A-Z]`).MatchString(password) {
			return false
		}
		// Must contain number
		if !regexp.MustCompile(`[0-9]`).MatchString(password) {
			return false
		}
		// Must contain special char
		if !regexp.MustCompile(`[!@#$%^&*(),.?":{}|<>]`).MatchString(password) {
			return false
		}
		return true
	})
}
