package calendar

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	dateLayout     = "2006-01-02"
	dateTimeLayout = "2006-01-02T15:04:05"
)

var (
	durationPattern = regexp.MustCompile(`^[+-]?P([0-9]+W|([0-9]+D)?T([0-9]+H([0-9]+M([0-9]+S)?)?|[0-9]+M([0-9]+S)?|[0-9]+S)|[0-9]+D)$`)
	dayDuration     = regexp.MustCompile(`^\+?P[0-9]+[DW]$`)
	// The langtag, private-use and grandfathered forms from BCP 47.
	languageTag = regexp.MustCompile(`(?i)^(?:` +
		`(?:[a-z]{2,3}(?:-[a-z]{3}){0,3}|[a-z]{4,8})` +
		`(?:-[a-z]{4})?(?:-(?:[a-z]{2}|[0-9]{3}))?` +
		`(?:-(?:[a-z0-9]{5,8}|[0-9][a-z0-9]{3}))*` +
		`(?:-[0-9a-wy-z](?:-[a-z0-9]{2,8})+)*(?:-x(?:-[a-z0-9]{1,8})+)?|` +
		`x(?:-[a-z0-9]{1,8})+|` +
		`en-gb-oed|i-(?:ami|bnn|default|enochian|hak|klingon|lux|mingo|navajo|pwn|tao|tay|tsu)|` +
		`sgn-(?:be-fr|be-nl|ch-de)|art-lojban|cel-gaulish|no-(?:bok|nyn)|` +
		`zh-(?:guoyu|hakka|min(?:-nan)?|xiang))$`)
)

type propertyRule struct {
	types      []string
	parameters []string
	repeat     bool
	multiValue bool
}

var textWithLanguage = propertyRule{types: []string{"text"}, parameters: []string{"language", "altrep"}}

var eventRules = map[string]propertyRule{
	"uid":         {types: []string{"text"}},
	"dtstart":     {types: []string{"date-time", "date"}, parameters: []string{"tzid"}},
	"dtend":       {types: []string{"date-time", "date"}, parameters: []string{"tzid"}},
	"duration":    {types: []string{"duration"}},
	"summary":     textWithLanguage,
	"description": textWithLanguage,
	"location":    textWithLanguage,
	"categories":  {types: []string{"text"}, parameters: []string{"language"}, repeat: true, multiValue: true},
	"attendee":    {types: []string{"cal-address"}, parameters: []string{"cn", "language"}, repeat: true},
}

var alarmRules = map[string]propertyRule{
	"action":      {types: []string{"text"}},
	"trigger":     {types: []string{"duration", "date-time"}, parameters: []string{"related"}},
	"description": textWithLanguage,
	"duration":    {types: []string{"duration"}},
	"repeat":      {types: []string{"integer"}},
}

var extensionRule = propertyRule{
	types:  []string{"unknown", "text", "uri", "cal-address", "date", "date-time", "duration"},
	repeat: true,
}

func validateEvent(input inputComponent) (Event, error) {
	const group = "/component/1"
	properties, index, err := validateProperties(input.properties, eventRules)
	if err != nil {
		return Event{}, err
	}

	uid, uidOK := index["uid"]
	start, startOK := index["dtstart"]
	if !uidOK || !startOK {
		return Event{}, invalidCalendar(group, "UID and DTSTART are required")
	}
	if uid.values[0] == "" {
		return Event{}, invalidCalendar(group, "UID must not be empty")
	}

	end, hasEnd := index["dtend"]
	duration, hasDuration := index["duration"]
	if hasEnd && hasDuration {
		return Event{}, invalidCalendar(group, "DTEND and DURATION are mutually exclusive")
	}
	if hasEnd {
		if end.valueType != start.valueType || isUTC(end.values[0]) != isUTC(start.values[0]) {
			return Event{}, invalidCalendar(end.pointer, "DTEND must use the same date or time mode as DTSTART")
		}
		if end.values[0] <= start.values[0] {
			return Event{}, invalidCalendar(end.pointer, "DTEND must be later than DTSTART")
		}
	}
	if hasDuration && (!positiveDuration(duration.values[0]) ||
		(start.valueType == "date" && !dayDuration.MatchString(duration.values[0]))) {
		return Event{}, invalidCalendar(duration.pointer+"/3", "event duration must be positive and DATE durations must use whole days or weeks")
	}

	event := Event{properties: properties}
	for i, child := range input.children {
		alarm, err := validateAlarm(child, pointerIndex("/component/2", i)+"/1", hasEnd || hasDuration)
		if err != nil {
			return Event{}, err
		}
		event.alarms = append(event.alarms, alarm)
	}
	return event, nil
}

