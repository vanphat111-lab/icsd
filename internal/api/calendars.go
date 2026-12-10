package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/vanphat111-lab/icsd/internal/calendar"
)

type calendarWithFeed struct {
	calendarRecord
	FeedURL string `json:"feed_url"`
}

type page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

func (s *Service) listCalendars(ctx context.Context, req *request) (response, error) {
	query, err := parseQuery(req.http, "external_id", "cursor", "limit")
	if err != nil {
		return response{}, err
	}
	if query.Has("external_id") && (!validExternalID(query.Get("external_id")) || query.Has("cursor")) {
		return response{}, fail(http.StatusBadRequest, "invalid_request")
	}
	scope, err := s.readCursor(query, cursor{Producer: req.producer.ID})
	if err != nil {
		return response{}, err
	}
	querySQL := "SELECT " + calendarColumns + " FROM calendars WHERE producer = ? AND id > ?"
	args := []any{req.producer.ID, scope.After}
	if query.Has("external_id") {
		querySQL += " AND external_id = ?"
		args = append(args, query.Get("external_id"))
	}
	querySQL += " ORDER BY id LIMIT ?"
	args = append(args, scope.Limit+1)

	items, err := queryCalendars(ctx, req.tx, querySQL, args...)
	if err != nil {
		return response{}, err
	}
	result := page[calendarRecord]{Items: items}
	if len(items) > scope.Limit {
		result.Items = items[:scope.Limit]
		result.NextCursor, err = s.signCursor(scope, result.Items[len(result.Items)-1].ID)
		if err != nil {
			return response{}, err
		}
	}
	return response{status: http.StatusOK, body: result}, nil
}

func queryCalendars(ctx context.Context, tx *sql.Tx, query string, args ...any) (_ []calendarRecord, err error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	items := make([]calendarRecord, 0)
	for rows.Next() {
		record, err := scanCalendar(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, record)
	}
	return items, rows.Err()
}

