package console

import (
	"crypto/sha256"
	"sync"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
)

const (
	// sessionIdle and sessionMax bound a staff session. They are short because
	// the access is privileged: it is opened for a task, not for the day.
	sessionIdle = 15 * time.Minute
	sessionMax  = time.Hour

	// Password guessing is bounded per username and across the console. The
	// second bound also caps how much memory failed sign-ins can take.
	failuresPerUser   = 5
	failuresUserReset = 15 * time.Minute
	failuresOverall   = 30
	failuresAllReset  = time.Minute
)

type session struct {
	user   identity.StaffUser
	opened time.Time
	seen   time.Time
	// notice is shown once, on the next page: the result of the last form.
	notice string
}

// sessions holds staff sessions in memory. The console is one process, and a
// restart signing staff out is the safe direction.
type sessions struct {
	mu   sync.Mutex
	byID map[[sha256.Size]byte]*session
}

func newSessions() *sessions { return &sessions{byID: map[[sha256.Size]byte]*session{}} }

func key(t identity.SessionToken) [sha256.Size]byte { return [sha256.Size]byte(t.Digest()) }

func (s *sessions) open(user identity.StaffUser, now time.Time) (identity.SessionToken, error) {
	token, err := identity.NewSessionToken()
	if err != nil {
		return identity.SessionToken{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.byID {
		if v.expired(now) {
			delete(s.byID, k)
		}
	}
	s.byID[key(token)] = &session{user: user, opened: now, seen: now}
	return token, nil
}

func (v *session) expired(now time.Time) bool {
	return now.Sub(v.seen) >= sessionIdle || now.Sub(v.opened) >= sessionMax
}

// use returns the session's user and marks it seen.
func (s *sessions) use(token identity.SessionToken, now time.Time) (identity.StaffUser, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.byID[key(token)]
	if !ok || v.expired(now) {
		delete(s.byID, key(token))
		return identity.StaffUser{}, false
	}
	v.seen = now
	return v.user, true
}

func (s *sessions) close(token identity.SessionToken) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byID, key(token))
}

func (s *sessions) setNotice(token identity.SessionToken, notice string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.byID[key(token)]; ok {
		v.notice = notice
	}
}

func (s *sessions) takeNotice(token identity.SessionToken) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.byID[key(token)]
	if !ok {
		return ""
	}
	n := v.notice
	v.notice = ""
	return n
}

type window struct {
	count int
	since time.Time
}

func (w *window) at(now time.Time, reset time.Duration) int {
	if now.Sub(w.since) >= reset {
		*w = window{since: now}
	}
	return w.count
}

// throttle counts failed sign-ins. Its lock is held by the caller across the
// whole check, so guesses run one at a time: two cannot both read a count of
// four, and the memory a password hash needs is needed once.
type throttle struct {
	sync.Mutex
	all    window
	byUser map[string]*window
}

func newThrottle() *throttle { return &throttle{byUser: map[string]*window{}} }

func (t *throttle) allowed(username string, now time.Time) bool {
	for name, w := range t.byUser {
		if w.at(now, failuresUserReset) == 0 {
			delete(t.byUser, name)
		}
	}
	if t.all.at(now, failuresAllReset) >= failuresOverall {
		return false
	}
	w, ok := t.byUser[username]
	return !ok || w.count < failuresPerUser
}

func (t *throttle) failed(username string, now time.Time) {
	t.all.at(now, failuresAllReset)
	t.all.count++
	w, ok := t.byUser[username]
	if !ok {
		w = &window{since: now}
		t.byUser[username] = w
	}
	w.count++
}

func (t *throttle) succeeded(username string) { delete(t.byUser, username) }
