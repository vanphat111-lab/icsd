package api

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strconv"

	"github.com/vanphat111-lab/icsd/internal/calendar"
)

type snapshotResult struct {
	Revision   int64 `json:"revision"`
	EventCount int   `json:"event_count"`
}

type batchResult struct {
	Revision int64       `json:"revision"`
	Items    []eventView `json:"items"`
}

func allEvents(ctx context.Context, req *request) ([]eventRecord, error) {
	return queryEvents(ctx, req.tx, req.metadata, "SELECT "+eventColumns+" FROM events WHERE calendar_id = ? ORDER BY id",
		req.calendar.ID)
}

func (s *Service) listEvents(ctx context.Context, req *request) (response, error) {
	query, err := parseQuery(req.http, "cursor", "limit")
	if err != nil {
		return response{}, err
	}
	scope, err := s.readCursor(query, cursor{Producer: req.producer.ID, Calendar: req.calendar.ID, Revision: req.calendar.Revision})
	if err != nil {
		return response{}, err
	}
	records, err := queryEvents(ctx, req.tx, req.metadata, "SELECT "+eventColumns+
		" FROM events WHERE calendar_id = ? AND id > ? ORDER BY id LIMIT ?",
		req.calendar.ID, scope.After, scope.Limit+1)
	if err != nil {
		return response{}, err
	}
	result := page[eventView]{Items: make([]eventView, 0, min(scope.Limit, len(records)))}
	if len(records) > scope.Limit {
		records = records[:scope.Limit]
		result.NextCursor, err = s.signCursor(scope, records[len(records)-1].id)
		if err != nil {
			return response{}, err
		}
	}
	for _, record := range records {
		result.Items = append(result.Items, record.view())
	}
	return response{status: http.StatusOK, revision: req.calendar.Revision, body: result}, nil
}

func (s *Service) getEvent(_ context.Context, req *request) (response, error) {
	return response{status: http.StatusOK, body: req.event.view(), revision: req.calendar.Revision}, nil
}

func (s *Service) createEvent(ctx context.Context, req *request) (response, error) {
	event, err := calendar.ParseEvent(req.input, req.metadata, "")
	if err != nil {
		return response{}, err
	}
	old, err := allEvents(ctx, req)
	if err != nil {
		return response{}, err
	}
	id := event.Identity()
	for _, record := range old {
		if record.event.Identity() == id {
			return response{}, fail(http.StatusConflict, "event_identity_conflict")
		}
	}
	record, err := writeEventRecord(req, event, eventRecord{})
	if err != nil {
		return response{}, err
	}
	next := make([]eventRecord, 0, len(old)+1)
	next = append(next, old...)
	next = append(next, record)
	if err := s.applyEvents(ctx, req, old, next); err != nil {
		return response{}, err
	}
	return response{
		status: http.StatusCreated, revision: req.calendar.Revision, body: record.view(),
		location: managementPrefix + "/" + req.calendar.ID + "/events/" + record.id,
	}, nil
}

func (s *Service) replaceEvent(ctx context.Context, req *request) (response, error) {
	event, err := calendar.ParseEvent(req.input, req.metadata, "")
	if err != nil {
		return response{}, err
	}
	if event.Identity() != req.event.event.Identity() {
		return response{}, inputIssue(http.StatusUnprocessableEntity, event.IdentityPointer(),
			"invalid_calendar_data", "event identity cannot change")
	}
	return s.saveEvent(ctx, req, event)
}

func (s *Service) patchEvent(ctx context.Context, req *request) (response, error) {
	event, err := calendar.PatchEvent(req.event.event, req.metadata, req.input)
	if err != nil {
		return response{}, err
	}
	return s.saveEvent(ctx, req, event)
}

func (s *Service) saveEvent(ctx context.Context, req *request, event calendar.Event) (response, error) {
	nextEvent, err := writeEventRecord(req, event, req.event)
	if err != nil {
		return response{}, err
	}
	if !bytes.Equal(req.event.component, nextEvent.component) {
		old, err := allEvents(ctx, req)
		if err != nil {
			return response{}, err
		}
		next := append([]eventRecord(nil), old...)
		for i, record := range next {
			if record.id == nextEvent.id {
				next[i] = nextEvent
				break
			}
		}
		if err := s.applyEvents(ctx, req, old, next); err != nil {
			return response{}, err
		}
	}
	return response{status: http.StatusOK, body: nextEvent.view(), revision: req.calendar.Revision}, nil
}

func (s *Service) replaceEvents(ctx context.Context, req *request) (response, error) {
	records, err := s.upsert(ctx, req, true)
	if err != nil {
		return response{}, err
	}
	return response{
		status: http.StatusOK, revision: req.calendar.Revision,
		body: snapshotResult{Revision: req.calendar.Revision, EventCount: len(records)},
	}, nil
}

func (s *Service) batchUpsert(ctx context.Context, req *request) (response, error) {
	records, err := s.upsert(ctx, req, false)
	if err != nil {
		return response{}, err
	}
	views := make([]eventView, 0, len(records))
	for _, record := range records {
		views = append(views, record.view())
	}
	return response{
		status: http.StatusOK, revision: req.calendar.Revision,
		body: batchResult{Revision: req.calendar.Revision, Items: views},
	}, nil
}

