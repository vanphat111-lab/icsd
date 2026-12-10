package calendar

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/teambition/rrule-go"
)

const recurrenceBudget = 200_000

var ruleParts = []string{
	"freq", "until", "count", "interval", "bysecond", "byminute", "byhour", "byday",
	"bymonthday", "byyearday", "byweekno", "bymonth", "bysetpos", "wkst",
}

func recurrenceValue(value any) (string, any, bool) {
	input, ok := value.(map[string]any)
	if !ok {
		return "", nil, false
	}
	rule := make(map[string]any)
	parts := make([]string, 0, len(input))
	for _, key := range ruleParts {
		value, exists := input[key]
		if !exists {
			continue
		}
		wire, canonical, valid := ruleValue(key, value)
		if !valid {
			return "", nil, false
		}
		rule[key] = canonical
		if (key == "interval" && wire == "1") || (key == "wkst" && wire == "MO") {
			continue
		}
		parts = append(parts, strings.ToUpper(key)+"="+wire)
	}
	if len(rule) != len(input) || rule["freq"] == nil || (rule["count"] != nil && rule["until"] != nil) {
		return "", nil, false
	}
	deleteIfDefault(rule, "interval", json.Number("1"))
	deleteIfDefault(rule, "wkst", "MO")

	wire := strings.Join(parts, ";")
	options, err := rrule.StrToROption(wire)
	if err != nil || !validRuleParts(rule, options.Freq) {
		return "", nil, false
	}
	_, err = rrule.NewRRule(*options)
	return wire, rule, err == nil
}

func deleteIfDefault(rule map[string]any, key string, defaultValue any) {
	if rule[key] == defaultValue {
		delete(rule, key)
	}
}

func ruleValue(key string, value any) (string, any, bool) {
	switch key {
	case "freq", "wkst":
		text, ok := value.(string)
		if !ok {
			return "", nil, false
		}
		text = strings.ToUpper(text)
		if key == "wkst" && !validWeekday(text, false) {
			return "", nil, false
		}
		return text, text, true
	case "until":
		text, ok := value.(string)
		return basicTime.Replace(text), text, ok && (matchesTime(dateLayout, text) || isDateTime(text))
	case "count", "interval":
		text, ok := canonicalValue("integer", value)
		return text, json.Number(text), ok && text != "0" && !strings.HasPrefix(text, "-")
	default:
		return ruleArray(key, value)
	}
}

func ruleArray(key string, value any) (string, any, bool) {
	array, ok := value.([]any)
	if !ok {
		array = []any{value}
	}
	if len(array) == 0 || len(array) > 732 {
		return "", nil, false
	}
	canonical := make([]any, 0, len(array))
	parts := make([]string, 0, len(array))
	seen := make(map[string]bool, len(array))
	for _, item := range array {
		if key == "byday" {
			text, ok := item.(string)
			text = strings.ToUpper(text)
			if !ok || !validWeekday(text, true) || seen[text] {
				return "", nil, false
			}
			seen[text] = true
			canonical = append(canonical, text)
			parts = append(parts, text)
			continue
		}
		text, ok := canonicalValue("integer", item)
		if !ok || (key == "bysecond" && text == "60") || seen[text] {
			return "", nil, false
		}
		seen[text] = true
		canonical = append(canonical, json.Number(text))
		parts = append(parts, text)
	}
	return strings.Join(parts, ","), canonical, true
}

func validWeekday(text string, allowOrdinal bool) bool {
	if len(text) < 2 || !slices.Contains([]string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}, text[len(text)-2:]) {
		return false
	}
	if len(text) == 2 {
		return true
	}
	prefix := text[:len(text)-2]
	ordinal, err := strconv.Atoi(prefix)
	return allowOrdinal && len(strings.TrimLeft(prefix, "+-")) <= 2 &&
		err == nil && ordinal != 0 && ordinal >= -53 && ordinal <= 53
}

func validRuleParts(rule map[string]any, freq rrule.Frequency) bool {
	if (freq == rrule.WEEKLY && rule["bymonthday"] != nil) ||
		(freq != rrule.YEARLY && rule["byweekno"] != nil) ||
		((freq == rrule.DAILY || freq == rrule.WEEKLY || freq == rrule.MONTHLY) && rule["byyearday"] != nil) {
		return false
	}
	if days, ok := rule["byday"].([]any); ok {
		for _, day := range days {
			text, ok := day.(string)
			if !ok || (len(text) > 2 && (freq != rrule.MONTHLY && freq != rrule.YEARLY || rule["byweekno"] != nil)) {
				return false
			}
		}
	}
	if rule["bysetpos"] != nil {
		for _, key := range ruleParts[4 : len(ruleParts)-2] {
			if rule[key] != nil {
				return true
			}
		}
		return false
	}
	return true
}

