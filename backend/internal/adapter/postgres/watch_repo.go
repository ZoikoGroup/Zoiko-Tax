package postgres

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// ---------------------------------------------------------------------------
// source_watch_* — migrations 000045 and 000046
// ---------------------------------------------------------------------------

const (
	sqlWatchTryLock = `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 0))`

	sqlWatchPageInsert = `INSERT INTO ztax.source_watch_page (tenant_id, sha256, body, stored_at)
		VALUES ($1, $2, $3, $4) ON CONFLICT (tenant_id, sha256) DO NOTHING`

	sqlWatchCheckColumns = `check_id, pack_id, source_id, source_url, outcome, reason, received_sha256, page_sha256,
		old_text, new_text, checked_at, checked_by, intake_key, intake_hash`
	sqlWatchCheckInsert = `INSERT INTO ztax.source_watch_check (tenant_id, ` + sqlWatchCheckColumns + `)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`
	sqlWatchCheckSelect = `SELECT ` + sqlWatchCheckColumns + ` FROM ztax.source_watch_check WHERE tenant_id = $1`

	// A source's last check, and when it was last read ($5 are the outcomes
	// that read it), at the address it has now.
	sqlWatchHistories = `SELECT DISTINCT ON (c.source_id) c.source_id, c.checked_at, c.outcome,
			max(c.checked_at) FILTER (WHERE c.outcome = ANY($5)) OVER (PARTITION BY c.source_id)
		FROM ztax.source_watch_check c
		JOIN unnest($3::text[], $4::text[]) AS now_at (source_id, source_url)
		  ON now_at.source_id = c.source_id AND now_at.source_url = c.source_url
		WHERE c.tenant_id = $1 AND c.pack_id = $2
		ORDER BY c.source_id, c.checked_at DESC, c.check_id DESC`
	sqlWatchSuspended = `SELECT DISTINCT ON (source_id) source_id, seq, suspended, reason, recorded_at, recorded_by
		FROM ztax.source_watch_suspension_event
		WHERE tenant_id = $1 AND pack_id = $2 ORDER BY source_id, seq DESC`

	sqlWatchCopyInsert = `INSERT INTO ztax.source_watch_copy (tenant_id, pack_id, source_id, seq, sha256, alert_id, saved_at, saved_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`
	sqlWatchCopySelect = `SELECT c.seq, c.sha256, c.alert_id, c.saved_at, c.saved_by, p.body
		FROM ztax.source_watch_copy c JOIN ztax.source_watch_page p ON p.tenant_id = c.tenant_id AND p.sha256 = c.sha256
		WHERE c.tenant_id = $1 AND c.pack_id = $2 AND c.source_id = $3 ORDER BY c.seq DESC LIMIT 1`

	sqlWatchCopiesByAlert = `SELECT pack_id, source_id, seq, sha256, alert_id, saved_at, saved_by FROM ztax.source_watch_copy
		WHERE tenant_id = $1 AND alert_id = ANY($2)`

	sqlWatchAlertInsert = `INSERT INTO ztax.source_watch_alert (tenant_id, alert_id, pack_id, source_id, opened_at)
		VALUES ($1, $2, $3, $4, $5)`
	sqlWatchAlertEventInsert = `INSERT INTO ztax.source_watch_alert_event (tenant_id, alert_id, seq, kind, check_id, change_id,
		reason, recorded_at, recorded_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`
	sqlWatchAlertSelect = `SELECT a.alert_id, a.pack_id, a.source_id FROM ztax.source_watch_alert a WHERE a.tenant_id = $1`
	sqlWatchAlertEvents = `SELECT alert_id, seq, kind, check_id, change_id, reason, recorded_at, recorded_by
		FROM ztax.source_watch_alert_event WHERE tenant_id = $1 AND alert_id = ANY($2) ORDER BY alert_id, seq`

	sqlWatchSuspensionInsert = `INSERT INTO ztax.source_watch_suspension_event (tenant_id, pack_id, source_id, seq, suspended,
		reason, recorded_at, recorded_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`
	sqlWatchSuspensions = `SELECT seq, suspended, reason, recorded_at, recorded_by FROM ztax.source_watch_suspension_event
		WHERE tenant_id = $1 AND pack_id = $2 AND source_id = $3 ORDER BY seq`

	watchListCap = 500
)

