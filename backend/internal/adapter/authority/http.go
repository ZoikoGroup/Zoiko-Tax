// Package authority holds concrete authority adapters.
//
// HTTPAdapter is the reference implementation, and it exists mainly to be the
// worked example of ADR-0016 §2.2 that every real adapter is written against.
// The interesting code is classify and interpret: the decision of which
// failures are uncertain and which are safely retryable, and of what an answer
// is allowed to claim. Getting the first wrong is how a return gets filed
// twice; getting the second wrong is how a filing is recorded that the
// authority never acknowledged.
//
// What the adapter may conclude from the wire (ZTAX-COMP-REQ-0055,
// ZTAX-EXC-2026-0018):
//
//   - Nothing left (DNS failure, refused connection): PREPARED, safe to send.
//   - It left and we cannot say what happened (timeout, reset, 5xx, a 4xx or
//     2xx whose body is not a receipt we can verify, a 3xx, a query that
//     finds nothing): UNCERTAIN_SUBMISSION. A person establishes what the
//     authority holds.
//   - It left and the authority answered: TRANSMITTED. With a verified receipt
//     the outcome carries it; without one it carries nothing more.
//
// It never concludes ACCEPTED, REJECTED or FILED. Those are a person recording
// the authority's acknowledgement on the compliance package, which demands the
// authority's reference and the raw response (ZTAX-COMP-REQ-0056, -0063). A
// status code and a header are not that acknowledgement, however they look.
//
// The receipt contract. A response body is a receipt when it is JSON of the
// shape
//
//	{"authorityReference": "...", "status": "RECEIVED", "requestDigest": "..."}
//
// where status is one of ZTAX-COMP-001 §16's acknowledgements and
// requestDigest is the X-ZoikoTax-Request-Digest this submission was sent
// with. A receipt is verified against the submission (Receipt.VerifyAgainst):
// a digest that is not ours, a status outside the vocabulary, or a claim of
// receipt with no reference is not a receipt, and the attempt is uncertain.
// A real authority's format is mapped onto this contract by its own adapter;
// the contract is what the rest of the estate relies on.
package authority

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/authority"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/compliance"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/clock"
)

// MaxReceiptBytes bounds the response body read as a receipt. A larger body
// is not a receipt this adapter reads, and the attempt is uncertain.
const MaxReceiptBytes = 64 << 10

// HTTPAdapter files over HTTP.
type HTTPAdapter struct {
	AdapterID authority.AdapterID
	// SubmitURL and ResolveURL are the authority's endpoints. ResolveURL may be
	// empty, which means the authority offers no query facility — and then an
	// uncertain attempt stays uncertain until a person establishes what
	// happened, which is the honest outcome rather than a guess.
	SubmitURL  string
	ResolveURL string

	Client *http.Client
	Clock  clock.Clock
}

// ID names the adapter.
func (a *HTTPAdapter) ID() authority.AdapterID { return a.AdapterID }

