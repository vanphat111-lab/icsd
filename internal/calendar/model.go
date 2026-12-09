// Package calendar validates producer event input and encodes iCalendar feeds.
package calendar

import (
	"slices"
	"time"
)

// Event is a validated event. DecodeEvent constructs an Event from a JSON request.
type Event struct {
	properties []property
	alarms     [][]property
}

// EventVersion supplies the server-managed fields for an event representation.
type EventVersion struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	Sequence  int32
}

// InputError describes a request error and its location as a JSON Pointer.
type InputError struct {
	Status  int
	Code    string
	Pointer string
	Detail  string
}

func (e *InputError) Error() string {
	if e.Pointer == "" {
		return e.Detail
	}
	return e.Pointer + ": " + e.Detail
}

type property struct {
	name       string
	parameters map[string][]string
	valueType  string
	values     []string
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
