package calendar_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vanphat111-lab/icsd/internal/calendar"
)

type conformanceFixture struct {
	ID          string          `json:"id"`
	OperationID string          `json:"operationId"`
	Metadata    json.RawMessage `json:"calendarMetadata"`
	Baseline    string          `json:"baseline"`
	Request     json.RawMessage `json:"request"`
	Expected    struct {
		ICSLines []string `json:"icsLines"`
		Status   int      `json:"status"`
		Code     string   `json:"code"`
		Pointer  string   `json:"pointer"`
	} `json:"expected"`
}

type conformanceFixtures struct {
	AssumedState struct {
		Clock time.Time `json:"clock"`
	} `json:"assumedState"`
	Accepted   []conformanceFixture `json:"accepted"`
	Rejected   []conformanceFixture `json:"rejected"`
	Equivalent []conformanceFixture `json:"equivalent"`
}

func loadConformanceFixtures(t *testing.T) conformanceFixtures {
	t.Helper()
	data, err := os.ReadFile("testdata/calendar-conformance.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures conformanceFixtures
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	return fixtures
}

func TestConformanceFixtures(t *testing.T) {
	fixtures := loadConformanceFixtures(t)
	version := calendar.EventVersion{CreatedAt: fixtures.AssumedState.Clock, UpdatedAt: fixtures.AssumedState.Clock}
	accepted := make(map[string]conformanceFixture)
	for _, fixture := range fixtures.Accepted {
		accepted[fixture.ID] = fixture
	}
	for _, id := range []string{"all-day", "escaping-and-utf8-fold", "floating"} {
		t.Run(id, func(t *testing.T) {
			fixture, ok := accepted[id]
			if !ok {
				t.Fatal("missing fixture")
			}
			checkFeed(t, fixture.Request, version, fixture.Expected.ICSLines)
		})
	}
	for _, fixture := range fixtures.Equivalent {
		if fixture.ID != "singleton-parameter-and-property-order" {
			continue
		}
		t.Run(fixture.ID, func(t *testing.T) {
			baseline, ok := accepted[fixture.Baseline]
			if !ok {
				t.Fatal("missing baseline fixture")
			}
			checkFeed(t, fixture.Request, version, baseline.Expected.ICSLines)
		})
	}
	for _, fixture := range fixtures.Rejected {
		if fixture.OperationID != "createEvent" {
			continue
		}
		t.Run(fixture.ID, func(t *testing.T) {
			_, err := calendar.DecodeEvent(fixture.Request)
			checkInputError(t, err, fixture.Expected.Status, fixture.Expected.Code, fixture.Expected.Pointer)
		})
	}
}

func TestDecodeRejectsInvalidJSON(t *testing.T) {
	for _, test := range []struct {
		name, input, pointer string
	}{
		{"duplicate object keys", `{"component":null,"comp\u006fnent":null}`, "/component"},
		{"invalid UTF-8", "{\"component\":\"\xff\"}", ""},
		{"unpaired high surrogate", `{"component":"\uD800"}`, ""},
		{"unpaired low surrogate", `{"component":"\uDC00"}`, ""},
		{"trailing value", `{} []`, ""},
		{"unknown envelope field", `{"unexpected":null}`, "/unexpected"},
		{"bad component shape", `{"component":["vevent",[]]}`, "/component"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := calendar.DecodeEvent([]byte(test.input))
			checkInputError(t, err, 400, "invalid_request", test.pointer)
		})
	}
}

