package http

import (
	"net/http"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/app"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/regchange"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/watch"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
	"github.com/zoikogroup/zoikotax/backend/internal/transport/http/gen"
)

// The source watch. Enumerations cross as the strings the domain names
// them.

func (rt *Router) sourceWatchUnavailable(w http.ResponseWriter, r *http.Request) bool {
	if rt.SourceWatch != nil {
		return false
	}
	writeProblem(w, r, rt.log, errs.New(errs.CategoryUnavailable, errs.ReasonUnavailable,
		"The source watch is not wired in this cell. The request was not applied."))
	return true
}

// maxCheckBody holds the largest page a check takes, in base64, and the rest of
// the request.
const maxCheckBody = app.WatchPageLimit/3*4 + 64<<10

func wholeDays(d time.Duration) int32 { return saturate32(int(d / (24 * time.Hour))) }

func toWatchedSource(s app.WatchedSource) gen.WatchedSource {
	out := gen.WatchedSource{
		ID: s.ID, Title: s.Title, Authority: s.Authority, Citation: s.Citation, Jurisdiction: s.Jurisdiction, URL: s.URL,
		Format: gen.SourceFormat(s.Format), ExpectedText: s.MustContain, Rules: append([]string{}, s.Rules...), Priority: gen.SourceWatchPriority(s.Priority),
		Owner: s.Owner, EveryDays: wholeDays(s.Limit.Every), GraceDays: wholeDays(s.Limit.Grace), State: gen.SourceWatchState(s.State),
		LastCheckAt: optTime(s.History.LastCheckAt), LastGoodCheckAt: optTime(s.History.LastGoodAt),
		Overdue: s.Overdue, NextCheckAt: optTime(s.NextCheck), PauseVersion: saturate32(s.History.Suspension.Seq),
	}
	if p := s.History.Suspension; p.Seq > 0 {
		out.LastPause = &gen.SourcePause{Paused: p.Suspended, Reason: p.Reason, RecordedAt: canonical.FormatTime(p.At), RecordedBy: p.By.String()}
	}
	if o := s.History.LastOutcome; o != "" {
		g := gen.SourceCheckOutcome(o)
		out.LastOutcome = &g
	}
	if !s.OpenAlert.IsZero() {
		a := s.OpenAlert.String()
		out.OpenAlertID = &a
	}
	return out
}

func toSourceCheck(c watch.Check) gen.SourceCheck {
	out := gen.SourceCheck{
		ID: c.ID.String(), SourceID: c.Source, Outcome: gen.SourceCheckOutcome(c.Outcome), Reason: c.Reason,
		ReceivedSha256: optStr(c.ReceivedSHA256), CheckedAt: canonical.FormatTime(c.CheckedAt),
		BySystem: c.CheckedBy.IsZero(), CheckedBy: optUserOut(c.CheckedBy),
	}
	// A PDF is compared as a file, so there are no words to show.
	if c.Outcome == watch.PossibleChange && c.Old+c.New != "" {
		out.SavedText, out.FoundText = &c.Old, &c.New
	}
	return out
}

func toSourceAlert(v app.AlertView) gen.SourceAlert {
	out := gen.SourceAlert{
		ID: v.ID.String(), SourceID: v.Source, Status: gen.SourceAlertStatus(v.Status), Version: saturate32(v.Version()),
		OpenedAt: canonical.FormatTime(v.OpenedAt()), SavedCopyReplaced: v.CopyReplaced, History: make([]gen.SourceAlertEvent, len(v.History)),
	}
	if v.Differing != nil {
		c := v.Differing.ID.String()
		out.ChangeCheckID = &c
	}
	if v.Replacement != nil {
		c := v.Replacement.ID.String()
		out.ReplacementCheckID = &c
	}
	for i, e := range v.History {
		ge := gen.SourceAlertEvent{Seq: saturate32(e.Seq), Kind: gen.SourceAlertEventKind(e.Kind), Reason: optStr(e.Reason),
			RecordedAt: canonical.FormatTime(e.At), BySystem: e.By.IsZero(), RecordedBy: optUserOut(e.By)}
		if !e.Check.IsZero() {
			c := toSourceCheck(v.Checks[e.Check])
			ge.Check = &c
		}
		if !e.Change.IsZero() {
			c := e.Change.String()
			ge.ChangeID = &c
		}
		out.History[i] = ge
	}
	return out
}

func (rt *Router) sourceAlertID(w http.ResponseWriter, r *http.Request) (id.WatchAlertID, bool) {
	aid, err := id.ParseWatchAlertID(r.PathValue("alertId"))
	if err != nil {
		writeProblem(w, r, rt.log, errs.Invalid("alertId", errs.ReasonInvalidValue, "That is not a valid source alert identifier."))
		return id.WatchAlertID{}, false
	}
	return aid, true
}

func (rt *Router) handleListWatchedSources(w http.ResponseWriter, r *http.Request) {
	if rt.sourceWatchUnavailable(w, r) {
		return
	}
	v, err := rt.SourceWatch.Sources(r.Context())
	if err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	out := gen.WatchedSourceList{Pack: optStr(v.Pack), Approved: v.Approved, Note: optStr(v.Note), AsOf: canonical.FormatTime(v.At),
		Automatic: v.Automatic, UnreachableSince: optTime(v.UnreachableSince), Sources: make([]gen.WatchedSource, len(v.Sources))}
	if v.TrialEvery > 0 {
		m := saturate32(int(v.TrialEvery / time.Minute))
		out.TrialEveryMinutes = &m
	}
	if v.Official {
		out.Official = &v.Official
	}
	for i, s := range v.Sources {
		out.Sources[i] = toWatchedSource(s)
	}
	writeJSON(w, r, rt.log, http.StatusOK, out)
}

