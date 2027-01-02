package identity

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

// StaffUser is a member of staff who manages tenants through the console. It
// is a type of its own, not a User with a role, so that nothing taking a
// tenant's user can be handed one.
type StaffUser struct {
	Username  string
	Verifier  Verifier
	Status    UserStatus
	CreatedAt time.Time
}

// ErrInvalidUsername is returned for a staff username outside the grammar.
var ErrInvalidUsername = errors.New("identity: invalid staff username")

var staffUsername = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,62}$`)

// ValidateStaffUsername applies the grammar of the column's CHECK constraint.
func ValidateStaffUsername(s string) error {
	if !staffUsername.MatchString(s) {
		return fmt.Errorf("%w: want 2 to 63 lowercase letters, digits, dots, hyphens or underscores", ErrInvalidUsername)
	}
	return nil
}
