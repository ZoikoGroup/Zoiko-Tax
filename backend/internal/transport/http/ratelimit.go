package http

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
)

// limiter is a fixed-window counter per key, held in memory.
//
// It guards the public routes that make the cell send mail or try a
// credential, where one anonymous client could otherwise fill an inbox or
// grind through links. It is per process: a cell with several replicas
// allows each its own window, which bounds abuse rather than metering it, and
// that is the job here.
type limiter struct {
	max    int
	window time.Duration

	mu   sync.Mutex
	hits map[string]*windowCount
	now  func() time.Time
}

type windowCount struct {
	start time.Time
	n     int
}

// pruneAt is the number of keys at which expired windows are swept, so a
// stream of distinct keys cannot grow the map without bound.
const pruneAt = 10_000

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, hits: map[string]*windowCount{}, now: time.Now}
}

// allow counts one request for key, and reports whether it is within the
// limit — and if not, how long until the window resets.
func (l *limiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.hits) >= pruneAt {
		for k, w := range l.hits {
			if now.Sub(w.start) >= l.window {
				delete(l.hits, k)
			}
		}
	}
	w, ok := l.hits[key]
	if !ok || now.Sub(w.start) >= l.window {
		l.hits[key] = &windowCount{start: now, n: 1}
		return true, 0
	}
	if w.n >= l.max {
		return false, w.start.Add(l.window).Sub(now)
	}
	w.n++
	return true, 0
}

// The limits on the three AI endpoints. Each call is a call to the model
// gateway, so one tenant must not be able to flood it. NEEDS A PRODUCT DECISION:
// these are conservative defaults, not agreed figures.
//
// How they were chosen: the window is one minute, not the fifteen of the
// credential limits, because a person who reaches the limit must not wait a
// quarter of an hour; the longest Retry-After is a minute. A person asks for an
// explanation, reads it and moves on, so even a busy analyst makes a few calls a
// minute; 20 a minute is a call every three seconds, shared by everyone in the
// tenant, and is far below what a script does. Classification is reviewed in
// runs, so it gets half as much again. Each endpoint has its own budget, so
// reading decisions does not use up the classification allowance.
//
// Like every limit here this is per process (see limiter), so a cell with
// several replicas allows each its own window.
const (
	aiWindow                       = time.Minute
	explainDecisionPerWindow       = 20
	explainObligationPerWindow     = 20
	proposeClassificationPerWindow = 30
)

// limits are the windows on the public mail and credential routes, and on the
// AI endpoints (per tenant).
type limits struct {
	resetByClient   *limiter
	resetByAccount  *limiter
	linkByClient    *limiter
	contactByClient *limiter

	explainDecisionByTenant   *limiter
	explainObligationByTenant *limiter
	proposeByTenant           *limiter
}

func newLimits() limits {
	return limits{
		resetByClient:   newLimiter(10, 15*time.Minute),
		resetByAccount:  newLimiter(3, 15*time.Minute),
		linkByClient:    newLimiter(20, 15*time.Minute),
		contactByClient: newLimiter(5, time.Hour),

		explainDecisionByTenant:   newLimiter(explainDecisionPerWindow, aiWindow),
		explainObligationByTenant: newLimiter(explainObligationPerWindow, aiWindow),
		proposeByTenant:           newLimiter(proposeClassificationPerWindow, aiWindow),
	}
}

// refuseIfLimited counts the request against l under key and, past the limit,
// answers 429 with the seconds until the window resets.
func (rt *Router) refuseIfLimited(w http.ResponseWriter, r *http.Request, l *limiter, key string) bool {
	ok, wait := l.allow(key)
	if ok {
		return false
	}
	secs := int(wait.Round(time.Second) / time.Second)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeProblem(w, r, rt.log, errs.New(errs.CategoryPolicy, errs.ReasonRateLimited,
		"Too many requests. Retry after the interval given in Retry-After."))
	return true
}

// refuseIfOverTenantLimit counts the request against l under the caller's tenant
// and, past the limit, answers 429 as refuseIfLimited does. It is for the AI
// endpoints and must be called after the route has authenticated the caller and
// checked the role (the router wraps every handler in both), so a caller who is
// refused there never uses the tenant's allowance; and before the service is
// asked, so a refused request never reaches the model gateway. A request counts
// once it has passed the handler's own cheap checks (a malformed id or body is
// refused before this), whether or not the gateway then answers.
func (rt *Router) refuseIfOverTenantLimit(w http.ResponseWriter, r *http.Request, l *limiter) bool {
	sc, ok := security.From(r.Context())
	if !ok {
		// Unreachable behind requireRole; the route's own check refuses it.
		return false
	}
	return rt.refuseIfLimited(w, r, l, sc.Tenant().String())
}
