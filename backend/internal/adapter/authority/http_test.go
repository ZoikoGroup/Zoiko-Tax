package authority_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	adapter "github.com/zoikogroup/zoikotax/backend/internal/adapter/authority"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/authority"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/compliance"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
)

// The reference adapter against ZTAX-COMP-REQ-0055: transport success is never
// filing (ZTAX-EXC-2026-0018). Every branch of the mapping from what the wire
// said to an outcome is exercised against an httptest server, and every
// outcome is held to Outcome.ValidateFromAdapter — PREPARED, TRANSMITTED or
// UNCERTAIN_SUBMISSION, never ACCEPTED or REJECTED, and a receipt only when it
// echoes this submission's digest.

const digest = "sha256:5f1d2c0a9b8e7d6c5b4a3f2e1d0c9b8a7f6e5d4c3b2a1f0e9d8c7b6a5f4e3d2c"

var when = time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)

func submission() authority.Submission {
	return authority.Submission{
		AttemptID:     id.NewSubmissionAttemptID(uuid.MustParse("00000000-0000-7000-8000-000000000071")),
		TenantID:      id.NewTenantID(uuid.MustParse("00000000-0000-7000-8000-000000000001")),
		ObligationID:  id.NewObligationID(uuid.MustParse("00000000-0000-7000-8000-000000000011")),
		AdapterID:     "us-test",
		RequestDigest: digest,
		Payload:       []byte("<return/>"),
	}
}

func newAdapter(submitURL, resolveURL string) *adapter.HTTPAdapter {
	return &adapter.HTTPAdapter{AdapterID: "us-test", SubmitURL: submitURL, ResolveURL: resolveURL, Clock: clock.Fixed{Instant: when}}
}

// reply answers with a status, a content type and a body.
func reply(status int, contentType, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func receiptJSON(ref, status, dig string) string {
	return `{"authorityReference":"` + ref + `","status":"` + status + `","requestDigest":"` + dig + `","extra":{"ignored":true}}`
}

// check holds an outcome to the adapter contract and to the state wanted.
func check(t *testing.T, o authority.Outcome, want authority.State, wantReceipt bool) {
	t.Helper()
	if err := o.ValidateFromAdapter(submission()); err != nil {
		t.Fatalf("outcome breaks the adapter contract: %v (%+v)", err, o)
	}
	if o.State == authority.StateAccepted || o.State == authority.StateRejected {
		t.Fatalf("the adapter concluded %s from the transport (ZTAX-COMP-REQ-0055)", o.State)
	}
	if o.State != want {
		t.Fatalf("state %s, want %s (%s)", o.State, want, o.Detail)
	}
	if (o.Receipt != nil) != wantReceipt {
		t.Fatalf("receipt %+v, want present=%v (%s)", o.Receipt, wantReceipt, o.Detail)
	}
	if o.AuthorityRef != "" {
		t.Fatalf("the adapter surfaced authority reference %q outside a verified receipt", o.AuthorityRef)
	}
}

func submit(t *testing.T, h http.Handler) authority.Outcome {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	o, err := newAdapter(srv.URL, "").Submit(context.Background(), submission())
	if err != nil {
		t.Fatalf("submit returned an error for an answer from the authority: %v", err)
	}
	return o
}

func TestCOMPREQ0055SubmitNeverConcludesAcceptanceFromTheTransport(t *testing.T) {
	cases := []struct {
		name        string
		h           http.Handler
		want        authority.State
		wantReceipt bool
		wantReason  errs.ReasonCode
	}{
		// The defect: a 2xx and a reference header used to be ACCEPTED.
		{"2xx with a reference header and no body is transmitted, not accepted",
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Authority-Reference", "IRS-123")
				w.WriteHeader(http.StatusOK)
			}), authority.StateTransmitted, false, ""},
		{"202 with no body is transmitted", reply(http.StatusAccepted, "", ""), authority.StateTransmitted, false, ""},
		{"2xx with a verified RECEIVED receipt is transmitted with it",
			reply(http.StatusOK, "application/json", receiptJSON("IRS-123", "RECEIVED", digest)), authority.StateTransmitted, true, ""},
		{"2xx with a verified ACCEPTED receipt is still only transmitted",
			reply(http.StatusOK, "application/json; charset=utf-8", receiptJSON("IRS-123", "ACCEPTED", digest)), authority.StateTransmitted, true, ""},
		{"2xx with a verified rejection receipt is transmitted with it",
			reply(http.StatusOK, "application/problem+json", receiptJSON("", "REJECTED_VALIDATION", digest)), authority.StateTransmitted, true, ""},
		{"2xx whose receipt echoes another digest is uncertain",
			reply(http.StatusOK, "application/json", receiptJSON("IRS-123", "ACCEPTED", "sha256:other")), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"2xx whose receipt echoes no digest is uncertain",
			reply(http.StatusOK, "application/json", receiptJSON("IRS-123", "ACCEPTED", "")), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"2xx whose receipt claims receipt without a reference is uncertain",
			reply(http.StatusOK, "application/json", receiptJSON("", "RECEIVED", digest)), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"2xx whose receipt status is outside the vocabulary is uncertain",
			reply(http.StatusOK, "application/json", receiptJSON("IRS-123", "OK", digest)), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"2xx whose receipt says UNKNOWN is uncertain",
			reply(http.StatusOK, "application/json", receiptJSON("IRS-123", "UNKNOWN", digest)), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"2xx with an unparseable body is uncertain",
			reply(http.StatusOK, "application/json", `{"authorityReference":`), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"2xx with a receipt followed by more data is uncertain",
			reply(http.StatusOK, "application/json", receiptJSON("IRS-123", "RECEIVED", digest)+`{}`), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"2xx with a non-JSON body is uncertain",
			reply(http.StatusOK, "application/xml", `<ack ref="IRS-123"/>`), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"2xx with an oversized body is uncertain",
			reply(http.StatusOK, "application/json", `{"pad":"`+strings.Repeat("x", adapter.MaxReceiptBytes)+`"}`), authority.StateUncertain, false, errs.ReasonReviewRequired},
		// The other half of the defect: a bare 4xx used to be REJECTED.
		{"4xx with no receipt is uncertain, not rejected",
			reply(http.StatusBadRequest, "text/plain", "bad request"), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"4xx with a verified rejection receipt is transmitted with it",
			reply(http.StatusUnprocessableEntity, "application/json", receiptJSON("IRS-R-9", "REJECTED_VALIDATION", digest)), authority.StateTransmitted, true, ""},
		{"4xx whose receipt claims acceptance is uncertain",
			reply(http.StatusConflict, "application/json", receiptJSON("IRS-123", "ACCEPTED", digest)), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"4xx whose rejection receipt is for another digest is uncertain",
			reply(http.StatusBadRequest, "application/json", receiptJSON("", "REJECTED_VALIDATION", "sha256:other")), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"5xx is uncertain whatever its body says",
			reply(http.StatusBadGateway, "application/json", receiptJSON("IRS-123", "ACCEPTED", digest)), authority.StateUncertain, false, errs.ReasonUnavailable},
		{"a 3xx is not followed and is uncertain",
			http.RedirectHandler("/elsewhere", http.StatusTemporaryRedirect), authority.StateUncertain, false, errs.ReasonUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := submit(t, tc.h)
			check(t, o, tc.want, tc.wantReceipt)
			if o.Reason != tc.wantReason {
				t.Fatalf("reason %s, want %s", o.Reason, tc.wantReason)
			}
			if o.Receipt != nil && (o.Receipt.RequestDigest != digest || o.Receipt.Raw == "") {
				t.Fatalf("receipt not bound to this submission: %+v", o.Receipt)
			}
		})
	}
}