func validateAlarm(input inputComponent, group string, hasEnd bool) ([]property, error) {
	for _, property := range input.properties {
		if property.name == "action" && property.valueType == "text" && len(property.values) == 1 {
			if action, ok := property.values[0].(string); ok && !strings.EqualFold(action, "DISPLAY") {
				return nil, unsupportedCalendar(property.pointer, "only DISPLAY alarms are supported")
			}
		}
	}
	properties, index, err := validateProperties(input.properties, alarmRules)
	if err != nil {
		return nil, err
	}
	_, hasAction := index["action"]
	trigger, hasTrigger := index["trigger"]
	_, hasDescription := index["description"]
	if !hasAction || !hasTrigger || !hasDescription {
		return nil, invalidCalendar(group, "DISPLAY alarms require ACTION, TRIGGER and DESCRIPTION")
	}
	if trigger.valueType == "date-time" {
		if !isUTC(trigger.values[0]) || len(trigger.parameters["related"]) > 0 {
			return nil, invalidCalendar(trigger.pointer, "absolute alarm triggers must use UTC without RELATED")
		}
	}
	if related := trigger.parameters["related"]; len(related) == 1 && related[0] == "END" && !hasEnd {
		return nil, invalidCalendar(trigger.pointer+"/1/related", "an end-relative trigger requires DTEND or DURATION")
	}

	duration, hasDuration := index["duration"]
	repeat, hasRepeat := index["repeat"]
	if hasDuration != hasRepeat {
		return nil, invalidCalendar(group, "alarm DURATION and REPEAT must be supplied together")
	}
	if hasDuration && !positiveDuration(duration.values[0]) {
		return nil, invalidCalendar(duration.pointer+"/3", "alarm duration must be positive")
	}
	if hasRepeat && (repeat.values[0] == "0" || strings.HasPrefix(repeat.values[0], "-")) {
		return nil, invalidCalendar(repeat.pointer+"/3", "alarm repeat must be positive")
	}

	for i := range properties {
		if properties[i].name == "action" {
			properties[i].values[0] = "DISPLAY"
		}
	}
	return properties, nil
}

type locatedProperty struct {
	property
	pointer string
}

func validateProperties(inputs []inputProperty, rules map[string]propertyRule) ([]property, map[string]locatedProperty, error) {
	properties := make([]property, 0, len(inputs))
	index := make(map[string]locatedProperty)
	for _, input := range inputs {
		rule, ok := rules[input.name]
		if !ok && isExtension(input.name) {
			rule, ok = extensionRule, true
		}
		if !ok {
			switch input.name {
			case "dtstamp", "created", "last-modified", "sequence":
				return nil, nil, invalidCalendar(input.pointer, "property is managed by the server")
			}
			return nil, nil, unsupportedCalendar(input.pointer, "unsupported property in this component")
		}
		if _, exists := index[input.name]; exists && !rule.repeat {
			return nil, nil, invalidCalendar(input.pointer, "property may only occur once")
		}
		if len(input.values) != 1 && !rule.multiValue {
			return nil, nil, invalidCalendar(input.pointer, "property must contain one value")
		}
		if !slices.Contains(rule.types, input.valueType) {
			if isExtension(input.name) {
				return nil, nil, unsupportedCalendar(input.pointer+"/2", "extension value type is outside the implemented profile")
			}
			return nil, nil, invalidCalendar(input.pointer+"/2", "value type is invalid for this property")
		}

		p, err := validateProperty(input, rule)
		if err != nil {
			return nil, nil, err
		}
		properties = append(properties, p)
		index[p.name] = locatedProperty{property: p, pointer: input.pointer}
	}
	return properties, index, nil
}

func validateProperty(input inputProperty, rule propertyRule) (property, error) {
	p := property{name: input.name, valueType: input.valueType, parameters: input.parameters}
	for _, name := range sortedKeys(p.parameters) {
		values := p.parameters[name]
		pointer := pointerKey(input.pointer+"/1", name)
		if name == "value" {
			return property{}, invalidCalendar(pointer, "jCal supplies VALUE through the tuple value type")
		}
		if !slices.Contains(rule.parameters, name) && !isExtension(name) {
			return property{}, unsupportedCalendar(pointer, "unsupported parameter for this property")
		}
		if !isExtension(name) && len(values) != 1 {
			return property{}, invalidCalendar(pointer, "parameter must contain one value")
		}
		for i, value := range values {
			values[i] = normalizeNewlines(value)
			if !allowedText(values[i], true) {
				return property{}, invalidCalendar(pointer, "parameter contains an invalid control character")
			}
		}
		if err := validateParameter(name, values[0], input.valueType, pointer); err != nil {
			return property{}, err
		}
		if name == "related" {
			values[0] = strings.ToUpper(values[0])
		}
	}

	for i, value := range input.values {
		text, ok := canonicalValue(input.valueType, value)
		if !ok {
			return property{}, invalidCalendar(pointerIndex(input.pointer, i+3), "invalid "+input.valueType+" value")
		}
		p.values = append(p.values, text)
	}
	return p, nil
}

