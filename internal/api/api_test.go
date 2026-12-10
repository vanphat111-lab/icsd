package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vanphat111-lab/icsd/internal/api"
)

const (
	managementPrefix = "/api/v1/calendars"
	key              = "producer-example-test-key"
	p2               = "other-producer-test-key"
)

type calendarRecord struct {
	ID string `json:"id"`
}

type calendarWithFeed struct {
	calendarRecord
	FeedURL string `json:"feed_url"`
}

type eventView struct {
	ID string `json:"id"`
}

type page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor"`
}

type batchResult struct {
	Revision int64       `json:"revision"`
	Items    []eventView `json:"items"`
}

type snapshotResult struct {
	Revision   int64 `json:"revision"`
	EventCount int   `json:"event_count"`
}

type problem struct {
	Code   string `json:"code"`
	Errors []struct {
		Pointer string `json:"pointer"`
	} `json:"errors"`
}

type harness struct {
	admin http.Handler
	feed  http.Handler
	clock *atomic.Int64
}

func testConfig(clock *atomic.Int64) api.Config {
	hash := func(value string) string {
		digest := sha256.Sum256([]byte(value))
		return hex.EncodeToString(digest[:])
	}
	return api.Config{
		FeedBaseURL: "https://feeds.example.test",
		Producers: []api.Producer{
			{ID: "producer", Enabled: true, Hashes: []string{hash(key)}},
			{ID: "other", Enabled: true, Hashes: []string{hash(p2)}},
			{ID: "disabled", Hashes: []string{hash("disabled-key")}},
		},
		Clock:  func() time.Time { return time.Unix(clock.Load(), 0).UTC() },
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func startHarness(t *testing.T) harness {
	t.Helper()
	var clock atomic.Int64
	clock.Store(time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC).Unix())
	s, err := api.Open(context.Background(), filepath.Join(t.TempDir(), "db.sqlite"), testConfig(&clock))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return harness{admin: s.ManagementHandler(), feed: s.FeedHandler(), clock: &clock}
}

func hit(handler http.Handler, method, path, credential, revision string, body []byte, headers http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, bytes.NewReader(body))
	if headers != nil {
		req.Header = headers.Clone()
	}
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
	}
	if revision != "" {
		req.Header.Set("If-Calendar-Revision", revision)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

func requestAdmin(t *testing.T, h harness, method, path, revision, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if body != "" {
		data = []byte(body)
	}
	w := hit(h.admin, method, path, key, revision, data, nil)
	expectStatus(t, w, status)
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected management cache policy: %v", w.Header())
	}
	return w
}

func expectStatus(t *testing.T, w *httptest.ResponseRecorder, code int) {
	t.Helper()
	if w.Code != code {
		t.Fatalf("HTTP %d, want %d. Body: %s", w.Code, code, w.Body.String())
	}
}

func decodeResponse[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var response T
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("%s: %v", w.Body.String(), err)
	}
	return response
}

func makeCalendar(t *testing.T, h harness, external string, metadata json.RawMessage) calendarWithFeed {
	t.Helper()
	body := map[string]any{"external_id": external}
	if len(metadata) > 0 {
		body["metadata"] = metadata
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := requestAdmin(t, h, http.MethodPost, managementPrefix, "", string(data), http.StatusCreated)
	result := decodeResponse[calendarWithFeed](t, w)
	if result.FeedURL == "" || w.Header().Get("Location") != managementPrefix+"/"+result.ID ||
		w.Header().Get("Calendar-Revision") != "1" {
		t.Fatalf("invalid calendar creation response: %s", w.Body.String())
	}
	return result
}

func feedPath(t *testing.T, raw string) string {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" {
		t.Fatalf("invalid feed URL: %v", raw)
	}
	return parsed.Path
}

const sampleEvent = `{"component":["vevent",[["uid",{},"text","first@example.test"],["dtstart",{},"date","2026-12-10"]],[]]}`

