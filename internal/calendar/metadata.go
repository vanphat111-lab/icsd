package calendar

import (
	"reflect"
	"strings"
)

// Metadata holds the validated properties and timezone definitions of a calendar.
type Metadata struct {
	properties []property
	zones      map[string]zone
}

type zone struct {
	properties  []property
	observances []observance
}

type observance struct {
	tag        string
	properties []property
}

var metadataRules = map[string]propertyRule{
	"name":             {types: []string{"text"}, parameters: []string{"language", "altrep"}, repeat: true},
	"description":      {types: []string{"text"}, parameters: []string{"language", "altrep"}, repeat: true},
	"color":            {types: []string{"text"}},
	"source":           {types: []string{"uri"}},
	"url":              {types: []string{"uri"}},
	"refresh-interval": {types: []string{"duration"}},
}

var timezoneRules = map[string]propertyRule{
	"tzid":          {types: []string{"text"}},
	"last-modified": {types: []string{"date-time"}},
	"tzurl":         {types: []string{"uri"}},
}

var observanceRules = map[string]propertyRule{
	"dtstart":      {types: []string{"date-time"}},
	"tzoffsetfrom": {types: []string{"utc-offset"}},
	"tzoffsetto":   {types: []string{"utc-offset"}},
	"rrule":        {types: []string{"recur"}},
	"rdate":        {types: []string{"date-time"}, repeat: true, multiValue: true},
	"tzname":       {types: []string{"text"}, parameters: []string{"language"}, repeat: true},
	"comment":      {types: []string{"text"}, parameters: []string{"language", "altrep"}, repeat: true},
}

// ParseMetadata validates a metadata object and replaces its supplied groups.
func ParseMetadata(value any, previous Metadata, pointer string) (Metadata, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return Metadata{}, invalidRequest(pointer, "expected calendar metadata")
	}

	for _, key := range sortedKeys(object) {
		at := pointerKey(pointer, key)
		switch key {
		case "properties":
			properties, err := parseCalendarProperties(object[key], at)
			if err != nil {
				return Metadata{}, err
			}
			previous.properties = properties
		case "timezones":
			zones, err := parseZones(object[key], at)
			if err != nil {
				return Metadata{}, err
			}
			previous.zones = zones
		default:
			return Metadata{}, invalidRequest(at, "unknown metadata field")
		}
	}
	return previous, nil
}

func parseCalendarProperties(value any, at string) ([]property, error) {
	array, ok := value.([]any)
	if !ok {
		return nil, invalidRequest(at, "expected a property array")
	}
	inputs := make([]inputProperty, 0, len(array))
	for i, value := range array {
		input, err := decodeProperty(value, pointerIndex(at, i))
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, input)
	}

	props, index, err := validateProperties(inputs, metadataRules)
	if err != nil {
		return nil, err
	}
	if p, ok := index["refresh-interval"]; ok && !positiveDuration(p.values[0]) {
		return nil, invalidCalendar(p.pointer, "REFRESH-INTERVAL must be positive")
	}

	type variant struct{ name, language string }
	seen := make(map[variant]bool)
	for i, p := range props {
		if p.name != "name" && p.name != "description" {
			continue
		}
		key := variant{name: p.name}
		if language := p.parameters["language"]; len(language) > 0 {
			key.language = strings.ToLower(language[0])
		}
		if seen[key] {
			return nil, invalidCalendar(inputs[i].pointer, "duplicate language variant")
		}
		seen[key] = true
	}
	return props, nil
}

func parseZones(value any, at string) (map[string]zone, error) {
	array, ok := value.([]any)
	if !ok {
		return nil, invalidRequest(at, "expected a timezone array")
	}
	zones := make(map[string]zone)
	for i, value := range array {
		pointer := pointerIndex(at, i)
		input, err := decodeComponent(value, "vtimezone", pointer)
		if err != nil {
			return nil, err
		}
		z, id, err := validateZone(input, pointer)
		if err != nil {
			return nil, err
		}
		if _, exists := zones[id]; exists {
			return nil, invalidCalendar(pointer, "duplicate timezone ID")
		}
		zones[id] = z
	}
	return zones, nil
}

func validateZone(input inputComponent, pointer string) (zone, string, error) {
	props, index, err := validateProperties(input.properties, timezoneRules)
	if err != nil {
		return zone{}, "", err
	}
	id, ok := index["tzid"]
	if !ok || id.values[0] == "" || id.values[0] == "icsd-empty" ||
		!allowedText(id.values[0], false) {
		return zone{}, "", invalidCalendar(pointer+"/1", "invalid or reserved timezone ID")
	}
	if last, ok := index["last-modified"]; ok && !isUTC(last.values[0]) {
		return zone{}, "", invalidCalendar(last.pointer, "LAST-MODIFIED must be UTC")
	}
	if len(input.children) == 0 {
		return zone{}, "", invalidRequest(pointer+"/2", "timezone requires at least one observance")
	}

	z := zone{properties: props}
	for i, input := range input.children {
		at := pointerIndex(pointer+"/2", i)
		properties, index, err := validateProperties(input.properties, observanceRules)
		if err != nil {
			return zone{}, "", err
		}
		start, hasStart := index["dtstart"]
		_, hasFrom := index["tzoffsetfrom"]
		_, hasTo := index["tzoffsetto"]
		if !hasStart || !hasFrom || !hasTo || isUTC(start.values[0]) {
			return zone{}, "", invalidCalendar(at, "observance requires a local DTSTART and both offsets")
		}
		for _, p := range properties {
			if p.name == "rdate" {
				for _, value := range p.values {
					if isUTC(value) {
						return zone{}, "", invalidCalendar(at, "observance RDATE must be local")
					}
				}
			}
		}
		if err := validateRuleStart(index["rrule"], start, true); err != nil {
			return zone{}, "", err
		}
		z.observances = append(z.observances, observance{tag: input.tag, properties: properties})
	}
	return z, id.values[0], nil
}

func (z zone) component() []any {
	children := make([]any, 0, len(z.observances))
	for _, child := range z.observances {
		children = append(children, []any{child.tag, propertyTuples(child.properties), []any{}})
	}
	return []any{"vtimezone", propertyTuples(z.properties), children}
}

// Object returns the canonical metadata response object.
func (m Metadata) Object() map[string]any {
	children := make([]any, 0, len(m.zones))
	for _, name := range sortedKeys(m.zones) {
		children = append(children, m.zones[name].component())
	}
	return map[string]any{"properties": propertyTuples(m.properties), "timezones": children}
}

// CheckTimezoneChanges prevents a metadata change from reinterpreting event times.
func (m Metadata) CheckTimezoneChanges(previous Metadata, events []Event) error {
	for _, event := range events {
		for _, p := range event.properties {
			if id := p.tzid(); id != "" && !reflect.DeepEqual(m.zones[id].component(), previous.zones[id].component()) {
				return invalidCalendar("/metadata/timezones", "cannot change a timezone used by an event")
			}
		}
	}
	return nil
}