func TestEncodeUsesSuppliedVersionAndPreservesUnicode(t *testing.T) {
	event, err := calendar.DecodeEvent([]byte(`{"component":["vevent",[
		["uid",{},"text","test@example.test"],
		["dtstart",{},"date-time","2026-12-10T08:00:00Z"],
		["summary",{},"text","\uD83D\uDE80 \\uD800"]
	],[]]}`))
	if err != nil {
		t.Fatal(err)
	}
	version := calendar.EventVersion{
		CreatedAt: time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC),
		UpdatedAt: time.Date(2026, 12, 9, 16, 0, 1, 0, time.FixedZone("UTC+7", 7*60*60)),
		Sequence:  3,
	}
	ics, err := calendar.EncodeICS(event, version)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"CREATED:20261209T080000Z", "DTSTAMP:20261209T090001Z", "LAST-MODIFIED:20261209T090001Z",
		"SEQUENCE:3", "SUMMARY:🚀 \\\\uD800",
	} {
		if !strings.Contains(string(ics), "\r\n"+line+"\r\n") {
			t.Errorf("missing line %q from %q", line, ics)
		}
	}
}

func checkFeed(t *testing.T, request []byte, version calendar.EventVersion, expected []string) {
	t.Helper()
	event, err := calendar.DecodeEvent(request)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := calendar.EncodeICS(event, version)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(strings.Join(expected, "\r\n") + "\r\n")
	if !bytes.Equal(actual, want) {
		t.Errorf("ICS does not match fixture\ngot:  %q\nwant: %q", actual, want)
	}
}

func checkInputError(t *testing.T, err error, status int, code, pointer string) {
	t.Helper()
	var inputErr *calendar.InputError
	if !errors.As(err, &inputErr) {
		t.Fatalf("expected an input error, got %v", err)
	}
	if inputErr.Status != status || inputErr.Code != code || inputErr.Pointer != pointer {
		t.Errorf("got %+v, want status %d, code %q, pointer %q", *inputErr, status, code, pointer)
	}
}

func TestAlarmRepeatUsesExactJSONIntegers(t *testing.T) {
	const input = `{"component":["vevent",[["uid",{},"text","repeat@example.test"],
		["dtstart",{},"date","2026-12-10"]],[["valarm",
		[["action",{},"text","DISPLAY"],["trigger",{},"duration","-PT5M"],
		["description",{},"text","Reminder"],["duration",{},"duration","PT5M"],
		["repeat",{},"integer",NUMBER]],[]]]]}`
	stamp := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	for _, number := range []string{"2", "2.00", "0.0002e4", "20e-1"} {
		event, err := calendar.DecodeEvent([]byte(strings.Replace(input, "NUMBER", number, 1)))
		if err != nil {
			t.Fatalf("%s: %v", number, err)
		}
		ics, err := calendar.EncodeICS(event, calendar.EventVersion{CreatedAt: stamp, UpdatedAt: stamp})
		if err != nil || !bytes.Contains(ics, []byte("\r\nREPEAT:2\r\n")) {
			t.Errorf("%s: got %q and error %v", number, ics, err)
		}
	}
	for _, number := range []string{"2.00000000000000001", "2147483648", "2e999999999999999999"} {
		_, err := calendar.DecodeEvent([]byte(strings.Replace(input, "NUMBER", number, 1)))
		checkInputError(t, err, 422, "invalid_calendar_data", "/component/2/0/1/4/3")
	}
}

func TestLanguageParameterSyntax(t *testing.T) {
	const input = `{"component":["vevent",[["uid",{},"text","language@example.test"],
		["dtstart",{},"date","2026-12-10"],["summary",{"language":"TAG"},"text","Title"]],[]]}`
	for _, tag := range []string{"vi", "sr-Latn-RS", "en-US-u-ca-gregory", "x-private", "i-default"} {
		if _, err := calendar.DecodeEvent([]byte(strings.Replace(input, "TAG", tag, 1))); err != nil {
			t.Errorf("%s: %v", tag, err)
		}
	}
	for _, tag := range []string{"a", "en--US", "en-u", "x", "Klingon"} {
		_, err := calendar.DecodeEvent([]byte(strings.Replace(input, "TAG", tag, 1)))
		checkInputError(t, err, 422, "invalid_calendar_data", "/component/1/2/1/language")
	}
}