func TestCOMPREQ0055SubmitSendsTheDigestAndAVerifiedReceiptCarriesTheAuthoritysWords(t *testing.T) {
	var gotDigest, gotBody, gotMethod string
	o := submit(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotDigest = r.Method, r.Header.Get("X-ZoikoTax-Request-Digest")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		reply(http.StatusOK, "application/json", receiptJSON(" IRS-123 ", "RECEIVED", digest))(w, r)
	}))
	if gotMethod != http.MethodPost || gotDigest != digest || gotBody != "<return/>" {
		t.Fatalf("request %s digest %q body %q", gotMethod, gotDigest, gotBody)
	}
	check(t, o, authority.StateTransmitted, true)
	if o.Receipt.AuthorityRef != "IRS-123" || o.Receipt.Acknowledgement != compliance.AckReceived || !o.SettledAt.Equal(when) {
		t.Fatalf("receipt %+v at %s", o.Receipt, o.SettledAt)
	}
}

func TestCOMPREQ0055ARedirectIsNotFollowedWithTheFiling(t *testing.T) {
	var reached atomic.Bool
	mux := http.NewServeMux()
	mux.Handle("/submit", http.RedirectHandler("/elsewhere", http.StatusPermanentRedirect))
	mux.HandleFunc("/elsewhere", func(w http.ResponseWriter, r *http.Request) {
		reached.Store(true)
		reply(http.StatusOK, "application/json", receiptJSON("X", "ACCEPTED", digest))(w, r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	o, err := newAdapter(srv.URL+"/submit", "").Submit(context.Background(), submission())
	if err != nil {
		t.Fatal(err)
	}
	check(t, o, authority.StateUncertain, false)
	if reached.Load() {
		t.Fatal("the filing was re-sent to the redirect target")
	}
}

func TestCOMPREQ0055ATimeoutAfterSendIsUncertain(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	a := newAdapter(srv.URL, "")
	a.Client = &http.Client{Timeout: 50 * time.Millisecond}
	o, err := a.Submit(context.Background(), submission())
	if err != nil {
		t.Fatalf("a timeout was an error, which invites a retry: %v", err)
	}
	check(t, o, authority.StateUncertain, false)
	if o.Reason != errs.ReasonUnavailable {
		t.Fatalf("reason %s", o.Reason)
	}
}

func TestCOMPREQ0055AResponseCutOffMidBodyIsUncertain(t *testing.T) {
	o := submit(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 500\r\n\r\n{\"authorityReference\":")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	check(t, o, authority.StateUncertain, false)
}

func TestCOMPREQ0055ARefusedConnectionSentNothing(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	o, err := newAdapter("http://"+addr+"/submit", "").Submit(context.Background(), submission())
	if err != nil {
		t.Fatal(err)
	}
	check(t, o, authority.StatePrepared, false)
}

func TestCOMPREQ0055MisconfigurationIsAnErrorBeforeAnythingIsSent(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	if _, err := newAdapter("", "").Submit(context.Background(), submission()); err == nil {
		t.Fatal("no submit URL was not an error")
	}
	s := submission()
	s.RequestDigest = ""
	if _, err := newAdapter(srv.URL, "").Submit(context.Background(), s); err == nil {
		t.Fatal("a submission with no digest was sent; no receipt for it could ever verify")
	}
	if _, err := newAdapter("", srv.URL).Resolve(context.Background(), s); err == nil {
		t.Fatal("a query with no digest was sent")
	}
	if hits.Load() != 0 {
		t.Fatalf("%d requests reached the authority", hits.Load())
	}
}

func TestCOMPREQ0055ResolveNeverConcludesAnOutcome(t *testing.T) {
	cases := []struct {
		name        string
		h           http.Handler
		want        authority.State
		wantReceipt bool
		wantReason  errs.ReasonCode
	}{
		{"a verified receipt is evidence for the person resolving it",
			reply(http.StatusOK, "application/json", receiptJSON("IRS-123", "ACCEPTED", digest)), authority.StateTransmitted, true, ""},
		{"a reference header without a receipt is uncertain",
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Authority-Reference", "IRS-123")
				w.WriteHeader(http.StatusOK)
			}), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"a receipt for another digest is uncertain",
			reply(http.StatusOK, "application/json", receiptJSON("IRS-999", "ACCEPTED", "sha256:other")), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"an unparseable answer is uncertain",
			reply(http.StatusOK, "application/json", "not json"), authority.StateUncertain, false, errs.ReasonReviewRequired},
		// The defect: a 404 used to be REJECTED, i.e. safely re-fileable.
		{"not found is not 'not filed'",
			reply(http.StatusNotFound, "", ""), authority.StateUncertain, false, errs.ReasonReviewRequired},
		{"a failed query is uncertain",
			reply(http.StatusServiceUnavailable, "", ""), authority.StateUncertain, false, errs.ReasonUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var query string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query = r.URL.Query().Get("digest")
				if r.Method != http.MethodGet {
					t.Errorf("resolve sent a %s", r.Method)
				}
				tc.h.ServeHTTP(w, r)
			}))
			defer srv.Close()
			o, err := newAdapter("", srv.URL+"/query").Resolve(context.Background(), submission())
			if err != nil {
				t.Fatal(err)
			}
			if query != digest {
				t.Fatalf("queried digest %q", query)
			}
			check(t, o, tc.want, tc.wantReceipt)
			if o.Reason != tc.wantReason {
				t.Fatalf("reason %s, want %s", o.Reason, tc.wantReason)
			}
		})
	}
}

