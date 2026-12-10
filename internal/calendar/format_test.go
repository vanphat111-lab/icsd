package calendar_test

import (
	"bytes"
	"errors"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vanphat111-lab/icsd/internal/calendar"
)

const formatInput = `{"component":["vevent",[
	["uid",{},"text","format@example.test"],
	["dtstart",{},"date","2026-12-10"],
	["dtend",{},"date","2026-12-11"],
	["summary",{"language":"vi"},"text","Lịch thực hành"]
],[]]}`

func FuzzDecodeEvent(f *testing.F) {
	f.Add([]byte(formatInput))
	f.Add([]byte(`{"component":["vevent",[["uid",{},"text","utc@example.test"],
		["dtstart",{},"date-time","2026-12-10T08:00:00Z"],
		["description",{},"text","Dấu phẩy, chấm phẩy; gạch chéo \\ và xuống dòng\n"]],[]]}`))
	f.Add([]byte(`{"component":["vevent",[],[]]}`))
	f.Add([]byte(`{"component":null,"component":null}`))

	version := fixedVersion()
	f.Fuzz(func(t *testing.T, input []byte) {
		event, err := calendar.DecodeEvent(input)
		if err != nil {
			var inputErr *calendar.InputError
			if !errors.As(err, &inputErr) || (inputErr.Status != 400 && inputErr.Status != 422) {
				t.Fatalf("unexpected decode error: %v", err)
			}
			return
		}

		ics, err := calendar.EncodeICS(event, version)
		if err != nil {
			t.Fatal(err)
		}
		body, ok := bytes.CutSuffix(ics, []byte("\r\n"))
		if !ok || !utf8.Valid(body) {
			t.Fatalf("expected UTF-8 ICS ending with CRLF, got %q", ics)
		}
		for _, line := range bytes.Split(body, []byte("\r\n")) {
			if len(line) == 0 || len(line) > 75 || bytes.ContainsAny(line, "\r\n") {
				t.Fatalf("invalid ICS content line: %q", line)
			}
		}
	})
}

func BenchmarkEventFormat(b *testing.B) {
	input := []byte(formatInput)
	version := fixedVersion()
	b.SetBytes(int64(len(input)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		event, err := calendar.DecodeEvent(input)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := calendar.EncodeICS(event, version); err != nil {
			b.Fatal(err)
		}
	}
}

func fixedVersion() calendar.EventVersion {
	stamp := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	return calendar.EventVersion{CreatedAt: stamp, UpdatedAt: stamp}
}
