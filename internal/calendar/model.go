// Package calendar validates producer event input and encodes iCalendar feeds.
package calendar

import (
	"encoding/json"
	"slices"
	"time"
)

// Event is a validated event. DecodeEvent constructs an Event from a JSON request.
type Event struct {
	properties        []property
	alarms            [][]property
	pointer           string
	recurrencePointer string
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
	native     []any
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// Identity identifies a master event or a single recurrence override.
type Identity struct {
	UID        string
	Recurrence string
}

// Identity returns the producer-owned identity of a validated event.
func (e Event) Identity() Identity {
	var id Identity
	for _, p := range e.properties {
		switch p.name {
		case "uid":
			id.UID = p.values[0]
		case "recurrence-id":
			id.Recurrence = p.valueType + "\x00" + p.tzid() + "\x00" + p.values[0]
		}
	}
	return id
}

// Component returns an event's canonical producer-owned jCal component.
func (e Event) Component() []any {
	children := make([]any, 0, len(e.alarms))
	for _, alarm := range e.alarms {
		children = append(children, []any{"valarm", propertyTuples(alarm), []any{}})
	}
	return []any{"vevent", propertyTuples(e.properties), children}
}

// ResponseComponent adds the version fields managed by the server.
func (e Event) ResponseComponent(version EventVersion) []any {
	children := e.Component()[2]
	return []any{"vevent", propertyTuples(withVersion(e, version)), children}
}

func (p property) tzid() string {
	if values := p.parameters["tzid"]; len(values) > 0 {
		return values[0]
	}
	return ""
}

func propertyTuples(properties []property) []any {
	props := orderedProperties(properties)
	tuples := make([]any, 0, len(props))
	for _, p := range props {
		params := make(map[string]any, len(p.parameters))
		for name, values := range p.parameters {
			if len(values) == 1 && !listParameter(name) {
				params[name] = values[0]
			} else {
				params[name] = slices.Clone(values)
			}
		}
		tuple := []any{p.name, params, p.valueType}
		for i, value := range p.values {
			switch {
			case len(p.native) > 0:
				tuple = append(tuple, p.native[i])
			case p.valueType == "integer":
				tuple = append(tuple, json.Number(value))
			default:
				tuple = append(tuple, value)
			}
		}
		tuples = append(tuples, tuple)
	}
	return tuples
}

func listParameter(name string) bool {
	switch name {
	case "member", "delegated-to", "delegated-from", "feature":
		return true
	default:
		return false
	}
}

// IdentityPointer locates the submitted UID property.
func (e Event) IdentityPointer() string { return e.pointer }