func TestCOMPREQ0055ResolveWithoutAQueryFacilityOrAReachableAuthorityStaysUncertain(t *testing.T) {
	o, err := newAdapter("", "").Resolve(context.Background(), submission())
	if err != nil {
		t.Fatal(err)
	}
	check(t, o, authority.StateUncertain, false)
	if o.Reason != errs.ReasonReviewRequired {
		t.Fatalf("reason %s", o.Reason)
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	o, err = newAdapter("", "http://"+addr+"/query").Resolve(context.Background(), submission())
	if err != nil {
		t.Fatal(err)
	}
	check(t, o, authority.StateUncertain, false)
}

func TestCOMPREQ0055TheAdapterContractRefusesAConcludedOutcome(t *testing.T) {
	s := submission()
	for _, o := range []authority.Outcome{
		{State: authority.StateAccepted, AuthorityRef: "IRS-1"},
		{State: authority.StateRejected, Reason: errs.ReasonInvalidValue},
		{State: authority.StateUncertain, Receipt: &authority.Receipt{AuthorityRef: "IRS-1", Acknowledgement: compliance.AckAccepted, RequestDigest: digest}},
		{State: authority.StateTransmitted, Receipt: &authority.Receipt{AuthorityRef: "IRS-1", Acknowledgement: compliance.AckAccepted, RequestDigest: "sha256:other"}},
	} {
		if err := o.ValidateFromAdapter(s); err == nil {
			t.Fatalf("an adapter outcome %+v passed the contract", o)
		}
	}
}
