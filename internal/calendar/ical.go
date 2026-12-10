package calendar

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const icalTimestamp = "20060102T150405Z"

var (
	escapeText      = strings.NewReplacer("\\", "\\\\", ",", "\\,", ";", "\\;", "\n", "\\n")
	escapeParameter = strings.NewReplacer("^", "^^", "\"", "^'", "\n", "^n")
	basicTime       = strings.NewReplacer("-", "", ":", "")
)

// EncodeICS produces a complete iCalendar feed containing one validated event.
// The caller supplies the persisted version fields so reads never change the bytes.
func EncodeICS(event Event, version EventVersion) ([]byte, error) {
	if len(event.properties) == 0 {
		return nil, errors.New("an event from DecodeEvent is required")
	}
	created := version.CreatedAt.UTC()
	updated := version.UpdatedAt.UTC()
	if created.IsZero() || updated.IsZero() || updated.Before(created) ||
		created.Year() < 0 || updated.Year() > 9999 || version.Sequence < 0 {
		return nil, errors.New("invalid event version")
	}

	properties := slices.Clone(event.properties)
	properties = append(properties,
		property{name: "created", values: []string{created.Format(icalTimestamp)}},
		property{name: "dtstamp", values: []string{updated.Format(icalTimestamp)}},
		property{name: "last-modified", values: []string{updated.Format(icalTimestamp)}},
		property{name: "sequence", values: []string{strconv.FormatInt(int64(version.Sequence), 10)}},
	)

	var output strings.Builder
	output.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//icsd//EN\r\nCALSCALE:GREGORIAN\r\nBEGIN:VEVENT\r\n")
	writeProperties(&output, properties)
	for _, alarm := range event.alarms {
		output.WriteString("BEGIN:VALARM\r\n")
		writeProperties(&output, slices.Clone(alarm))
		output.WriteString("END:VALARM\r\n")
	}
	output.WriteString("END:VEVENT\r\nEND:VCALENDAR\r\n")
	return []byte(output.String()), nil
}

func writeProperties(output *strings.Builder, properties []property) {
	slices.SortStableFunc(properties, func(a, b property) int {
		return strings.Compare(a.name, b.name)
	})
	for _, p := range properties {
		writeContentLine(output, propertyLine(p))
	}
}

func propertyLine(p property) string {
	var line strings.Builder
	line.WriteString(strings.ToUpper(p.name))

	parameters := sortedKeys(p.parameters)
	if needsValueParameter(p) {
		parameters = append(parameters, "value")
		slices.Sort(parameters)
	}
	for _, key := range parameters {
		line.WriteByte(';')
		line.WriteString(strings.ToUpper(key))
		line.WriteByte('=')
		if key == "value" {
			line.WriteString(strings.ToUpper(p.valueType))
			continue
		}

		for i, value := range p.parameters[key] {
			if i > 0 {
				line.WriteByte(',')
			}
			value = escapeParameter.Replace(value)
			if strings.ContainsAny(value, ":;,") {
				value = "\"" + value + "\""
			}
			line.WriteString(value)
		}
	}

	line.WriteByte(':')
	for i, value := range p.values {
		if i > 0 {
			line.WriteByte(',')
		}
		switch p.valueType {
		case "text":
			value = escapeText.Replace(value)
		case "date", "date-time":
			value = basicTime.Replace(value)
		}
		line.WriteString(value)
	}
	return line.String()
}

func needsValueParameter(p property) bool {
	if isExtension(p.name) {
		return p.valueType != "unknown"
	}
	return p.valueType == "date" || (p.name == "trigger" && p.valueType == "date-time")
}

func writeContentLine(output *strings.Builder, line string) {
	limit := 75
	for len(line) > limit {
		cut := limit
		for !utf8.RuneStart(line[cut]) {
			cut--
		}
		output.WriteString(line[:cut])
		output.WriteString("\r\n ")
		line = line[cut:]
		limit = 74
	}
	output.WriteString(line)
	output.WriteString("\r\n")
}