func isDateTime(text string) bool {
	_, ok := canonicalValue("date-time", text)
	return ok
}

func parseWall(value string) (time.Time, error) {
	switch {
	case len(value) == len(dateLayout):
		return time.Parse(dateLayout, value)
	case isUTC(value):
		return time.Parse(dateTimeLayout+"Z", value)
	default:
		return time.Parse(dateTimeLayout, value)
	}
}

func validateRuleStart(rule, start locatedProperty, observance bool) error {
	if len(rule.values) == 0 {
		return nil
	}
	options, err := rrule.StrToROption(rule.values[0])
	if err != nil {
		return invalidCalendar(rule.pointer, "invalid recurrence rule")
	}
	if len(rule.native) == 0 {
		return invalidCalendar(rule.pointer, "invalid recurrence rule data")
	}
	native, ok := rule.native[0].(map[string]any)
	if !ok {
		return invalidCalendar(rule.pointer, "invalid recurrence rule data")
	}
	if until, ok := native["until"].(string); ok {
		switch {
		case observance || start.tzid() != "" || isUTC(start.values[0]):
			if !isUTC(until) {
				return invalidCalendar(rule.pointer, "UNTIL must be UTC")
			}
		case len(until) != len(start.values[0]) || isUTC(until):
			return invalidCalendar(rule.pointer, "UNTIL must match DTSTART's time mode")
		}
	}
	if start.valueType == "date" && (len(options.Byhour)+len(options.Byminute)+len(options.Bysecond) > 0 ||
		options.Freq == rrule.HOURLY || options.Freq == rrule.MINUTELY || options.Freq == rrule.SECONDLY) {
		return invalidCalendar(rule.pointer, "DATE recurrences cannot use sub-day rule parts")
	}
	from, err := parseWall(start.values[0])
	if err != nil {
		return invalidCalendar(start.pointer, "invalid recurrence start")
	}
	if !options.Until.IsZero() && start.tzid() == "" && !observance && options.Until.Before(from) {
		return invalidCalendar(rule.pointer, "UNTIL precedes DTSTART")
	}
	options.Dtstart, options.Until = from, from
	if from.IsZero() {
		return invalidCalendar(rule.pointer, "recurrence start is outside the supported range")
	}
	engine, err := rrule.NewRRule(*options)
	if err != nil {
		return invalidCalendar(rule.pointer, "invalid recurrence rule")
	}
	first, ok := engine.Iterator()()
	if !ok || !first.Equal(from) {
		return invalidCalendar(rule.pointer, "DTSTART does not match RRULE")
	}
	return nil
}

func validateEventRecurrence(event Event, index map[string]locatedProperty) error {
	start := index["dtstart"]
	if err := validateRuleStart(index["rrule"], start, false); err != nil {
		return err
	}
	_, override := index["recurrence-id"]
	periods := make(map[string]string)
	for _, p := range event.properties {
		if p.name != "rrule" && p.name != "rdate" && p.name != "exdate" {
			continue
		}
		at := index[p.name].pointer
		if override {
			return invalidCalendar(at, "recurrence overrides cannot contain recurrence rules or dates")
		}
		if p.name == "rrule" {
			continue
		}
		for _, value := range p.values {
			first := firstPeriodValue(p.valueType, value)
			if !sameTimeMode(p, first, start.property) {
				return invalidCalendar(at, "recurrence date must match DTSTART's time mode")
			}
			if p.valueType == "period" {
				if previous, found := periods[first]; found && previous != value {
					return invalidCalendar(at, "conflicting recurrence periods for the same start")
				}
				periods[first] = value
			}
		}
	}
	return nil
}

func sameTimeMode(value property, first string, start property) bool {
	kind := value.valueType
	if kind == "period" {
		kind = "date-time"
	}
	return kind == start.valueType && value.tzid() == start.tzid() && isUTC(first) == isUTC(start.values[0])
}