func TestAllHTTPOperations(t *testing.T) {
	h := startHarness(t)
	cal := makeCalendar(t, h, "source-1", nil)
	adminPath := managementPrefix + "/" + cal.ID
	events := adminPath + "/events"
	tokenPath := feedPath(t, cal.FeedURL)

	w := requestAdmin(t, h, http.MethodGet, managementPrefix+"?external_id=source-1", "", "", http.StatusOK)
	if page := decodeResponse[page[calendarRecord]](t, w); len(page.Items) != 1 || strings.Contains(w.Body.String(), "feed_url") {
		t.Fatalf("unexpected page: %s", w.Body.String())
	}
	requestAdmin(t, h, http.MethodGet, adminPath, "", "", http.StatusOK)
	requestAdmin(t, h, http.MethodPatch, adminPath, "1", `{"metadata":{"properties":[["name",{},"text","Course"]]}}`, http.StatusOK)
	expectStatus(t, hit(h.admin, http.MethodGet, adminPath, p2, "", nil, nil), http.StatusNotFound)
	expectStatus(t, hit(h.admin, http.MethodDelete, adminPath, p2, "1", nil, nil), http.StatusNotFound)
	expectStatus(t, hit(h.admin, http.MethodGet, adminPath, "", "", nil, nil), http.StatusUnauthorized)
	expectStatus(t, hit(h.admin, http.MethodGet, adminPath, "disabled-key", "", nil, nil), http.StatusForbidden)
	requestAdmin(t, h, http.MethodPost, events, "", sampleEvent, http.StatusPreconditionRequired)
	requestAdmin(t, h, http.MethodPost, events, "1", sampleEvent, http.StatusPreconditionFailed)
	w = requestAdmin(t, h, http.MethodPost, events, "2", sampleEvent, http.StatusCreated)
	first := decodeResponse[eventView](t, w)
	item := events + "/" + first.ID
	if w.Header().Get("Location") != item {
		t.Fatalf("invalid event location: %v", w.Header())
	}
	requestAdmin(t, h, http.MethodGet, item, "", "", http.StatusOK)
	w = requestAdmin(t, h, http.MethodPut, item, "3", sampleEvent, http.StatusOK)
	if w.Header().Get("Calendar-Revision") != "3" {
		t.Fatal("no-op PUT changed the revision")
	}
	requestAdmin(t, h, http.MethodPatch, item, "3",
		`{"properties":{"summary":[["summary",{},"text","Updated"]]}}`, http.StatusOK)
	otherEvent := strings.Replace(sampleEvent, "first@", "second@", 1)
	w = requestAdmin(t, h, http.MethodPost, events+":batch", "4", `{"events":[`+sampleEvent+","+otherEvent+"]}", http.StatusOK)
	batch := decodeResponse[batchResult](t, w)
	if len(batch.Items) != 2 || batch.Items[0].ID != first.ID || batch.Revision != 5 {
		t.Fatalf("unexpected batch: %s", w.Body.String())
	}
	w = requestAdmin(t, h, http.MethodGet, events+"?limit=1", "", "", http.StatusOK)
	results := decodeResponse[page[eventView]](t, w)
	if len(results.Items) != 1 || results.NextCursor == "" {
		t.Fatalf("expected continuation: %s", w.Body.String())
	}
	more := events + "?limit=1&cursor=" + url.QueryEscape(results.NextCursor)
	w = requestAdmin(t, h, http.MethodGet, more, "", "", http.StatusOK)
	if second := decodeResponse[page[eventView]](t, w); len(second.Items) != 1 || second.Items[0].ID == results.Items[0].ID {
		t.Fatalf("invalid continuation: %s", w.Body.String())
	}

	feed := hit(h.feed, http.MethodGet, tokenPath, "", "", nil, nil)
	expectStatus(t, feed, http.StatusOK)
	etag := feed.Header().Get("ETag")
	if etag == "" || feed.Header().Get("Last-Modified") != "" || strings.Count(feed.Body.String(), "BEGIN:VEVENT") != 2 {
		t.Fatalf("invalid feed response: %v", feed.Header())
	}
	head := hit(h.feed, http.MethodHead, tokenPath, "", "", nil, nil)
	expectStatus(t, head, http.StatusOK)
	if head.Body.Len() != 0 || head.Header().Get("ETag") != etag || head.Header().Get("Content-Length") == "" {
		t.Fatalf("invalid HEAD: %v %s", head.Header(), head.Body)
	}
	conditional := http.Header{"If-None-Match": {`"other,tag", W/` + etag}}
	expectStatus(t, hit(h.feed, http.MethodGet, tokenPath, "", "", nil, conditional), http.StatusNotModified)
	expectStatus(t, hit(h.feed, http.MethodGet, tokenPath, "", "", nil, http.Header{"If-Match": {"W/" + etag}}), http.StatusPreconditionFailed)

	h.clock.Add(5)
	w = requestAdmin(t, h, http.MethodPut, events, "5", `{"events":[`+sampleEvent+"]}", http.StatusOK)
	if got := decodeResponse[snapshotResult](t, w); got.Revision != 6 || got.EventCount != 1 {
		t.Fatalf("invalid snapshot result: %s", w.Body.String())
	}
	requestAdmin(t, h, http.MethodGet, more, "", "", http.StatusConflict)
	w = requestAdmin(t, h, http.MethodGet, item, "", "", http.StatusOK)
	if got := decodeResponse[eventView](t, w); got.ID != first.ID {
		t.Fatal("snapshot changed the event ID")
	}
	w = requestAdmin(t, h, http.MethodPut, events, "6", `{"events":[{"component":["vevent",[],[]]}]}`, http.StatusUnprocessableEntity)
	if got := decodeResponse[problem](t, w); got.Code != "invalid_calendar_data" {
		t.Fatalf("unexpected problem: %+v", got)
	}
	current := hit(h.feed, http.MethodGet, tokenPath, "", "", nil, nil)
	expectStatus(t, current, http.StatusOK)
	if current.Header().Get("Last-Modified") == "" || strings.Count(current.Body.String(), "BEGIN:VEVENT") != 1 {
		t.Fatalf("failed snapshot changed the feed: %v %s", current.Header(), current.Body)
	}
	ims := http.Header{"If-Modified-Since": {current.Header().Get("Last-Modified")}}
	expectStatus(t, hit(h.feed, http.MethodGet, tokenPath, "", "", nil, ims), http.StatusNotModified)
	ims.Set("If-None-Match", `"unmatched"`)
	expectStatus(t, hit(h.feed, http.MethodGet, tokenPath, "", "", nil, ims), http.StatusOK)

	w = requestAdmin(t, h, http.MethodPost, adminPath+"/rotate-token", "6", "", http.StatusOK)
	rotated := decodeResponse[calendarWithFeed](t, w)
	expectStatus(t, hit(h.feed, http.MethodGet, tokenPath, "", "", nil, conditional), http.StatusNotFound)
	tokenPath = feedPath(t, rotated.FeedURL)
	feed = hit(h.feed, http.MethodGet, tokenPath, "", "", nil, nil)
	if feed.Code != http.StatusOK || feed.Header().Get("ETag") != current.Header().Get("ETag") {
		t.Fatal("rotation changed the feed representation")
	}

	requestAdmin(t, h, http.MethodDelete, item, "7", "", http.StatusNoContent)
	requestAdmin(t, h, http.MethodPost, events, "8", sampleEvent, http.StatusCreated)
	w = requestAdmin(t, h, http.MethodDelete, events, "9", "", http.StatusNoContent)
	if w.Header().Get("Calendar-Revision") != "10" {
		t.Fatal("clear did not advance the revision")
	}
	feed = hit(h.feed, http.MethodGet, tokenPath, "", "", nil, nil)
	if feed.Code != http.StatusOK || strings.Contains(feed.Body.String(), "BEGIN:VEVENT") || !strings.Contains(feed.Body.String(), "TZID:icsd-empty") {
		t.Fatalf("expected an empty feed, got %s", feed.Body.String())
	}
	requestAdmin(t, h, http.MethodDelete, adminPath, "10", "", http.StatusNoContent)
	expectStatus(t, hit(h.feed, http.MethodHead, tokenPath, "", "", nil, conditional), http.StatusNotFound)
	requestAdmin(t, h, http.MethodPut, events, "10", `{"events":[]}`, http.StatusNotFound)
	recreated := makeCalendar(t, h, "source-1", nil)
	if recreated.ID == cal.ID || recreated.FeedURL == rotated.FeedURL {
		t.Fatal("recreated calendar reused a resource identifier")
	}
}

