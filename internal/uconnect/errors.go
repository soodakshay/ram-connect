package uconnect

import (
	"errors"
	"fmt"
)

var (
	// ErrSignInRejected means Ram's login site turned down the email and
	// password. Retrying won't help, and repeated tries can lock the account.
	ErrSignInRejected = errors.New("ram sign-in rejected")

	// ErrSessionExpired means the saved session no longer works, so the user
	// has to sign in again.
	ErrSessionExpired = errors.New("ram session expired")

	// ErrSignInIncomplete means Ram accepted the email and password but then
	// wouldn't hand out access for the new session.
	ErrSignInIncomplete = errors.New("ram accepted the sign-in but gave no access")

	// ErrPINRejected means Ram turned down the PIN. Retrying with the same
	// PIN won't help and can lock remote commands.
	ErrPINRejected = errors.New("ram rejected the PIN")

	// ErrPINRequired means no PIN has been set since signing in, so there's
	// nothing to send a command with.
	ErrPINRequired = errors.New("no ram pin set")

	// ErrCommandRefused means Ram didn't take a command.
	ErrCommandRefused = errors.New("ram refused the command")
)

// GigyaError is an error answer from the Gigya login site.
type GigyaError struct {
	Call    string
	Code    int
	Message string
	Details string
}

func (e *GigyaError) Error() string {
	text := fmt.Sprintf("%s: gigya error %d: %s", e.Call, e.Code, e.Message)
	if e.Details != "" {
		text += ": " + e.Details
	}
	return text
}

// markGigyaRejection tags a Gigya error answer with sentinel so callers can
// tell "your credentials are no good" apart from network trouble.
func markGigyaRejection(sentinel error, err error) error {
	var gigyaError *GigyaError
	if errors.As(err, &gigyaError) {
		return fmt.Errorf("%w: %w", sentinel, err)
	}
	return err
}