// The predicates a read takes. Fixed strings from this file, never caller
// text.
const (
	whereWatchCheckID     = ` AND check_id = $2`
	whereWatchCheckIDs    = ` AND check_id = ANY($2)`
	whereWatchCheckIntake = ` AND intake_key = $2`
	whereWatchCheckOf     = ` AND pack_id = $2 AND source_id = $3 ORDER BY checked_at DESC, check_id DESC LIMIT $4`
	whereWatchAlertID     = ` AND a.alert_id = $2`
	whereWatchAlertRecent = ` AND a.pack_id = $2 ORDER BY EXISTS (
		SELECT 1 FROM ztax.source_watch_alert_event e WHERE e.tenant_id = a.tenant_id AND e.alert_id = a.alert_id
		AND e.kind IN ('CHANGE_RECORDED', 'DISMISSED')), a.opened_at DESC, a.alert_id DESC LIMIT $3`
	whereWatchAlertOpen = ` AND a.pack_id = $2 AND ($3 = '' OR a.source_id = $3) AND NOT EXISTS (
		SELECT 1 FROM ztax.source_watch_alert_event e WHERE e.tenant_id = a.tenant_id AND e.alert_id = a.alert_id
		AND e.kind IN ('CHANGE_RECORDED', 'DISMISSED')) ORDER BY a.opened_at DESC, a.alert_id DESC`
)

// SourceWatchRepo implements port.SourceWatchRepository.
type SourceWatchRepo struct{ s *Store }

// SourceWatch returns the source watch repository.
func (s *Store) SourceWatch() *SourceWatchRepo { return &SourceWatchRepo{s: s} }

var _ port.SourceWatchRepository = (*SourceWatchRepo)(nil)

// Lock takes one of the tenant's source watch locks for the transaction.
func (r *SourceWatchRepo) Lock(ctx context.Context, key string) error {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	_, err = r.s.db(ctx).Exec(ctx, sqlRegChangeLock, tenant.String()+"/watch/"+key)
	return mapError(err, "lock source watch")
}

// TryLock takes one of the tenant's source watch locks if it is free.
func (r *SourceWatchRepo) TryLock(ctx context.Context, key string) (bool, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return false, err
	}
	var got bool
	err = r.s.db(ctx).QueryRow(ctx, sqlWatchTryLock, tenant.String()+"/watch/"+key).Scan(&got)
	return got, mapError(err, "try to lock source watch")
}

// Histories reads what the state of each source is worked out from.
func (r *SourceWatchRepo) Histories(ctx context.Context, pack string, urls map[string]string) (map[string]watch.History, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	sources, at := make([]string, 0, len(urls)), make([]string, 0, len(urls))
	for s, u := range urls {
		sources, at = append(sources, s), append(at, u)
	}
	good := []string{}
	for _, o := range watch.Outcomes {
		if o.Good() {
			good = append(good, string(o))
		}
	}
	out := map[string]watch.History{}
	rows, err := r.s.db(ctx).Query(ctx, sqlWatchHistories, tenant.UUID(), pack, sources, at, good)
	if err != nil {
		return nil, mapError(err, "read source watch histories")
	}
	for rows.Next() {
		var (
			source, outcome string
			last            time.Time
			lastGood        *time.Time
		)
		if err := rows.Scan(&source, &last, &outcome, &lastGood); err != nil {
			rows.Close()
			return nil, mapError(err, "scan source watch history")
		}
		h := watch.History{LastCheckAt: last.UTC(), LastOutcome: watch.Outcome(outcome)}
		if lastGood != nil {
			h.LastGoodAt = lastGood.UTC()
		}
		out[source] = h
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, mapError(err, "read source watch histories")
	}
	rows, err = r.s.db(ctx).Query(ctx, sqlWatchSuspended, tenant.UUID(), pack)
	if err != nil {
		return nil, mapError(err, "read source suspensions")
	}
	defer rows.Close()
	for rows.Next() {
		var (
			s  = watch.Suspension{Pack: pack}
			by uuid.UUID
		)
		if err := rows.Scan(&s.Source, &s.Seq, &s.Suspended, &s.Reason, &s.At, &by); err != nil {
			return nil, mapError(err, "scan source suspension")
		}
		s.At, s.By = s.At.UTC(), id.NewUserID(by)
		h := out[s.Source]
		h.Suspension = s
		out[s.Source] = h
	}
	return out, mapError(rows.Err(), "read source suspensions")
}

