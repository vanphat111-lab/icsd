package calendar

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	escapeText      = strings.NewReplacer("\\", "\\\\", ",", "\\,", ";", "\\;", "\n", "\\n")
	escapeParameter = strings.NewReplacer("^", "^^", "\"", "^'", "\n", "^n")
	basicTime       = strings.NewReplacer("-", "", ":", "")
)

const emptyZone = "BEGIN:VTIMEZONE\r\nTZID:icsd-empty\r\nBEGIN:STANDARD\r\nDTSTART:19700101T000000\r\nTZOFFSETFROM:+0000\r\nTZOFFSETTO:+0000\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n"

// VersionedEvent ties event content to its persisted version.
type VersionedEvent struct {
	Event   Event
	Version EventVersion
}

// EncodeICS produces a complete iCalendar feed containing one validated event.
func EncodeICS(event Event, version EventVersion) ([]byte, error) {
	return EncodeFeed(Metadata{}, []VersionedEvent{{Event: event, Version: version}}, 0)
}

// EncodeFeed serializes a calendar at one committed revision.
func EncodeFeed(metadata Metadata, events []VersionedEvent, maxBytes int) ([]byte, error) {
	events = slices.Clone(events)
	slices.SortFunc(events, func(a, b VersionedEvent) int {
		left, right := a.Event.Identity(), b.Event.Identity()
		return cmp.Or(cmp.Compare(left.UID, right.UID), cmp.Compare(left.Recurrence, right.Recurrence))
	})

	var output strings.Builder
	output.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//icsd//EN\r\nCALSCALE:GREGORIAN\r\n")
	writeProperties(&output, metadata.properties)
	for _, id := range sortedKeys(metadata.zones) {
		z := metadata.zones[id]
		output.WriteString("BEGIN:VTIMEZONE\r\n")
		writeProperties(&output, z.properties)
		for _, child := range z.observances {
			writeComponent(&output, strings.ToUpper(child.tag), child.properties)
		}
		output.WriteString("END:VTIMEZONE\r\n")
		if maxBytes > 0 && output.Len() > maxBytes {
			return nil, resourceLimit("", "generated feed exceeds the byte limit")
		}
	}
	for _, entry := range events {
		if err := writeEvent(&output, entry); err != nil {
			return nil, err
		}
		if maxBytes > 0 && output.Len() > maxBytes {
			return nil, resourceLimit("", "generated feed exceeds the byte limit")
		}
	}
	if len(events) == 0 && len(metadata.zones) == 0 {
		output.WriteString(emptyZone)
	}
	output.WriteString("END:VCALENDAR\r\n")
	if maxBytes > 0 && output.Len() > maxBytes {
		return nil, resourceLimit("", "generated feed exceeds the byte limit")
	}
	return []byte(output.String()), nil
}

func writeEvent(output *strings.Builder, entry VersionedEvent) error {
	if len(entry.Event.properties) == 0 {
		return errors.New("a validated event is required")
	}
	version := entry.Version
	created, updated := version.CreatedAt.UTC(), version.UpdatedAt.UTC()
	if created.IsZero() || updated.IsZero() || updated.Before(created) ||
		created.Year() < 0 || updated.Year() > 9999 || version.Sequence < 0 {
		return errors.New("invalid event version")
	}

	output.WriteString("BEGIN:VEVENT\r\n")
	writeProperties(output, withVersion(entry.Event, version))
	for _, alarm := range entry.Event.alarms {
		writeComponent(output, "VALARM", alarm)
	}
	output.WriteString("END:VEVENT\r\n")
	return nil
}

func withVersion(event Event, version EventVersion) []property {
	return append(slices.Clone(event.properties),
		versionDate("created", version.CreatedAt),
		versionDate("dtstamp", version.UpdatedAt),
		versionDate("last-modified", version.UpdatedAt),
		property{name: "sequence", valueType: "integer", values: []string{strconv.FormatInt(int64(version.Sequence), 10)}},
	)
}

func versionDate(name string, stamp time.Time) property {
	return property{name: name, valueType: "date-time", values: []string{stamp.UTC().Format(dateTimeLayout + "Z")}}
}

func writeComponent(output *strings.Builder, name string, properties []property) {
	writeContentLine(output, "BEGIN:"+name)
	writeProperties(output, properties)
	writeContentLine(output, "END:"+name)
}

func orderedProperties(properties []property) []property {
	properties = slices.Clone(properties)
	slices.SortStableFunc(properties, func(a, b property) int {
		return strings.Compare(a.name, b.name)
	})
	return properties
}

func writeProperties(output *strings.Builder, properties []property) {
	for _, p := range orderedProperties(properties) {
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
		case "period":
			value = renderPeriod(value)
		case "utc-offset":
			value = strings.ReplaceAll(value, ":", "")
		}
		line.WriteString(value)
	}
	return line.String()
}

func needsValueParameter(p property) bool {
	if isExtension(p.name) {
		return p.valueType != "unknown"
	}
	return p.valueType == "date" || p.valueType == "period" || p.name == "source" ||
		p.name == "conference" || p.name == "refresh-interval" || (p.name == "trigger" && p.valueType == "date-time")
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
