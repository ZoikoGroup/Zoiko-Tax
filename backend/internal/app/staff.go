package app

import (
	"context"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// StaffService manages and authenticates the staff who use the tenant
// console. Accounts are made and changed by an operator act (ztax-admin
// only); the console itself can sign staff in and nothing more.
type StaffService struct {
	staff port.StaffRepository
	tx    port.TxManager
	clock clock.Clock
	ids   idgen.Generator
}

// NewStaffService wires the service.
func NewStaffService(staff port.StaffRepository, tx port.TxManager, clk clock.Clock, ids idgen.Generator) *StaffService {
	return &StaffService{staff: staff, tx: tx, clock: clk, ids: ids}
}

// Add creates an active staff account.
func (s *StaffService) Add(ctx context.Context, username, password string, by OperatorAct) error {
	if err := identity.ValidateStaffUsername(username); err != nil {
		return errs.Wrap(err, errs.CategoryValidation, errs.ReasonInvalidValue, "That is not a valid staff username.")
	}
	verifier, err := staffVerifier(password)
	if err != nil {
		return err
	}
	return s.change(ctx, username, "STAFF_ADDED", by, func(ctx context.Context) error {
		return s.staff.Create(ctx, identity.StaffUser{
			Username: username, Verifier: verifier, Status: identity.UserActive, CreatedAt: s.clock.Now(),
		})
	})
}

// SetPassword replaces a staff account's password. It ends the account's
// console sessions, which are bound to the password they were opened with.
func (s *StaffService) SetPassword(ctx context.Context, username, password string, by OperatorAct) error {
	verifier, err := staffVerifier(password)
	if err != nil {
		return err
	}
	return s.change(ctx, username, "STAFF_PASSWORD_SET", by, func(ctx context.Context) error {
		return s.staff.SetVerifier(ctx, username, verifier)
	})
}

// SetEnabled enables or disables a staff account. Disabling takes effect on
// the account's next console request.
func (s *StaffService) SetEnabled(ctx context.Context, username string, enabled bool, by OperatorAct) error {
	action, status := "STAFF_DISABLED", identity.UserDisabled
	if enabled {
		action, status = "STAFF_ENABLED", identity.UserActive
	}
	return s.change(ctx, username, action, by, func(ctx context.Context) error {
		return s.staff.SetStatus(ctx, username, status)
	})
}

// List returns the staff accounts.
func (s *StaffService) List(ctx context.Context) ([]identity.StaffUser, error) {
	return s.staff.List(ctx, 0)
}

// SignIn checks a username and password. Every failure to authenticate is
// the same error; which one it was is in the account's events.
func (s *StaffService) SignIn(ctx context.Context, username, password string) (identity.StaffUser, error) {
	user, err := s.staff.ByUsername(ctx, username)
	if err != nil {
		if errs.IsCategory(err, errs.CategoryNotFound) {
			return identity.StaffUser{}, invalidCredentials(err)
		}
		return identity.StaffUser{}, err
	}
	refused, action := error(nil), "SIGN_IN"
	if err := user.Verifier.Verify(password); err != nil {
		refused, action = err, "SIGN_IN_FAILED"
	} else if user.Status != identity.UserActive {
		refused, action = identity.ErrInvalidCredential, "SIGN_IN_REFUSED"
	}
	// Recorded before the caller hears the answer: a sign-in that cannot be
	// recorded does not happen.
	if err := s.event(ctx, username, action, OperatorAct{}); err != nil {
		return identity.StaffUser{}, err
	}
	if refused != nil {
		return identity.StaffUser{}, invalidCredentials(refused)
	}
	return user, nil
}

// StillValid reports whether a session opened by user may continue: the
// account is active and its password has not changed since.
func (s *StaffService) StillValid(ctx context.Context, user identity.StaffUser) (bool, error) {
	now, err := s.staff.ByUsername(ctx, user.Username)
	if err != nil {
		return false, err
	}
	return now.Status == identity.UserActive && now.Verifier == user.Verifier, nil
}

// change makes one change to an account and records it, in one transaction.
func (s *StaffService) change(ctx context.Context, username, action string, by OperatorAct, do func(context.Context) error) error {
	if err := by.validate(); err != nil {
		return err
	}
	tx, txCtx, err := s.tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := do(txCtx); err != nil {
		return err
	}
	if err := s.event(txCtx, username, action, by); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *StaffService) event(ctx context.Context, username, action string, by OperatorAct) error {
	eventID, err := idgen.AuditID(s.ids)
	if err != nil {
		return errs.Wrap(err, errs.CategoryInternal, errs.ReasonInternal, "The action could not be recorded.")
	}
	return s.staff.AppendEvent(ctx, port.StaffEvent{
		ID: eventID, Username: username, Action: action, Operator: by.Operator, Reason: by.Reason, RecordedAt: s.clock.Now(),
	})
}

func staffVerifier(password string) (identity.Verifier, error) {
	if err := identity.ValidatePassword(password); err != nil {
		return identity.Verifier{}, errs.Wrap(err, errs.CategoryValidation, errs.ReasonPasswordTooWeak,
			"The password does not meet the minimum length policy.")
	}
	v, err := identity.NewVerifier(password)
	if err != nil {
		return identity.Verifier{}, errs.Wrap(err, errs.CategoryInternal, errs.ReasonInternal, "The password could not be stored.")
	}
	return v, nil
}