// SaveCheck writes a check and the page it keeps.
func (r *SourceWatchRepo) SaveCheck(ctx context.Context, c watch.Check, page []byte) error {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	if c.TenantID != tenant {
		return errs.New(errs.CategoryPolicy, errs.ReasonTenantMismatch, "The check belongs to a tenant outside the caller's scope.")
	}
	if c.IntakeHash.IsZero() || c.Outcome.KeepsPage() != (len(page) > 0) || c.Outcome.KeepsPage() != (c.PageSHA256 != "") {
		return obligationFault(nil, "A check is written with its intake hash, and with its page exactly when it keeps one.")
	}
	if c.Outcome.KeepsPage() {
		if _, err := r.s.db(ctx).Exec(ctx, sqlWatchPageInsert, tenant.UUID(), c.PageSHA256, page, c.CheckedAt.UTC()); err != nil {
			return mapError(err, "insert source watch page")
		}
	}
	var before, after *string
	if c.Outcome == watch.PossibleChange {
		before, after = &c.Old, &c.New
	}
	_, err = r.s.db(ctx).Exec(ctx, sqlWatchCheckInsert, tenant.UUID(), c.ID.UUID(), c.Pack, c.Source, c.URL, string(c.Outcome),
		c.Reason, optString(c.ReceivedSHA256), optString(c.PageSHA256), before, after, c.CheckedAt.UTC(), watchActor(c.CheckedBy),
		c.IntakeKey, c.IntakeHash.String())
	return mapError(err, "insert source watch check")
}

// watchActor is who acted, NULL for the cell itself.
func watchActor(by id.UserID) *uuid.UUID { return regChangeUUID(by.UUID(), by.IsZero()) }

func watchActorOf(by *uuid.UUID) id.UserID {
	if by == nil {
		return id.UserID{}
	}
	return id.NewUserID(*by)
}

// Check returns one check.
func (r *SourceWatchRepo) Check(ctx context.Context, checkID id.WatchCheckID) (watch.Check, error) {
	got, err := r.readChecks(ctx, whereWatchCheckID, checkID.UUID())
	if err != nil {
		return watch.Check{}, err
	}
	if len(got) == 0 {
		return watch.Check{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "No such source check.")
	}
	return got[0], nil
}

// ChecksByID returns the checks with these ids.
func (r *SourceWatchRepo) ChecksByID(ctx context.Context, checkIDs []id.WatchCheckID) (map[id.WatchCheckID]watch.Check, error) {
	raw := make([]uuid.UUID, len(checkIDs))
	for i, c := range checkIDs {
		raw[i] = c.UUID()
	}
	got, err := r.readChecks(ctx, whereWatchCheckIDs, raw)
	if err != nil {
		return nil, err
	}
	out := make(map[id.WatchCheckID]watch.Check, len(got))
	for _, c := range got {
		out[c.ID] = c
	}
	return out, nil
}

