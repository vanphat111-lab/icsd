package calendar

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	tupleName     = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	pointerEscape = strings.NewReplacer("~", "~0", "/", "~1")
)

var valueTypes = map[string]bool{
	"text": true, "uri": true, "cal-address": true, "integer": true, "float": true,
	"date": true, "date-time": true, "duration": true, "period": true, "recur": true,
	"utc-offset": true, "unknown": true,
}

type inputProperty struct {
	name       string
	parameters map[string][]string
	valueType  string
	values     []any
	pointer    string
}

type inputComponent struct {
	properties []inputProperty
	children   []inputComponent
	tag        string
}

// DecodeEvent validates the JSON envelope, jCal tuple syntax and event profile.
func DecodeEvent(data []byte) (Event, error) {
	value, err := DecodeJSON(data)
	if err != nil {
		return Event{}, err
	}
	return ParseEvent(value, Metadata{}, "")
}

// DecodeJSON reads one JSON value and rejects duplicate keys and invalid Unicode.
func DecodeJSON(data []byte) (any, error) {
	if !utf8.Valid(data) || !validUnicodeEscapes(data) {
		return nil, invalidRequest("", "JSON must contain valid Unicode")
	}

	// Apply encoding/json's nesting limit before walking object keys.
	if !json.Valid(data) {
		return nil, invalidRequest("", "invalid JSON")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	decoded, err := readJSON(decoder, nil)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, invalidRequest("", "expected one JSON value")
	}
	return decoded, nil
}

// ParseEvent validates an event envelope against the supplied calendar metadata.
func ParseEvent(value any, metadata Metadata, pointer string) (Event, error) {
	envelope, ok := value.(map[string]any)
	if !ok {
		return Event{}, invalidRequest(pointer, "expected an event object")
	}
	for _, key := range sortedKeys(envelope) {
		if key != "component" {
			return Event{}, invalidRequest(pointerKey(pointer, key), "unknown event field")
		}
	}
	pointer += "/component"
	component, err := decodeComponent(envelope["component"], "vevent", pointer)
	if err != nil {
		return Event{}, err
	}
	return validateEvent(component, metadata, pointer)
}

func readJSON(decoder *json.Decoder, path []string) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, invalidRequest(jsonPointer(path), "invalid JSON")
	}

	switch token {
	case json.Delim('{'):
		object := make(map[string]any)
		for decoder.More() {
			token, err := decoder.Token()
			key, ok := token.(string)
			if err != nil || !ok {
				return nil, invalidRequest(jsonPointer(path), "invalid JSON object")
			}
			path = append(path, key)
			if _, exists := object[key]; exists {
				return nil, invalidRequest(jsonPointer(path), "duplicate object key")
			}
			value, err := readJSON(decoder, path)
			if err != nil {
				return nil, err
			}
			path = path[:len(path)-1]
			object[key] = value
		}
		if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
			return nil, invalidRequest(jsonPointer(path), "invalid JSON object")
		}
		return object, nil
	case json.Delim('['):
		array := make([]any, 0)
		for decoder.More() {
			value, err := readJSON(decoder, append(path, strconv.Itoa(len(array))))
			if err != nil {
				return nil, err
			}
			array = append(array, value)
		}
		if token, err := decoder.Token(); err != nil || token != json.Delim(']') {
			return nil, invalidRequest(jsonPointer(path), "invalid JSON array")
		}
		return array, nil
	default:
		return token, nil
	}
}

