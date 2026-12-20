package common

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const EmailPasswordLengthMessage = "Use 10 to 128 characters."

func ValidateEmailAccountPassword(password string) error {
	if ValidateNewAccountPassword(password) != nil || utf8.RuneCountInString(password) < 10 || strings.TrimSpace(password) == "" {
		return ErrAccountPasswordLength
	}
	return nil
}

// Email authentication is opt-in. Failure to read the mail secret or
// registration switch must never reopen the legacy signup endpoints.
func EmailAuthEnabled() bool { return os.Getenv("EMAIL_AUTH_DIR") != "" }

func EmailSignupOpen() bool {
	if !PasswordLoginEnabled || !PasswordRegisterEnabled || !RegisterEnabled || !EmailAuthEnabled() {
		return false
	}
	_, err := os.Stat(filepath.Join(os.Getenv("EMAIL_AUTH_DIR"), "registration.open"))
	return err == nil
}