type httpFixture struct {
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

type httpFixtures struct {
	AssumedState struct {
		Clock time.Time `json:"clock"`
	} `json:"assumedState"`
	Accepted   []httpFixture `json:"accepted"`
	Rejected   []httpFixture `json:"rejected"`
	Equivalent []httpFixture `json:"equivalent"`
}

func loadHTTPFixtures(t *testing.T) httpFixtures {
	t.Helper()
	data, err := os.ReadFile("../calendar/testdata/calendar-conformance.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures httpFixtures
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	return fixtures
}

func TestConformanceOverHTTP(t *testing.T) {
	fixtures := loadHTTPFixtures(t)
	h := startHarness(t)
	h.clock.Store(fixtures.AssumedState.Clock.Unix())
	baselines := make(map[string]httpFixture, len(fixtures.Accepted))
	for _, fixture := range fixtures.Accepted {
		baselines[fixture.ID] = fixture
		t.Run(fixture.ID, func(t *testing.T) {
			record := makeCalendar(t, h, fixture.ID, fixture.Metadata)
			events := managementPrefix + "/" + record.ID + "/events"
			method := http.MethodPost
			if fixture.OperationID == "replaceEvents" {
				method = http.MethodPut
			}
			requestAdmin(t, h, method, events, "1", string(fixture.Request), fixture.Expected.Status)
			w := hit(h.feed, http.MethodGet, feedPath(t, record.FeedURL), "", "", nil, nil)
			expectStatus(t, w, http.StatusOK)
			want := strings.Join(fixture.Expected.ICSLines, "\r\n") + "\r\n"
			if w.Body.String() != want {
				t.Fatalf("ICS differs from fixture\ngot: %q\nwant: %q", w.Body.String(), want)
			}
		})
	}
	for _, fixture := range fixtures.Equivalent {
		t.Run(fixture.ID, func(t *testing.T) {
			baseline := baselines[fixture.Baseline]
			record := makeCalendar(t, h, fixture.ID, baseline.Metadata)
			path := managementPrefix + "/" + record.ID + "/events"
			method := http.MethodPost
			if baseline.OperationID == "replaceEvents" {
				method = http.MethodPut
			}
			w := requestAdmin(t, h, method, path, "1", string(baseline.Request), baseline.Expected.Status)
			revision := w.Header().Get("Calendar-Revision")
			if method == http.MethodPost {
				path += "/" + decodeResponse[eventView](t, w).ID
			}
			w = requestAdmin(t, h, http.MethodPut, path, revision, string(fixture.Request), http.StatusOK)
			if w.Header().Get("Calendar-Revision") != revision {
				t.Fatal("equivalent data changed the revision")
			}
		})
	}
	for _, fixture := range fixtures.Rejected {
		t.Run(fixture.ID, func(t *testing.T) {
			record := makeCalendar(t, h, fixture.ID, fixture.Metadata)
			events := managementPrefix + "/" + record.ID + "/events"
			method, revision := http.MethodPost, "1"
			switch fixture.OperationID {
			case "replaceEvents":
				method = http.MethodPut
			case "patchEvent":
				w := requestAdmin(t, h, http.MethodPost, events, revision, sampleEvent, http.StatusCreated)
				events += "/" + decodeResponse[eventView](t, w).ID
				method, revision = http.MethodPatch, w.Header().Get("Calendar-Revision")
			}
			w := requestAdmin(t, h, method, events, revision, string(fixture.Request), fixture.Expected.Status)
			p := decodeResponse[problem](t, w)
			if p.Code != fixture.Expected.Code || len(p.Errors) != 1 || p.Errors[0].Pointer != fixture.Expected.Pointer {
				t.Fatalf("problem does not match fixture: %s", w.Body.String())
			}
		})
	}
}

func TestPersistenceAndConcurrentSnapshot(t *testing.T) {
	var clock atomic.Int64
	clock.Store(time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC).Unix())
	path := filepath.Join(t.TempDir(), "persistent.db")
	config := testConfig(&clock)
	first, err := api.Open(context.Background(), path, config)
	if err != nil {
		t.Fatal(err)
	}
	h := harness{admin: first.ManagementHandler(), feed: first.FeedHandler()}
	record := makeCalendar(t, h, "persisted", nil)
	events := managementPrefix + "/" + record.ID + "/events"

	results := make(chan int, 2)
	for range 2 {
		go func() {
			w := hit(h.admin, http.MethodPut, events, key, "1", []byte(`{"events":[`+sampleEvent+`]}`), nil)
			results <- w.Code
		}()
	}
	a, b := <-results, <-results
	if min(a, b) != http.StatusOK || max(a, b) != http.StatusPreconditionFailed {
		t.Fatalf("unexpected concurrent snapshot statuses: %d, %d", a, b)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := api.Open(context.Background(), path, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	w := hit(reopened.FeedHandler(), http.MethodGet, feedPath(t, record.FeedURL), "", "", nil, nil)
	expectStatus(t, w, http.StatusOK)
	if !strings.Contains(w.Body.String(), "UID:first@example.test") {
		t.Fatal("feed or persistence state was lost after restart")
	}
}

func TestSnapshotValidatesRecurrenceAcrossDST(t *testing.T) {
	h := startHarness(t)
	fixtures := loadHTTPFixtures(t)
	for _, fixture := range fixtures.Accepted {
		if fixture.ID != "rrule-count-skips-dst-gap" {
			continue
		}
		var snapshot struct {
			Events []json.RawMessage
		}
		if err := json.Unmarshal(fixture.Request, &snapshot); err != nil {
			t.Fatal(err)
		}
		cal := makeCalendar(t, h, fixture.ID, fixture.Metadata)
		events := managementPrefix + "/" + cal.ID + "/events"
		const moved = `{"component":["vevent",[
			["uid",{},"text","weekly@example.test"],
			["recurrence-id",{"tzid":"America/New_York"},"date-time","2026-03-29T02:30:00"],
			["dtstart",{"tzid":"America/New_York"},"date-time","2026-03-29T04:00:00"]
		],[]]}`
		body := `{"events":[` + string(snapshot.Events[0]) + "," + moved + "]}"
		w := requestAdmin(t, h, http.MethodPut, events, "1", body, http.StatusOK)
		impossible := strings.ReplaceAll(moved, "2026-03-29", "2026-03-08")
		requestAdmin(t, h, http.MethodPut, events, w.Header().Get("Calendar-Revision"),
			`{"events":[`+string(snapshot.Events[0])+","+impossible+"]}", http.StatusUnprocessableEntity)
		return
	}
	t.Fatal("missing DST recurrence fixture")
}
