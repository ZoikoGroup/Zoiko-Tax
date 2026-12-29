package idgen

import "github.com/zoikogroup/zoikotax/backend/internal/domain/id"

// WatchCheckID returns a fresh WatchCheckID.
func WatchCheckID(g Generator) (id.WatchCheckID, error) {
	u, err := g.NewUUID()
	if err != nil {
		return id.WatchCheckID{}, err
	}
	return id.NewWatchCheckID(u), nil
}

// WatchAlertID returns a fresh WatchAlertID.
func WatchAlertID(g Generator) (id.WatchAlertID, error) {
	u, err := g.NewUUID()
	if err != nil {
		return id.WatchAlertID{}, err
	}
	return id.NewWatchAlertID(u), nil
}
