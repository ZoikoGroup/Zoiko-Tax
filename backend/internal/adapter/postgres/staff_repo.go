package postgres

import (
	"context"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

const (
	sqlStaffInsert = `INSERT INTO ztax.staff_user (username, password_verifier, status, created_at) VALUES ($1, $2, $3, $4)`

	sqlStaffColumns     = `username, password_verifier, status, created_at`
	sqlStaffByUsername  = `SELECT ` + sqlStaffColumns + ` FROM ztax.staff_user WHERE username = $1`
	sqlStaffList        = `SELECT ` + sqlStaffColumns + ` FROM ztax.staff_user ORDER BY username LIMIT $1`
	sqlStaffSetStatus   = `UPDATE ztax.staff_user SET status = $2 WHERE username = $1`
	sqlStaffSetVerifier = `UPDATE ztax.staff_user SET password_verifier = $2 WHERE username = $1`
	sqlStaffEvent       = `
		INSERT INTO ztax.staff_event (event_id, username, action, operator, reason, recorded_at)
		VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), $6)`
)

// StaffRepo implements port.StaffRepository. Every statement runs under the
// staff scope, which is the only one the staff tables' policies admit.
type StaffRepo struct{ s *Store }

// Staff returns the staff repository.
func (s *Store) Staff() *StaffRepo { return &StaffRepo{s: s} }

var _ port.StaffRepository = (*StaffRepo)(nil)

// Create inserts a staff account.
func (r *StaffRepo) Create(ctx context.Context, u identity.StaffUser) error {
	ctx = staffScope(ctx)
	_, err := r.s.db(ctx).Exec(ctx, sqlStaffInsert, u.Username, u.Verifier.String(), string(u.Status), u.CreatedAt)
	return mapError(err, "insert staff user")
}

// ByUsername reads one staff account.
func (r *StaffRepo) ByUsername(ctx context.Context, username string) (identity.StaffUser, error) {
	ctx = staffScope(ctx)
	return scanStaff(r.s.db(ctx).QueryRow(ctx, sqlStaffByUsername, username))
}

// List returns staff accounts by username.
func (r *StaffRepo) List(ctx context.Context, limit int) ([]identity.StaffUser, error) {
	ctx = staffScope(ctx)
	rows, err := r.s.db(ctx).Query(ctx, sqlStaffList, capLimit(limit))
	if err != nil {
		return nil, mapError(err, "list staff")
	}
	defer rows.Close()
	var out []identity.StaffUser
	for rows.Next() {
		u, err := scanStaff(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, mapError(rows.Err(), "list staff")
}

// SetStatus enables or disables a staff account.
func (r *StaffRepo) SetStatus(ctx context.Context, username string, status identity.UserStatus) error {
	return r.update(ctx, sqlStaffSetStatus, username, string(status))
}

// SetVerifier replaces a staff account's password.
func (r *StaffRepo) SetVerifier(ctx context.Context, username string, v identity.Verifier) error {
	return r.update(ctx, sqlStaffSetVerifier, username, v.String())
}

func (r *StaffRepo) update(ctx context.Context, sql, username, value string) error {
	ctx = staffScope(ctx)
	tag, err := r.s.db(ctx).Exec(ctx, sql, username, value)
	if err != nil {
		return mapError(err, "update staff user")
	}
	if tag.RowsAffected() == 0 {
		return errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "There is no staff account with that username.")
	}
	return nil
}

// AppendEvent records something that happened to a staff account.
func (r *StaffRepo) AppendEvent(ctx context.Context, e port.StaffEvent) error {
	ctx = staffScope(ctx)
	_, err := r.s.db(ctx).Exec(ctx, sqlStaffEvent, e.ID.UUID(), e.Username, e.Action, e.Operator, e.Reason, e.RecordedAt)
	return mapError(err, "append staff event")
}

func scanStaff(row scanner) (identity.StaffUser, error) {
	var (
		u                identity.StaffUser
		verifier, status string
	)
	if err := row.Scan(&u.Username, &verifier, &status, &u.CreatedAt); err != nil {
		return identity.StaffUser{}, mapError(err, "scan staff user")
	}
	v, err := identity.ParseVerifier(verifier)
	if err != nil {
		return identity.StaffUser{}, errs.Wrap(err, errs.CategoryInternal, errs.ReasonInternal, "A staff account's credential is malformed.")
	}
	u.Verifier, u.Status = v, identity.UserStatus(status)
	return u, nil
}