// encoding/json replaces unpaired escaped surrogates with U+FFFD. Reject them
// before decoding so a producer's submitted text is never silently changed.
func validUnicodeEscapes(data []byte) bool {
	for i := 0; i+1 < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		i++
		if data[i] != 'u' {
			continue
		}
		if i+4 >= len(data) {
			return false
		}
		code, err := strconv.ParseUint(string(data[i+1:i+5]), 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if code >= 0xdc00 && code <= 0xdfff {
			return false
		}
		if code >= 0xd800 && code <= 0xdbff {
			if i+6 >= len(data) || data[i+1] != '\\' || data[i+2] != 'u' {
				return false
			}
			low, err := strconv.ParseUint(string(data[i+3:i+7]), 16, 16)
			if err != nil || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return true
}

func decodeComponent(value any, tag, pointer string) (inputComponent, error) {
	tuple, ok := value.([]any)
	if !ok || len(tuple) != 3 {
		return inputComponent{}, invalidRequest(pointer, "expected a three-element component tuple")
	}
	matchesTag := tuple[0] == tag || tag == "observance" && (tuple[0] == "standard" || tuple[0] == "daylight")
	if !matchesTag {
		return inputComponent{}, invalidRequest(pointer+"/0", "expected "+tag)
	}

	properties, ok := tuple[1].([]any)
	if !ok {
		return inputComponent{}, invalidRequest(pointer+"/1", "expected a property array")
	}
	children, ok := tuple[2].([]any)
	if !ok || ((tag == "valarm" || tag == "observance") && len(children) != 0) {
		return inputComponent{}, invalidRequest(pointer+"/2", "invalid component children")
	}

	component := inputComponent{tag: tag}
	if tag == "observance" && tuple[0] == "standard" {
		component.tag = "standard"
	} else if tag == "observance" {
		component.tag = "daylight"
	}
	for i, value := range properties {
		property, err := decodeProperty(value, pointerIndex(pointer+"/1", i))
		if err != nil {
			return inputComponent{}, err
		}
		component.properties = append(component.properties, property)
	}
	for i, value := range children {
		childTag := "valarm"
		if tag == "vtimezone" {
			childTag = "observance"
		}
		alarm, err := decodeComponent(value, childTag, pointerIndex(pointer+"/2", i))
		if err != nil {
			return inputComponent{}, err
		}
		component.children = append(component.children, alarm)
	}
	return component, nil
}

func decodeProperty(value any, pointer string) (inputProperty, error) {
	tuple, ok := value.([]any)
	if !ok || len(tuple) < 4 {
		return inputProperty{}, invalidRequest(pointer, "expected a property tuple with at least one value")
	}
	name, ok := tuple[0].(string)
	if !ok || !tupleName.MatchString(name) {
		return inputProperty{}, invalidRequest(pointer+"/0", "invalid property name")
	}
	parameters, ok := tuple[1].(map[string]any)
	if !ok {
		return inputProperty{}, invalidRequest(pointer+"/1", "expected a parameter object")
	}
	valueType, ok := tuple[2].(string)
	if !ok || !valueTypes[valueType] {
		return inputProperty{}, invalidRequest(pointer+"/2", "invalid jCal value type")
	}

	property := inputProperty{name: name, valueType: valueType, pointer: pointer, values: tuple[3:]}
	if len(parameters) != 0 {
		property.parameters = make(map[string][]string, len(parameters))
	}
	for _, key := range sortedKeys(parameters) {
		child := pointerKey(pointer+"/1", key)
		if !tupleName.MatchString(key) {
			return inputProperty{}, invalidRequest(child, "invalid parameter name")
		}
		values, err := decodeParameter(parameters[key], child)
		if err != nil {
			return inputProperty{}, err
		}
		property.parameters[key] = values
	}
	for i, value := range property.values {
		switch value.(type) {
		case string, json.Number, []any, map[string]any:
		default:
			return inputProperty{}, invalidRequest(pointerIndex(pointer, i+3), "invalid jCal value structure")
		}
	}
	return property, nil
}

func decodeParameter(value any, pointer string) ([]string, error) {
	if scalar, ok := value.(string); ok {
		return []string{scalar}, nil
	}
	array, ok := value.([]any)
	if !ok || len(array) == 0 {
		return nil, invalidRequest(pointer, "expected a parameter string or a nonempty array of strings")
	}

	values := make([]string, len(array))
	for i, item := range array {
		text, ok := item.(string)
		if !ok {
			return nil, invalidRequest(pointerIndex(pointer, i), "expected a parameter string")
		}
		values[i] = text
	}
	return values, nil
}

func pointerIndex(pointer string, index int) string {
	return pointer + "/" + strconv.Itoa(index)
}

func pointerKey(pointer, key string) string {
	return pointer + "/" + pointerEscape.Replace(key)
}

func jsonPointer(path []string) string {
	var pointer strings.Builder
	for _, segment := range path {
		pointer.WriteByte('/')
		pointer.WriteString(pointerEscape.Replace(segment))
	}
	return pointer.String()
}

func invalidRequest(pointer, detail string) error {
	return &InputError{Status: 400, Code: "invalid_request", Pointer: pointer, Detail: detail}
}