// Submit files a return.
func (a *HTTPAdapter) Submit(ctx context.Context, s authority.Submission) (authority.Outcome, error) {
	if a.SubmitURL == "" {
		// A configuration fault, and it definitely did not reach the authority,
		// so it is an error rather than an uncertain outcome.
		return authority.Outcome{}, fmt.Errorf("authority: adapter %s has no submit URL", a.AdapterID)
	}
	if strings.TrimSpace(s.RequestDigest) == "" {
		// Without a digest no receipt can ever be verified, so nothing this
		// submission produced could be evidenced. Refused before sending.
		return authority.Outcome{}, fmt.Errorf("authority: submission %s carries no request digest", s.AttemptID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.SubmitURL, bytes.NewReader(s.Payload))
	if err != nil {
		return authority.Outcome{}, fmt.Errorf("authority: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/xml")
	req.Header.Set("Accept", "application/json")
	// The digest travels so the authority's own logs and ours can be correlated
	// during a dispute, and so the receipt can echo it back: the echo is what
	// proves a receipt answers this submission.
	req.Header.Set("X-ZoikoTax-Request-Digest", s.RequestDigest)

	resp, err := a.client().Do(req)
	if err != nil {
		return a.classify(err), nil
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		rc, why := a.interpret(resp, s)
		switch {
		case rc != nil:
			return a.transmitted(rc, fmt.Sprintf(
				"The authority answered %d with a receipt for this submission (%s). Its acknowledgement is recorded by a person (ZTAX-COMP-REQ-0055).",
				resp.StatusCode, rc.Acknowledgement)), nil
		case why == "":
			// A 2xx and no body. The authority has it, as far as the transport
			// can tell, and that is all that can be said: no reference, no
			// status, nothing to evidence a filing with. A person establishes
			// what the authority holds. Any X-Authority-Reference header is
			// deliberately not read as a reference — a header is not a
			// receipt and cannot be verified against this submission.
			return authority.Outcome{
				State:     authority.StateTransmitted,
				Detail:    fmt.Sprintf("The authority answered %d without a receipt. That it was received is not established; a person records the authority's acknowledgement.", resp.StatusCode),
				SettledAt: a.now(),
			}, nil
		default:
			// A 2xx with a body we cannot verify as a receipt for this
			// submission. Treating it as received would record evidence we do
			// not have; treating it as refused would invite a retry of
			// something that probably landed. Uncertain is the honest reading.
			return a.uncertain(errs.ReasonReviewRequired,
				fmt.Sprintf("The authority answered %d, but its response is not a receipt for this submission: %s.", resp.StatusCode, why)), nil
		}

	case resp.StatusCode >= 400 && resp.StatusCode < 500:
		// A refusal is only the authority's refusal when it says so in a
		// receipt for this submission. A bare 4xx may be a gateway, a proxy
		// or an expired session speaking, and some authorities process the
		// filing before failing the response — so a status code alone is not
		// "nothing was filed".
		rc, why := a.interpret(resp, s)
		if rc != nil {
			if to, _ := rc.Acknowledgement.Outcome(); to == compliance.StatusRejected {
				return a.transmitted(rc, fmt.Sprintf(
					"The authority answered %d with a rejection receipt for this submission (%s). The rejection is recorded by a person.",
					resp.StatusCode, rc.Acknowledgement)), nil
			}
			why = fmt.Sprintf("a %d carried a receipt saying %s, which contradicts it", resp.StatusCode, rc.Acknowledgement)
		}
		if why == "" {
			why = "there was no receipt"
		}
		return a.uncertain(errs.ReasonReviewRequired,
			fmt.Sprintf("The authority refused the request with status %d and %s; whether anything was filed is for a person to establish.", resp.StatusCode, why)), nil

	default:
		// A 5xx is the case the whole package is written around. The authority
		// may have accepted and failed to tell us, so this is emphatically not
		// a retry — and whatever its body says, a server that failed its own
		// response is not a source of receipts. A 1xx or 3xx is not an answer
		// either (the default client does not follow redirects, which would
		// re-send a filing to somewhere we did not choose).
		return a.uncertain(errs.ReasonUnavailable,
			fmt.Sprintf("The authority returned status %d; whether the submission was accepted is unknown.", resp.StatusCode)), nil
	}
}

// Resolve asks the authority what it holds, without sending a filing.
//
// What comes back is evidence for the person resolving the attempt. A verified
// receipt is TRANSMITTED with the receipt attached; everything else, "not
// found" included, stays UNCERTAIN_SUBMISSION. The resolution itself —
// CONFIRMED_FILED, CONFIRMED_NOT_FILED — is that person's to record on the
// compliance package (ZTAX-COMP-001 §15).
func (a *HTTPAdapter) Resolve(ctx context.Context, s authority.Submission) (authority.Outcome, error) {
	if a.ResolveURL == "" {
		// No query facility. Saying so plainly is better than a guess: the
		// resolution is a person reading a portal, recorded through the same
		// path, and the attempt stays uncertain until they do.
		return a.uncertain(errs.ReasonReviewRequired,
			"This authority offers no submission query. Resolution requires a person to establish what was filed."), nil
	}
	if strings.TrimSpace(s.RequestDigest) == "" {
		return authority.Outcome{}, fmt.Errorf("authority: submission %s carries no request digest", s.AttemptID)
	}

	endpoint, err := url.Parse(a.ResolveURL)
	if err != nil {
		return authority.Outcome{}, fmt.Errorf("authority: parse resolve url: %w", err)
	}
	q := endpoint.Query()
	q.Set("digest", s.RequestDigest)
	endpoint.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return authority.Outcome{}, fmt.Errorf("authority: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := a.client().Do(req)
	if err != nil {
		// A failed query changes nothing: the attempt was uncertain and still
		// is. This is why Resolve is safe to call repeatedly — it is a read,
		// and a failed read leaves the world where it was.
		return a.uncertain(errs.ReasonUnavailable, "The authority could not be queried. The submission remains uncertain."), nil
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK:
		rc, why := a.interpret(resp, s)
		if rc != nil {
			return a.transmitted(rc, fmt.Sprintf(
				"The authority holds a submission with this digest (%s). A person records the resolution from this receipt.", rc.Acknowledgement)), nil
		}
		if why == "" {
			why = "the answer carried no receipt"
		}
		return a.uncertain(errs.ReasonReviewRequired,
			fmt.Sprintf("The authority answered the query, but %s. The submission remains uncertain.", why)), nil

	case http.StatusNotFound:
		// The query found nothing. That is not the authority saying it was
		// never filed: indexes lag, queries miss, and a 404 can come from a
		// proxy as easily as from the authority. Converting it into
		// "rejected" is what made an uncertain attempt look safely retryable
		// on a guess, which is the duplicate filing this package exists to
		// prevent. A person confirms CONFIRMED_NOT_FILED.
		return a.uncertain(errs.ReasonReviewRequired,
			"The authority's query found no submission with this digest. That is not proof it was not filed; a person confirms it before anything is sent again."), nil

	default:
		return a.uncertain(errs.ReasonUnavailable,
			fmt.Sprintf("The authority query returned status %d. The submission remains uncertain.", resp.StatusCode)), nil
	}
}

// wireReceipt is the receipt contract on the wire. Fields beyond these are
// allowed and ignored: an authority's answer says more than we rely on.
type wireReceipt struct {
	AuthorityReference string `json:"authorityReference"`
	Status             string `json:"status"`
	RequestDigest      string `json:"requestDigest"`
}

// interpret reads a response body as a receipt for s.
//
// It returns the verified receipt, or nil and why the body is not one. Both
// nil and "" means the body was empty: no receipt was offered, which is a
// different fact from an offered receipt that failed.
func (a *HTTPAdapter) interpret(resp *http.Response, s authority.Submission) (*authority.Receipt, string) {
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxReceiptBytes+1))
	switch {
	case err != nil:
		return nil, "the response body could not be read"
	case len(body) > MaxReceiptBytes:
		return nil, fmt.Sprintf("the response body exceeds %d bytes", MaxReceiptBytes)
	case len(bytes.TrimSpace(body)) == 0:
		return nil, ""
	}
	mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || (mt != "application/json" && !strings.HasSuffix(mt, "+json")) {
		return nil, fmt.Sprintf("the response is %q, not a JSON receipt", resp.Header.Get("Content-Type"))
	}
	var w wireReceipt
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&w); err != nil {
		return nil, "the receipt does not parse"
	}
	if dec.More() {
		return nil, "the receipt is followed by more data"
	}
	rc := authority.Receipt{
		AuthorityRef:    strings.TrimSpace(w.AuthorityReference),
		Acknowledgement: compliance.Acknowledgement(strings.TrimSpace(w.Status)),
		RequestDigest:   strings.TrimSpace(w.RequestDigest),
		Raw:             string(body),
	}
	if err := rc.VerifyAgainst(s); err != nil {
		return nil, strings.TrimPrefix(err.Error(), "authority: ")
	}
	return &rc, ""
}

