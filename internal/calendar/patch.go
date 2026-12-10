package calendar

import "slices"

var immutableGroups = []string{"uid", "recurrence-id", "dtstamp", "created", "last-modified", "sequence"}

// PatchEvent replaces the specified property groups and alarm list.
func PatchEvent(event Event, metadata Metadata, value any) (Event, error) {
	patch, ok := value.(map[string]any)
	if !ok || len(patch) == 0 {
		return Event{}, invalidRequest("", "expected a nonempty event patch")
	}
	for _, key := range sortedKeys(patch) {
		if key != "properties" && key != "alarms" {
			return Event{}, invalidRequest(pointerKey("", key), "unknown event patch field")
		}
	}

	component, err := decodeComponent(event.Component(), "vevent", "/component")
	if err != nil {
		return Event{}, err
	}
	if value, exists := patch["properties"]; exists {
		groups, ok := value.(map[string]any)
		if !ok || len(groups) == 0 {
			return Event{}, invalidRequest("/properties", "expected nonempty property groups")
		}
		for _, key := range sortedKeys(groups) {
			at := pointerKey("/properties", key)
			if !tupleName.MatchString(key) || slices.Contains(immutableGroups, key) {
				return Event{}, invalidRequest(at, "property group is invalid or immutable")
			}
			values, ok := groups[key].([]any)
			if !ok {
				return Event{}, invalidRequest(at, "expected a property array")
			}
			component.properties = slices.DeleteFunc(component.properties, func(p inputProperty) bool { return p.name == key })
			for i, value := range values {
				pointer := pointerIndex(at, i)
				p, err := decodeProperty(value, pointer)
				if err != nil {
					return Event{}, err
				}
				if key != p.name {
					return Event{}, invalidCalendar(pointer+"/0", "tuple name must match its property group")
				}
				component.properties = append(component.properties, p)
			}
		}
	}

	if value, exists := patch["alarms"]; exists {
		children, ok := value.([]any)
		if !ok {
			return Event{}, invalidRequest("/alarms", "expected an alarm array")
		}
		component.children = nil
		for i, value := range children {
			at := pointerIndex("/alarms", i)
			alarm, err := decodeComponent(value, "valarm", at)
			if err != nil {
				return Event{}, err
			}
			component.children = append(component.children, alarm)
		}
	}
	return validateEvent(component, metadata, "/component")
}