func (s *Service) createCalendar(ctx context.Context, req *request) (response, error) {
	input, err := object(req.input, "", "external_id", "metadata")
	if err != nil {
		return response{}, err
	}
	external, ok := input["external_id"].(string)
	if !ok || !validExternalID(external) {
		return response{}, inputIssue(http.StatusBadRequest, "/external_id", "invalid_request", "invalid external ID")
	}
	var existing string
	err = req.tx.QueryRowContext(ctx, "SELECT id FROM calendars WHERE producer = ? AND external_id = ?",
		req.producer.ID, external).Scan(&existing)
	if err == nil {
		return response{}, fail(http.StatusConflict, "external_id_conflict")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return response{}, err
	}
	var metadata calendar.Metadata
	if supplied, exists := input["metadata"]; exists {
		metadata, err = calendar.ParseMetadata(supplied, metadata, "/metadata")
		if err != nil {
			return response{}, err
		}
	}
	data, err := json.Marshal(metadata.Object())
	if err != nil {
		return response{}, err
	}
	feed, err := calendar.EncodeFeed(metadata, nil, s.config.MaxFeedBytes)
	if err != nil {
		return response{}, err
	}
	id, err := newID()
	if err != nil {
		return response{}, err
	}
	feedURL, hash, err := s.token()
	if err != nil {
		return response{}, err
	}
	record := calendarRecord{ID: id, ExternalID: external, Metadata: data, Revision: 1, CreatedAt: req.now, UpdatedAt: req.now}
	if _, err := req.tx.ExecContext(ctx, `INSERT INTO calendars
		(id, producer, external_id, token_hash, revision, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, req.producer.ID, external, hash[:], record.Revision, data, req.now, req.now); err != nil {
		return response{}, err
	}
	if err := writeFeed(ctx, req.tx, id, record.Revision, feed, req.now); err != nil {
		return response{}, err
	}
	return response{
		status: http.StatusCreated, revision: record.Revision, location: managementPrefix + "/" + id,
		body: calendarWithFeed{calendarRecord: record, FeedURL: feedURL},
	}, nil
}

func validExternalID(id string) bool {
	if id == "" || utf8.RuneCountInString(id) > 255 {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func (s *Service) getCalendar(_ context.Context, req *request) (response, error) {
	return response{status: http.StatusOK, body: req.calendar, revision: req.calendar.Revision}, nil
}

func (s *Service) patchCalendar(ctx context.Context, req *request) (response, error) {
	input, err := object(req.input, "", "metadata")
	if err != nil {
		return response{}, err
	}
	patch, ok := input["metadata"].(map[string]any)
	if !ok || len(patch) == 0 {
		return response{}, inputIssue(http.StatusBadRequest, "/metadata", "invalid_request", "metadata patch must not be empty")
	}
	next, err := calendar.ParseMetadata(patch, req.metadata, "/metadata")
	if err != nil {
		return response{}, err
	}
	encoded, err := json.Marshal(next.Object())
	if err != nil {
		return response{}, err
	}
	if !bytes.Equal(req.calendar.Metadata, encoded) {
		records, err := allEvents(ctx, req)
		if err != nil {
			return response{}, err
		}
		if err := next.CheckTimezoneChanges(req.metadata, eventValues(records)); err != nil {
			return response{}, err
		}
		req.calendar.Metadata, req.metadata = encoded, next
		if err := s.publishCalendar(ctx, req, records); err != nil {
			return response{}, err
		}
	}
	return s.getCalendar(ctx, req)
}

func (s *Service) deleteCalendar(ctx context.Context, req *request) (response, error) {
	_, err := req.tx.ExecContext(ctx, "DELETE FROM calendars WHERE id = ? AND producer = ?",
		req.calendar.ID, req.producer.ID)
	return response{status: http.StatusNoContent}, err
}

func (s *Service) rotateToken(ctx context.Context, req *request) (response, error) {
	if err := bumpRevision(req); err != nil {
		return response{}, err
	}
	feedURL, hash, err := s.token()
	if err != nil {
		return response{}, err
	}
	if _, err := req.tx.ExecContext(ctx, `UPDATE calendars SET token_hash = ?, revision = ?, updated_at = ?
		WHERE id = ? AND producer = ?`, hash[:], req.calendar.Revision, req.calendar.UpdatedAt,
		req.calendar.ID, req.producer.ID); err != nil {
		return response{}, err
	}
	if _, err := req.tx.ExecContext(ctx, "UPDATE calendar_feeds SET revision = ? WHERE calendar_id = ?",
		req.calendar.Revision, req.calendar.ID); err != nil {
		return response{}, err
	}
	return response{
		status: http.StatusOK, revision: req.calendar.Revision,
		body: calendarWithFeed{calendarRecord: req.calendar, FeedURL: feedURL},
	}, nil
}

func bumpRevision(req *request) error {
	if req.calendar.Revision == maxRevision {
		return fail(http.StatusConflict, "revision_exhausted")
	}
	req.calendar.Revision++
	if req.now.After(req.calendar.UpdatedAt) {
		req.calendar.UpdatedAt = req.now
	}
	return nil
}

func (s *Service) publishCalendar(ctx context.Context, req *request, records []eventRecord) error {
	if len(records) > s.config.MaxEvents {
		return fail(http.StatusUnprocessableEntity, "resource_limit")
	}
	if err := calendar.ValidateEventSet(ctx, req.metadata, eventValues(records)); err != nil {
		return err
	}
	events := make([]calendar.VersionedEvent, 0, len(records))
	for _, record := range records {
		events = append(events, calendar.VersionedEvent{Event: record.event, Version: record.version})
	}
	feed, err := calendar.EncodeFeed(req.metadata, events, s.config.MaxFeedBytes)
	if err != nil {
		return err
	}
	if err := bumpRevision(req); err != nil {
		return err
	}
	if _, err := req.tx.ExecContext(ctx, "UPDATE calendars SET revision = ?, metadata = ?, updated_at = ? WHERE id = ? AND producer = ?",
		req.calendar.Revision, []byte(req.calendar.Metadata), req.calendar.UpdatedAt, req.calendar.ID, req.producer.ID); err != nil {
		return err
	}
	return writeFeed(ctx, req.tx, req.calendar.ID, req.calendar.Revision, feed, req.now)
}

func object(value any, pointer string, allowed ...string) (map[string]any, error) {
	input, ok := value.(map[string]any)
	if !ok {
		return nil, inputIssue(http.StatusBadRequest, pointer, "invalid_request", "expected an object")
	}
	for name := range input {
		found := false
		for _, key := range allowed {
			found = found || name == key
		}
		if !found {
			return nil, inputIssue(http.StatusBadRequest, pointer+"/"+strings.NewReplacer("~", "~0", "/", "~1").Replace(name), "invalid_request", "unexpected field")
		}
	}
	return input, nil
}