// ValidateEventSet validates relationships in the final calendar before publication.
func ValidateEventSet(ctx context.Context, metadata Metadata, events []Event) error {
	work := recurrenceWork{ctx: ctx, remaining: recurrenceBudget}
	masters := make(map[string]Event)
	seen := make(map[Identity]bool)
	for _, event := range events {
		id := event.Identity()
		if seen[id] {
			return invalidCalendar(event.pointer, "duplicate event identity")
		}
		seen[id] = true
		if id.Recurrence == "" {
			masters[id.UID] = event
		}
	}
	for _, event := range events {
		id := event.Identity()
		if id.Recurrence == "" {
			continue
		}
		master, ok := masters[id.UID]
		if !ok {
			return invalidCalendar(event.recurrencePointer, "recurrence override requires a master event")
		}
		if err := validateOverride(metadata, master, event, &work); err != nil {
			return err
		}
	}
	return nil
}

func validateOverride(metadata Metadata, master, event Event, work *recurrenceWork) error {
	original := getProperty(event.properties, "recurrence-id")
	start := getProperty(master.properties, "dtstart")
	at := event.recurrencePointer
	if !sameTimeMode(original, original.values[0], start) {
		return invalidCalendar(at, "RECURRENCE-ID must match the master's DTSTART time mode")
	}
	target := original.values[0]
	if hasRecurrenceDate(master, "exdate", target) {
		return invalidCalendar(at, "RECURRENCE-ID cannot also be excluded")
	}
	if target == start.values[0] || hasRecurrenceDate(master, "rdate", target) {
		return nil
	}
	rule := getProperty(master.properties, "rrule")
	if len(rule.values) > 0 {
		found, err := includesOccurrence(metadata.zones[start.tzid()], start, rule, target, at, work)
		if found || err != nil {
			return err
		}
	}
	return invalidCalendar(at, "RECURRENCE-ID is not in the master's recurrence set")
}

func hasRecurrenceDate(event Event, name, target string) bool {
	for _, property := range event.properties {
		if property.name == name {
			for _, value := range property.values {
				if firstPeriodValue(property.valueType, value) == target {
					return true
				}
			}
		}
	}
	return false
}

func includesOccurrence(z zone, start, rule property, target, at string, work *recurrenceWork) (bool, error) {
	options, err := rrule.StrToROption(rule.values[0])
	if err != nil {
		return false, invalidCalendar(at, "invalid recurrence rule")
	}
	from, err := parseWall(start.values[0])
	if err != nil {
		return false, invalidCalendar(at, "invalid recurrence start")
	}
	to, err := parseWall(target)
	if err != nil {
		return false, invalidCalendar(at, "invalid recurrence target")
	}
	if to.Before(from) {
		return false, nil
	}
	if exceedsSearchBudget(*options, from, to) {
		return false, resourceLimit(at, "recurrence membership exceeds the search limit")
	}

	count, until := options.Count, options.Until
	options.Dtstart, options.Until, options.Count = from, to, 0
	engine, err := rrule.NewRRule(*options)
	if err != nil {
		return false, invalidCalendar(at, "invalid recurrence rule")
	}
	next := engine.Iterator()
	for valid := 0; ; {
		if err := work.consume(at); err != nil {
			return false, err
		}
		instance, ok := next()
		if !ok || instance.After(to) || (count > 0 && valid == count) {
			return false, nil
		}
		offset, exists, err := z.offsetAt(instance, at, work)
		if err != nil {
			return false, err
		}
		if !exists && !instance.Equal(from) {
			continue
		}
		if !until.IsZero() && instance.Add(-time.Duration(offset)*time.Second).After(until) {
			return false, nil
		}
		valid++
		if instance.Equal(to) {
			return true, nil
		}
	}
}

type recurrenceWork struct {
	ctx       context.Context
	remaining int
}

func (w *recurrenceWork) consume(pointer string) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if w.remaining <= 0 {
		return resourceLimit(pointer, "calendar recurrence validation exceeds the work limit")
	}
	w.remaining--
	return nil
}

func exceedsSearchBudget(rule rrule.ROption, from, to time.Time) bool {
	// Approximate the number of periods even when a sparse BY filter matches none.
	units := [...]int64{28 * 86400 * 12, 28 * 86400, 7 * 86400, 86400, 3600, 60, 1}
	periods := (to.Unix() - from.Unix()) / units[rule.Freq]
	return periods/int64(max(1, rule.Interval)) > recurrenceBudget
}

func getProperty(properties []property, name string) property {
	for _, p := range properties {
		if p.name == name {
			return p
		}
	}
	return property{}
}

func resourceLimit(at, detail string) error {
	return &InputError{Status: 422, Code: "resource_limit", Pointer: at, Detail: detail}
}