func (a *HTTPAdapter) transmitted(rc *authority.Receipt, detail string) authority.Outcome {
	return authority.Outcome{State: authority.StateTransmitted, Receipt: rc, Detail: detail, SettledAt: a.now()}
}

func (a *HTTPAdapter) uncertain(reason errs.ReasonCode, detail string) authority.Outcome {
	return authority.Outcome{State: authority.StateUncertain, Reason: reason, Detail: detail, SettledAt: a.now()}
}

// classify turns a transport error into an outcome.
//
// This is the function to read carefully when writing a new adapter. The
// distinction it draws is not between kinds of error but between "the request
// certainly never left" and "the request may have arrived", and only the first
// is safe to retry:
//
//   - A DNS failure or a refused connection means nothing was written to a
//     socket. Nothing reached the authority, so the attempt is still PREPARED
//     and can be sent again.
//   - A timeout, a reset, or a closed connection mid-response means bytes were
//     written and we do not know what happened to them. That is UNCERTAIN, and
//     no amount of "it was probably fine" justifies a retry.
//
// When in doubt the answer is UNCERTAIN. The cost of a wrong UNCERTAIN is a
// person spending ten minutes checking a portal; the cost of a wrong PREPARED
// is a duplicate filing.
func (a *HTTPAdapter) classify(err error) authority.Outcome {
	now := a.now()

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return authority.Outcome{
			State: authority.StatePrepared, Reason: errs.ReasonUnavailable,
			Detail:    "The authority's address could not be resolved. Nothing was sent.",
			SettledAt: now,
		}
	}

	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return authority.Outcome{
			State: authority.StatePrepared, Reason: errs.ReasonUnavailable,
			Detail:    "The connection to the authority was refused. Nothing was sent.",
			SettledAt: now,
		}
	}

	return authority.Outcome{
		State: authority.StateUncertain, Reason: errs.ReasonUnavailable,
		Detail:    "The submission was sent and no response was received; whether it was accepted is unknown.",
		SettledAt: now,
	}
}

func (a *HTTPAdapter) client() *http.Client {
	if a.Client != nil {
		return a.Client
	}
	// A bounded default. An unbounded filing request is one that holds a
	// connection until something else times out, and the something else is
	// usually the caller, which turns a slow authority into an outage.
	//
	// Redirects are not followed: a 307 or 308 re-sends the filing body to an
	// address the authority's response chose, which is a second submission
	// nobody approved. The 3xx comes back to Submit, which reads it as
	// uncertain.
	return &http.Client{
		Timeout:       60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (a *HTTPAdapter) now() time.Time {
	if a.Clock != nil {
		return a.Clock.Now()
	}
	return clock.System{}.Now()
}