// CheckByIntakeKey returns the check recorded under a key.
func (r *SourceWatchRepo) CheckByIntakeKey(ctx context.Context, key string) (watch.Check, bool, error) {
	got, err := r.readChecks(ctx, whereWatchCheckIntake, key)
	if err != nil || len(got) == 0 {
		return watch.Check{}, false, err
	}
	return got[0], true, nil
}

// Checks returns a source's most recent checks.
func (r *SourceWatchRepo) Checks(ctx context.Context, pack, source string, limit int) ([]watch.Check, error) {
	return r.readChecks(ctx, whereWatchCheckOf, pack, source, watchLimit(limit))
}

func watchLimit(limit int) int {
	if limit <= 0 || limit > watchListCap {
		return watchListCap
	}
	return limit
}

func (r *SourceWatchRepo) readChecks(ctx context.Context, where string, args ...any) ([]watch.Check, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := r.s.db(ctx).Query(ctx, sqlWatchCheckSelect+where, append([]any{tenant.UUID()}, args...)...)
	if err != nil {
		return nil, mapError(err, "read source watch checks")
	}
	defer rows.Close()
	var out []watch.Check
	for rows.Next() {
		var (
			c                             = watch.Check{TenantID: tenant}
			cid                           uuid.UUID
			by                            *uuid.UUID
			outcome, hash                 string
			received, page, before, after *string
		)
		if err := rows.Scan(&cid, &c.Pack, &c.Source, &c.URL, &outcome, &c.Reason, &received, &page, &before, &after,
			&c.CheckedAt, &by, &c.IntakeKey, &hash); err != nil {
			return nil, mapError(err, "scan source watch check")
		}
		c.ID, c.CheckedBy, c.Outcome, c.CheckedAt = id.NewWatchCheckID(cid), watchActorOf(by), watch.Outcome(outcome), c.CheckedAt.UTC()
		c.ReceivedSHA256, c.PageSHA256, c.Old, c.New = deref(received), deref(page), deref(before), deref(after)
		if c.IntakeHash, err = regChangeDigest(hash, "source check intake hash"); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, mapError(rows.Err(), "read source watch checks")
}

// Copy returns the source's current saved copy and its page.
func (r *SourceWatchRepo) Copy(ctx context.Context, pack, source string) (watch.Copy, []byte, bool, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return watch.Copy{}, nil, false, err
	}
	rows, err := r.s.db(ctx).Query(ctx, sqlWatchCopySelect, tenant.UUID(), pack, source)
	if err != nil {
		return watch.Copy{}, nil, false, mapError(err, "read saved copy")
	}
	defer rows.Close()
	if !rows.Next() {
		return watch.Copy{}, nil, false, mapError(rows.Err(), "read saved copy")
	}
	var (
		c     = watch.Copy{Pack: pack, Source: source}
		alert *uuid.UUID
		by    *uuid.UUID
		body  []byte
	)
	if err := rows.Scan(&c.Seq, &c.SHA256, &alert, &c.SavedAt, &by, &body); err != nil {
		return watch.Copy{}, nil, false, mapError(err, "scan saved copy")
	}
	if alert != nil {
		c.Alert = id.NewWatchAlertID(*alert)
	}
	c.SavedAt, c.SavedBy = c.SavedAt.UTC(), watchActorOf(by)
	return c, body, true, nil
}

// SaveCopy writes the source's next saved copy.
func (r *SourceWatchRepo) SaveCopy(ctx context.Context, c watch.Copy) error {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	_, err = r.s.db(ctx).Exec(ctx, sqlWatchCopyInsert, tenant.UUID(), c.Pack, c.Source, c.Seq, c.SHA256,
		regChangeUUID(c.Alert.UUID(), c.Alert.IsZero()), c.SavedAt.UTC(), watchActor(c.SavedBy))
	return mapError(err, "insert saved copy")
}

