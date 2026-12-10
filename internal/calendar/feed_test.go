package calendar_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/vanphat111-lab/icsd/internal/calendar"
)

func TestEncodeFeedConformanceFixtures(t *testing.T) {
	fixtures := loadConformanceFixtures(t)
	stamp := fixtures.AssumedState.Clock
	version := calendar.EventVersion{CreatedAt: stamp, UpdatedAt: stamp}
	for _, fixture := range fixtures.Accepted {
		if fixture.OperationID == "createEvent" && len(fixture.Metadata) == 0 {
			continue
		}
		t.Run(fixture.ID, func(t *testing.T) {
			var metadata calendar.Metadata
			if len(fixture.Metadata) > 0 {
				value, err := calendar.DecodeJSON(fixture.Metadata)
				if err != nil {
					t.Fatal(err)
				}
				metadata, err = calendar.ParseMetadata(value, calendar.Metadata{}, "/metadata")
				if err != nil {
					t.Fatal(err)
				}
			}

			requests := []json.RawMessage{fixture.Request}
			if fixture.OperationID == "replaceEvents" {
				var snapshot struct {
					Events []json.RawMessage `json:"events"`
				}
				if err := json.Unmarshal(fixture.Request, &snapshot); err != nil {
					t.Fatal(err)
				}
				requests = snapshot.Events
			}
			events := make([]calendar.Event, 0, len(requests))
			versioned := make([]calendar.VersionedEvent, 0, len(requests))
			for _, request := range requests {
				value, err := calendar.DecodeJSON(request)
				if err != nil {
					t.Fatal(err)
				}
				event, err := calendar.ParseEvent(value, metadata, "")
				if err != nil {
					t.Fatal(err)
				}
				events = append(events, event)
				versioned = append(versioned, calendar.VersionedEvent{Event: event, Version: version})
			}
			if err := calendar.ValidateEventSet(context.Background(), metadata, events); err != nil {
				t.Fatal(err)
			}
			ics, err := calendar.EncodeFeed(metadata, versioned, 0)
			if err != nil {
				t.Fatal(err)
			}
			if want := strings.Join(fixture.Expected.ICSLines, "\r\n") + "\r\n"; string(ics) != want {
				t.Fatalf("ICS does not match fixture\ngot:  %q\nwant: %q", ics, want)
			}
		})
	}
}
