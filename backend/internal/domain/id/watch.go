package id

import "github.com/google/uuid"

// The source watch identifiers.

// WatchCheckID identifies one check of a watched source.
type WatchCheckID struct{ base }

// NewWatchCheckID wraps a raw UUID as a WatchCheckID.
func NewWatchCheckID(u uuid.UUID) WatchCheckID { return WatchCheckID{base{u}} }

// ParseWatchCheckID reads a WatchCheckID from its canonical form.
func ParseWatchCheckID(s string) (WatchCheckID, error) {
	u, err := parse("watch check id", s)
	if err != nil {
		return WatchCheckID{}, err
	}
	return NewWatchCheckID(u), nil
}

// WatchAlertID identifies one alert on a watched source.
type WatchAlertID struct{ base }

// NewWatchAlertID wraps a raw UUID as a WatchAlertID.
func NewWatchAlertID(u uuid.UUID) WatchAlertID { return WatchAlertID{base{u}} }

// ParseWatchAlertID reads a WatchAlertID from its canonical form.
func ParseWatchAlertID(s string) (WatchAlertID, error) {
	u, err := parse("watch alert id", s)
	if err != nil {
		return WatchAlertID{}, err
	}
	return NewWatchAlertID(u), nil
}