// CopiesByAlert returns the saved copies these alerts gave.
func (r *SourceWatchRepo) CopiesByAlert(ctx context.Context, alertIDs []id.WatchAlertID) (map[id.WatchAlertID]watch.Copy, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	raw := make([]uuid.UUID, len(alertIDs))
	for i, a := range alertIDs {
		raw[i] = a.UUID()
	}
	rows, err := r.s.db(ctx).Query(ctx, sqlWatchCopiesByAlert, tenant.UUID(), raw)
	if err != nil {
		return nil, mapError(err, "read saved copies of alerts")
	}
	defer rows.Close()
	out := map[id.WatchAlertID]watch.Copy{}
	for rows.Next() {
		var (
			c     watch.Copy
			alert uuid.UUID
			by    *uuid.UUID
		)
		if err := rows.Scan(&c.Pack, &c.Source, &c.Seq, &c.SHA256, &alert, &c.SavedAt, &by); err != nil {
			return nil, mapError(err, "scan saved copy of an alert")
		}
		c.Alert, c.SavedAt, c.SavedBy = id.NewWatchAlertID(alert), c.SavedAt.UTC(), watchActorOf(by)
		out[c.Alert] = c
	}
	return out, mapError(rows.Err(), "read saved copies of alerts")
}

// CreateAlert writes an alert and its opening event.
func (r *SourceWatchRepo) CreateAlert(ctx context.Context, a watch.Alert, opened watch.AlertEvent) error {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	if a.TenantID != tenant {
		return errs.New(errs.CategoryPolicy, errs.ReasonTenantMismatch, "The alert belongs to a tenant outside the caller's scope.")
	}
	if _, err := watch.FoldAlert(a, []watch.AlertEvent{opened}); err != nil {
		return obligationFault(err, "An alert is created by its OPENED event.")
	}
	if _, err := r.s.db(ctx).Exec(ctx, sqlWatchAlertInsert, tenant.UUID(), a.ID.UUID(), a.Pack, a.Source, opened.At.UTC()); err != nil {
		return mapError(err, "insert source watch alert")
	}
	return r.AppendAlertEvent(ctx, a.ID, opened)
}

// AppendAlertEvent writes an alert's next event.
func (r *SourceWatchRepo) AppendAlertEvent(ctx context.Context, alertID id.WatchAlertID, e watch.AlertEvent) error {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	_, err = r.s.db(ctx).Exec(ctx, sqlWatchAlertEventInsert, tenant.UUID(), alertID.UUID(), e.Seq, string(e.Kind),
		regChangeUUID(e.Check.UUID(), e.Check.IsZero()), regChangeUUID(e.Change.UUID(), e.Change.IsZero()), optString(e.Reason),
		e.At.UTC(), watchActor(e.By))
	return mapError(err, "insert source watch alert event")
}

// Alert returns one alert.
func (r *SourceWatchRepo) Alert(ctx context.Context, alertID id.WatchAlertID) (watch.Alert, error) {
	got, err := r.readAlerts(ctx, whereWatchAlertID, alertID.UUID())
	if err != nil {
		return watch.Alert{}, err
	}
	if len(got) == 0 {
		return watch.Alert{}, errs.New(errs.CategoryNotFound, errs.ReasonNotFound, "No such source alert.")
	}
	return got[0], nil
}

// OpenAlert returns the source's open alert.
func (r *SourceWatchRepo) OpenAlert(ctx context.Context, pack, source string) (watch.Alert, bool, error) {
	got, err := r.readAlerts(ctx, whereWatchAlertOpen, pack, source)
	if err != nil || len(got) == 0 {
		return watch.Alert{}, false, err
	}
	return got[0], true, nil
}

// OpenAlerts returns the pack's open alerts.
func (r *SourceWatchRepo) OpenAlerts(ctx context.Context, pack string) ([]watch.Alert, error) {
	return r.readAlerts(ctx, whereWatchAlertOpen, pack, "")
}

