package store

import "time"

// TimeLayout is how times are kept in the database and sent in the protocol: UTC with
// milliseconds, so the text sorts in time order.
const TimeLayout = "2006-01-02T15:04:05.000Z"

// Stamp formats t in TimeLayout.
func Stamp(t time.Time) string { return t.UTC().Format(TimeLayout) }

// ParseStamp reads a time written by Stamp; a bad value gives the zero time.
func ParseStamp(s string) time.Time {
	t, _ := time.Parse(TimeLayout, s)
	return t
}