func (s *Service) upsert(ctx context.Context, req *request, replace bool) ([]eventRecord, error) {
	input, err := object(req.input, "", "events")
	if err != nil {
		return nil, err
	}
	items, ok := input["events"].([]any)
	if !ok || (!replace && len(items) == 0) {
		return nil, inputIssue(http.StatusBadRequest, "/events", "invalid_request", "invalid event array")
	}
	if len(items) > s.config.MaxEvents {
		return nil, fail(http.StatusUnprocessableEntity, "resource_limit")
	}
	old, err := allEvents(ctx, req)
	if err != nil {
		return nil, err
	}
	existing := make(map[calendar.Identity]eventRecord, len(old))
	for _, item := range old {
		existing[item.event.Identity()] = item
	}
	seen := make(map[calendar.Identity]bool, len(items))
	upserted := make([]eventRecord, 0, len(items))
	for i, value := range items {
		event, err := calendar.ParseEvent(value, req.metadata, "/events/"+strconv.Itoa(i))
		if err != nil {
			return nil, err
		}
		id := event.Identity()
		if seen[id] {
			return nil, inputIssue(http.StatusUnprocessableEntity, event.IdentityPointer(),
				"invalid_calendar_data", "duplicate event identity")
		}
		seen[id] = true
		record, err := writeEventRecord(req, event, existing[id])
		if err != nil {
			return nil, err
		}
		upserted = append(upserted, record)
	}
	next := upserted
	if !replace {
		next = append([]eventRecord(nil), upserted...)
		for _, record := range old {
			if !seen[record.event.Identity()] {
				next = append(next, record)
			}
		}
	}
	if err := s.applyEvents(ctx, req, old, next); err != nil {
		return nil, err
	}
	return upserted, nil
}

func (s *Service) clearEvents(ctx context.Context, req *request) (response, error) {
	old, err := allEvents(ctx, req)
	if err != nil {
		return response{}, err
	}
	if err := s.applyEvents(ctx, req, old, nil); err != nil {
		return response{}, err
	}
	return response{status: http.StatusNoContent, revision: req.calendar.Revision}, nil
}

func (s *Service) deleteEvent(ctx context.Context, req *request) (response, error) {
	record := req.event
	id := record.event.Identity()
	old, err := allEvents(ctx, req)
	if err != nil {
		return response{}, err
	}
	next := make([]eventRecord, 0, len(old))
	for _, item := range old {
		if item.id != record.id && (id.Recurrence != "" || item.event.Identity().UID != id.UID) {
			next = append(next, item)
		}
	}
	if err := s.applyEvents(ctx, req, old, next); err != nil {
		return response{}, err
	}
	return response{status: http.StatusNoContent, revision: req.calendar.Revision}, nil
}

func writeEventRecord(req *request, event calendar.Event, existing eventRecord) (eventRecord, error) {
	data, err := json.Marshal(map[string]any{"component": event.Component()})
	if err != nil {
		return eventRecord{}, err
	}
	if existing.id == "" {
		id, err := newID()
		if err != nil {
			return eventRecord{}, err
		}
		return eventRecord{
			id: id, calendarID: req.calendar.ID, event: event, component: data,
			version: calendar.EventVersion{CreatedAt: req.now, UpdatedAt: req.now},
		}, nil
	}
	if !bytes.Equal(existing.component, data) {
		if existing.version.Sequence == math.MaxInt32 {
			return eventRecord{}, fail(http.StatusUnprocessableEntity, "sequence_exhausted")
		}
		existing.version.Sequence++
		if req.now.After(existing.version.UpdatedAt) {
			existing.version.UpdatedAt = req.now
		}
	}
	existing.event, existing.component = event, data
	return existing, nil
}

func (s *Service) applyEvents(ctx context.Context, req *request, old, next []eventRecord) error {
	before := make(map[string]eventRecord, len(old))
	for _, record := range old {
		before[record.id] = record
	}
	changed := make([]eventRecord, 0)
	for _, record := range next {
		previous, found := before[record.id]
		if !found || !bytes.Equal(previous.component, record.component) {
			changed = append(changed, record)
		}
		delete(before, record.id)
	}
	if len(changed) == 0 && len(before) == 0 {
		return nil
	}
	if err := s.publishCalendar(ctx, req, next); err != nil {
		return err
	}
	for id := range before {
		if _, err := req.tx.ExecContext(ctx, "DELETE FROM events WHERE calendar_id = ? AND id = ?", req.calendar.ID, id); err != nil {
			return err
		}
	}
	for _, record := range changed {
		id := record.event.Identity()
		if _, err := req.tx.ExecContext(ctx, `INSERT INTO events
			(id, calendar_id, uid, recurrence, component, sequence, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET component=excluded.component, sequence=excluded.sequence, updated_at=excluded.updated_at`,
			record.id, req.calendar.ID, id.UID, id.Recurrence, record.component, record.version.Sequence,
			record.version.CreatedAt, record.version.UpdatedAt); err != nil {
			return err
		}
	}
	return nil
}