func (rt *Router) handleListSourceChecks(w http.ResponseWriter, r *http.Request) {
	if rt.sourceWatchUnavailable(w, r) {
		return
	}
	got, err := rt.SourceWatch.Checks(r.Context(), r.PathValue("sourceId"), limitOf(r))
	if err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	out := gen.SourceCheckList{Checks: make([]gen.SourceCheck, len(got))}
	for i, c := range got {
		out.Checks[i] = toSourceCheck(c)
	}
	writeJSON(w, r, rt.log, http.StatusOK, out)
}

func (rt *Router) handleRecordSourceCheck(w http.ResponseWriter, r *http.Request) {
	if rt.sourceWatchUnavailable(w, r) {
		return
	}
	var req gen.SourceCheckRequest
	if err := decodeJSONWithin(r, &req, maxCheckBody); err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	v, created, err := rt.SourceWatch.RecordCheck(r.Context(), app.CheckInput{IntakeKey: r.Header.Get("Idempotency-Key"),
		Source: r.PathValue("sourceId"), Found: app.Found(req.Found), Page: req.Page})
	if err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	out := gen.SourceCheckResult{Check: toSourceCheck(v.Check)}
	if v.Alert != nil {
		a := toSourceAlert(*v.Alert)
		out.Alert = &a
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, r, rt.log, status, out)
}

func (rt *Router) handleSetSourcePause(w http.ResponseWriter, r *http.Request) {
	if rt.sourceWatchUnavailable(w, r) {
		return
	}
	var req gen.SourcePauseRequest
	if err := decodeJSON(r, &req); err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	v, _, err := rt.SourceWatch.Suspend(r.Context(), r.PathValue("sourceId"),
		app.SuspensionInput{Suspended: req.Paused, Reason: req.Reason, Version: int(req.ExpectedVersion)})
	if err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	writeJSON(w, r, rt.log, http.StatusOK, toWatchedSource(v))
}

func (rt *Router) handleListSourceAlerts(w http.ResponseWriter, r *http.Request) {
	if rt.sourceWatchUnavailable(w, r) {
		return
	}
	got, err := rt.SourceWatch.Alerts(r.Context(), limitOf(r))
	if err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	out := gen.SourceAlertList{Alerts: make([]gen.SourceAlert, len(got))}
	for i, v := range got {
		out.Alerts[i] = toSourceAlert(v)
	}
	writeJSON(w, r, rt.log, http.StatusOK, out)
}

func (rt *Router) handleGetSourceAlert(w http.ResponseWriter, r *http.Request) {
	if rt.sourceWatchUnavailable(w, r) {
		return
	}
	aid, ok := rt.sourceAlertID(w, r)
	if !ok {
		return
	}
	v, err := rt.SourceWatch.Alert(r.Context(), aid)
	if err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	writeJSON(w, r, rt.log, http.StatusOK, toSourceAlert(v))
}

func (rt *Router) handleRecordSourceAlertChange(w http.ResponseWriter, r *http.Request) {
	if rt.sourceWatchUnavailable(w, r) {
		return
	}
	aid, ok := rt.sourceAlertID(w, r)
	if !ok {
		return
	}
	var req gen.SourceAlertChangeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	in := app.AlertChangeInput{
		AlertClosing: app.AlertClosing{Version: int(req.ExpectedVersion), ReplaceCopy: req.ReplaceSavedCopy},
		IntakeKey:    r.Header.Get("Idempotency-Key"), Kind: regchange.Kind(req.Kind), Title: req.Title, Summary: deref(req.Summary),
		Edition: req.Edition, TaxTypes: req.TaxTypes,
	}
	for _, f := range req.ServiceFamilies {
		in.ServiceFamilies = append(in.ServiceFamilies, string(f))
	}
	var err error
	if in.PublishedOn, err = parseCivilDate("publishedOn", req.PublishedOn); err == nil {
		in.EffectiveFrom, err = parseCivilDate("effectiveFrom", req.EffectiveFrom)
	}
	if err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	v, closed, err := rt.SourceWatch.RecordAlertChange(r.Context(), aid, in)
	if err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	status := http.StatusOK
	if closed {
		status = http.StatusCreated
	}
	writeJSON(w, r, rt.log, status, toSourceAlert(v))
}

func (rt *Router) handleDismissSourceAlert(w http.ResponseWriter, r *http.Request) {
	if rt.sourceWatchUnavailable(w, r) {
		return
	}
	aid, ok := rt.sourceAlertID(w, r)
	if !ok {
		return
	}
	var req gen.SourceAlertDismissalRequest
	if err := decodeJSON(r, &req); err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	v, _, err := rt.SourceWatch.DismissAlert(r.Context(), aid, req.Reason,
		app.AlertClosing{Version: int(req.ExpectedVersion), ReplaceCopy: req.ReplaceSavedCopy})
	if err != nil {
		writeProblem(w, r, rt.log, err)
		return
	}
	writeJSON(w, r, rt.log, http.StatusOK, toSourceAlert(v))
}