// Alerts returns a pack's open alerts and then its most recent closed ones, so that
// closed ones never push an open one off a list with a limit.
func (r *SourceWatchRepo) Alerts(ctx context.Context, pack string, limit int) ([]watch.Alert, error) {
	return r.readAlerts(ctx, whereWatchAlertRecent, pack, watchLimit(limit))
}

func (r *SourceWatchRepo) readAlerts(ctx context.Context, where string, args ...any) ([]watch.Alert, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := r.s.db(ctx).Query(ctx, sqlWatchAlertSelect+where, append([]any{tenant.UUID()}, args...)...)
	if err != nil {
		return nil, mapError(err, "read source watch alerts")
	}
	var (
		out []watch.Alert
		ids []uuid.UUID
	)
	for rows.Next() {
		var (
			a   = watch.Alert{TenantID: tenant}
			aid uuid.UUID
		)
		if err := rows.Scan(&aid, &a.Pack, &a.Source); err != nil {
			rows.Close()
			return nil, mapError(err, "scan source watch alert")
		}
		a.ID = id.NewWatchAlertID(aid)
		out, ids = append(out, a), append(ids, aid)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return nil, mapError(err, "read source watch alerts")
	}

	rows, err = r.s.db(ctx).Query(ctx, sqlWatchAlertEvents, tenant.UUID(), ids)
	if err != nil {
		return nil, mapError(err, "read source watch alert events")
	}
	defer rows.Close()
	events := map[id.WatchAlertID][]watch.AlertEvent{}
	for rows.Next() {
		var (
			e             watch.AlertEvent
			aid           uuid.UUID
			kind          string
			check, change *uuid.UUID
			by            *uuid.UUID
			reason        *string
		)
		if err := rows.Scan(&aid, &e.Seq, &kind, &check, &change, &reason, &e.At, &by); err != nil {
			return nil, mapError(err, "scan source watch alert event")
		}
		e.Kind, e.Reason, e.At, e.By = watch.AlertEventKind(kind), deref(reason), e.At.UTC(), watchActorOf(by)
		if check != nil {
			e.Check = id.NewWatchCheckID(*check)
		}
		if change != nil {
			e.Change = id.NewRegulatoryChangeID(*change)
		}
		k := id.NewWatchAlertID(aid)
		events[k] = append(events[k], e)
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err, "read source watch alert events")
	}
	for i := range out {
		if out[i], err = watch.FoldAlert(out[i], events[out[i].ID]); err != nil {
			return nil, obligationFault(err, "A stored source alert's history does not fold.")
		}
	}
	return out, nil
}

// Suspensions returns a source's suspension history.
func (r *SourceWatchRepo) Suspensions(ctx context.Context, pack, source string) ([]watch.Suspension, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := r.s.db(ctx).Query(ctx, sqlWatchSuspensions, tenant.UUID(), pack, source)
	if err != nil {
		return nil, mapError(err, "read source suspensions")
	}
	defer rows.Close()
	var out []watch.Suspension
	for rows.Next() {
		var (
			s  = watch.Suspension{Pack: pack, Source: source}
			by uuid.UUID
		)
		if err := rows.Scan(&s.Seq, &s.Suspended, &s.Reason, &s.At, &by); err != nil {
			return nil, mapError(err, "scan source suspension")
		}
		s.At, s.By = s.At.UTC(), id.NewUserID(by)
		out = append(out, s)
	}
	return out, mapError(rows.Err(), "read source suspensions")
}

// AppendSuspension writes a source's next suspension event.
func (r *SourceWatchRepo) AppendSuspension(ctx context.Context, s watch.Suspension) error {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	_, err = r.s.db(ctx).Exec(ctx, sqlWatchSuspensionInsert, tenant.UUID(), s.Pack, s.Source, s.Seq, s.Suspended, s.Reason,
		s.At.UTC(), s.By.UUID())
	return mapError(err, "insert source suspension")
}