func validateParameter(name, value, valueType, pointer string) error {
	switch name {
	case "language":
		if strings.IndexFunc(value, func(r rune) bool { return r > 0x7f }) >= 0 || !languageTag.MatchString(value) {
			return invalidCalendar(pointer, "invalid language tag")
		}
	case "altrep":
		if !validURI(value) {
			return invalidCalendar(pointer, "ALTREP must be an absolute URI")
		}
	case "tzid":
		if valueType != "date-time" {
			return invalidCalendar(pointer, "TZID requires a local DATE-TIME")
		}
		return invalidCalendar(pointer, "TZID must reference a calendar timezone definition")
	case "related":
		if !strings.EqualFold(value, "START") && !strings.EqualFold(value, "END") {
			return invalidCalendar(pointer, "RELATED must be START or END")
		}
	}
	return nil
}

func canonicalValue(kind string, value any) (string, bool) {
	if kind == "integer" {
		number, ok := value.(json.Number)
		if !ok {
			return "", false
		}
		return canonicalInteger(string(number))
	}
	text, ok := value.(string)
	if !ok {
		return "", false
	}
	switch kind {
	case "text":
		text = normalizeNewlines(text)
		return text, allowedText(text, true)
	case "unknown":
		return text, allowedText(text, false)
	case "uri", "cal-address":
		return text, validURI(text)
	case "date":
		return text, matchesTime(dateLayout, text)
	case "date-time":
		layout := dateTimeLayout
		if isUTC(text) {
			layout += "Z"
		}
		return text, matchesTime(layout, text)
	case "duration":
		return text, durationPattern.MatchString(text)
	default:
		return "", false
	}
}

// JSON permits exponent and fractional notation for integers. Keep decimal
// arithmetic exact so a value near an integer cannot round into a valid value.
func canonicalInteger(text string) (string, bool) {
	mantissa, negative := strings.CutPrefix(text, "-")
	exponentText := ""
	if i := strings.IndexAny(mantissa, "eE"); i >= 0 {
		mantissa, exponentText = mantissa[:i], mantissa[i+1:]
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0", true
	}

	exponent := 0
	if exponentText != "" {
		var err error
		exponent, err = strconv.Atoi(exponentText)
		if err != nil || exponent < -len(mantissa) || exponent-len(fraction) > 10 {
			return "", false
		}
	}

	scale := exponent - len(fraction)
	if scale < 0 {
		trailing := len(digits) - len(strings.TrimRight(digits, "0"))
		if -scale > trailing {
			return "", false
		}
		digits = digits[:len(digits)+scale]
	} else {
		digits += strings.Repeat("0", scale)
	}
	if negative {
		digits = "-" + digits
	}
	_, err := strconv.ParseInt(digits, 10, 32)
	return digits, err == nil
}

func matchesTime(layout, text string) bool {
	value, err := time.Parse(layout, text)
	return err == nil && value.Format(layout) == text
}

func isUTC(text string) bool {
	return strings.HasSuffix(text, "Z")
}

func positiveDuration(text string) bool {
	return !strings.HasPrefix(text, "-") && strings.ContainsAny(text, "123456789")
}

func normalizeNewlines(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

func allowedText(text string, allowNewline bool) bool {
	for _, character := range text {
		if character == '\t' || (allowNewline && character == '\n') {
			continue
		}
		if character < 0x20 || character == 0x7f {
			return false
		}
	}
	return true
}

func validURI(text string) bool {
	const punctuation = "-._~:/?#[]@!$&'()*+,;="
	for i := 0; i < len(text); i++ {
		character := text[i]
		if character == '%' {
			if i+2 >= len(text) {
				return false
			}
			if _, err := strconv.ParseUint(text[i+1:i+3], 16, 8); err != nil {
				return false
			}
			i += 2
			continue
		}
		if (character >= 'a' && character <= 'z') ||
			(character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') ||
			strings.ContainsRune(punctuation, rune(character)) {
			continue
		}
		return false
	}
	parsed, err := url.Parse(text)
	return err == nil && parsed.IsAbs()
}

func isExtension(name string) bool {
	return strings.HasPrefix(name, "x-") && len(name) > 2
}

func invalidCalendar(pointer, detail string) error {
	return &InputError{Status: 422, Code: "invalid_calendar_data", Pointer: pointer, Detail: detail}
}

func unsupportedCalendar(pointer, detail string) error {
	return &InputError{Status: 422, Code: "unsupported_calendar_data", Pointer: pointer, Detail: detail}
}
