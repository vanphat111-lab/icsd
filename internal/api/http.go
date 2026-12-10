package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vanphat111-lab/icsd/internal/calendar"
)

const (
	managementPrefix = "/api/v1/calendars"
	maxRevision      = 9007199254740991
)

var (
	bearerToken = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
	resourceID  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
)

type response struct {
	status   int
	body     any
	revision int64
	location string
}

type request struct {
	input    any
	http     *http.Request
	tx       *sql.Tx
	producer Producer
	calendar calendarRecord
	metadata calendar.Metadata
	event    eventRecord
	now      time.Time
}

type operation func(context.Context, *request) (response, error)

type route struct {
	pattern   string
	operation operation
	input     bool
	mutation  bool
}

// ManagementHandler registers the authenticated management operations.
func (s *Service) ManagementHandler() http.Handler {
	mux := http.NewServeMux()
	routes := []route{
		{pattern: "GET " + managementPrefix, operation: s.listCalendars},
		{pattern: "POST " + managementPrefix, operation: s.createCalendar, input: true},
		{pattern: "GET " + managementPrefix + "/{id}", operation: s.getCalendar},
		{pattern: "PATCH " + managementPrefix + "/{id}", operation: s.patchCalendar, input: true, mutation: true},
		{pattern: "DELETE " + managementPrefix + "/{id}", operation: s.deleteCalendar, mutation: true},
		{pattern: "POST " + managementPrefix + "/{id}/rotate-token", operation: s.rotateToken, mutation: true},
		{pattern: "GET " + managementPrefix + "/{id}/events", operation: s.listEvents},
		{pattern: "POST " + managementPrefix + "/{id}/events", operation: s.createEvent, input: true, mutation: true},
		{pattern: "PUT " + managementPrefix + "/{id}/events", operation: s.replaceEvents, input: true, mutation: true},
		{pattern: "DELETE " + managementPrefix + "/{id}/events", operation: s.clearEvents, mutation: true},
		{pattern: "GET " + managementPrefix + "/{id}/events/{event_id}", operation: s.getEvent},
		{pattern: "PUT " + managementPrefix + "/{id}/events/{event_id}", operation: s.replaceEvent, input: true, mutation: true},
		{pattern: "PATCH " + managementPrefix + "/{id}/events/{event_id}", operation: s.patchEvent, input: true, mutation: true},
		{pattern: "DELETE " + managementPrefix + "/{id}/events/{event_id}", operation: s.deleteEvent, mutation: true},
		{pattern: "POST " + managementPrefix + "/{id}/events:batch", operation: s.batchUpsert, input: true, mutation: true},
	}
	for _, route := range routes {
		mux.HandleFunc(route.pattern, s.handleManagement(route))
	}
	return mux
}

func (s *Service) handleManagement(route route) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		requestID := attachRequestID(w)
		w.Header().Set("Cache-Control", "no-store")
		var producer Producer
		var err error
		if s.adminLimit.allow(s.clientIP(r), s.config.Clock()) {
			producer, err = s.authenticate(r)
		} else {
			err = fail(http.StatusTooManyRequests, "rate_limited")
		}
		status := 0
		if err == nil {
			var result response
			result, err = s.runManagement(w, r, route, producer)
			if err == nil {
				status = s.writeResponse(w, r, result)
			}
		}
		var code string
		if err != nil {
			status, code = s.writeProblem(w, r, err)
		}
		s.log(r, requestID, route.pattern, producer.ID, r.PathValue("id"), status, code, started)
	}
}

func (s *Service) runManagement(w http.ResponseWriter, r *http.Request, route route, producer Producer) (response, error) {
	now := s.config.Clock().UTC()
	select {
	case s.adminSlots <- struct{}{}:
		defer func() { <-s.adminSlots }()
	default:
		return response{}, fail(http.StatusServiceUnavailable, "service_unavailable")
	}

	req := &request{http: r, producer: producer, now: now}
	if route.input {
		var err error
		req.input, err = s.readBody(w, r)
		if err != nil {
			return response{}, err
		}
	}

	ctx := r.Context()
	return s.withTransaction(ctx, req, route)
}

func (s *Service) withTransaction(ctx context.Context, req *request, route route) (result response, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return response{}, err
	}
	defer rollback(tx, &err)
	req.tx = tx

	if err := loadResources(ctx, req); err != nil {
		return response{}, err
	}
	if route.mutation {
		if err := checkRevision(req.http, req.calendar.Revision); err != nil {
			return response{}, err
		}
	}
	result, err = route.operation(ctx, req)
	if err != nil {
		return response{}, err
	}
	if err := tx.Commit(); err != nil {
		return response{}, err
	}
	return result, nil
}

func loadResources(ctx context.Context, req *request) error {
	id := req.http.PathValue("id")
	if id == "" {
		return nil
	}
	if !resourceID.MatchString(id) {
		return fail(http.StatusBadRequest, "invalid_request")
	}
	record, err := scanCalendar(req.tx.QueryRowContext(ctx,
		"SELECT "+calendarColumns+" FROM calendars WHERE id = ? AND producer = ?", id, req.producer.ID))
	if err != nil {
		return err
	}
	req.calendar = record
	req.metadata, err = parseStoredMetadata(record.Metadata)
	if err != nil {
		return err
	}
	eventID := req.http.PathValue("event_id")
	if eventID == "" {
		return nil
	}
	if !resourceID.MatchString(eventID) {
		return fail(http.StatusBadRequest, "invalid_request")
	}
	req.event, err = scanEvent(req.tx.QueryRowContext(ctx,
		"SELECT "+eventColumns+" FROM events WHERE calendar_id = ? AND id = ?", id, eventID), req.metadata)
	return err
}

func checkRevision(r *http.Request, actual int64) error {
	values := r.Header.Values("If-Calendar-Revision")
	if len(values) == 0 {
		return fail(http.StatusPreconditionRequired, "revision_required")
	}
	value, err := strconv.ParseInt(values[0], 10, 64)
	if len(values) != 1 || err != nil || value < 1 || value > maxRevision || strconv.FormatInt(value, 10) != values[0] {
		return fail(http.StatusBadRequest, "invalid_revision")
	}
	if actual != value {
		return fail(http.StatusPreconditionFailed, "revision_mismatch")
	}
	return nil
}

func (s *Service) readBody(w http.ResponseWriter, r *http.Request) (any, error) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return nil, fail(http.StatusUnsupportedMediaType, "unsupported_media_type")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.config.MaxRequestBytes))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			return nil, fail(http.StatusRequestEntityTooLarge, "request_too_large")
		}
		return nil, fail(http.StatusBadRequest, "invalid_request")
	}
	return calendar.DecodeJSON(body)
}

type issue struct {
	pointer string
	detail  string
	code    string
	status  int
}

func (p *issue) Error() string {
	if p.detail != "" {
		return p.detail
	}
	return p.code
}

func fail(status int, code string) error { return &issue{status: status, code: code} }

func inputIssue(status int, pointer, code, detail string) error {
	return &issue{status: status, code: code, pointer: pointer, detail: detail}
}

type problem struct {
	Type   string           `json:"type"`
	Title  string           `json:"title"`
	Status int              `json:"status"`
	Code   string           `json:"code"`
	Detail string           `json:"detail,omitempty"`
	Errors []problemPointer `json:"errors,omitempty"`
}

type problemPointer struct {
	Pointer string `json:"pointer"`
	Code    string `json:"code"`
}

func identifyProblem(err error) problem {
	var p *issue
	var input *calendar.InputError
	var out problem
	switch {
	case errors.Is(err, errStoredData):
		out.Status, out.Code = http.StatusInternalServerError, "internal_error"
	case errors.As(err, &p):
		out.Status, out.Code, out.Detail = p.status, p.code, p.detail
		if p.pointer != "" {
			out.Errors = []problemPointer{{Pointer: p.pointer, Code: p.code}}
		}
	case errors.As(err, &input):
		out.Status, out.Code, out.Detail = input.Status, input.Code, input.Detail
		if input.Pointer != "" {
			out.Errors = []problemPointer{{Pointer: input.Pointer, Code: input.Code}}
		}
	case errors.Is(err, sql.ErrNoRows):
		out.Status, out.Code = http.StatusNotFound, "not_found"
	case databaseBusy(err), errors.Is(err, context.DeadlineExceeded):
		out.Status, out.Code = http.StatusServiceUnavailable, "service_unavailable"
	default:
		out.Status, out.Code = http.StatusInternalServerError, "internal_error"
	}
	out.Type, out.Title = "urn:icsd:problem:"+out.Code, http.StatusText(out.Status)
	if out.Title == "" {
		out.Title = "Request Failed"
	}
	return out
}

func (s *Service) writeProblem(w http.ResponseWriter, r *http.Request, err error) (int, string) {
	result := identifyProblem(err)
	switch result.Status {
	case http.StatusUnauthorized:
		w.Header().Set("WWW-Authenticate", `Bearer realm="icsd"`)
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		w.Header().Set("Retry-After", "1")
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(result.Status)
	if err := json.NewEncoder(w).Encode(result); err != nil {
		s.config.Logger.DebugContext(r.Context(), "problem response write failed")
	}
	return result.Status, result.Code
}

func (s *Service) writeResponse(w http.ResponseWriter, r *http.Request, result response) int {
	if result.revision > 0 {
		w.Header().Set("Calendar-Revision", strconv.FormatInt(result.revision, 10))
	}
	if result.location != "" {
		w.Header().Set("Location", result.location)
	}
	if result.body == nil {
		w.WriteHeader(result.status)
		return result.status
	}
	data, err := json.Marshal(result.body)
	if err != nil {
		w.Header().Del("Calendar-Revision")
		w.Header().Del("Location")
		status, _ := s.writeProblem(w, r, err)
		return status
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(result.status)
	if _, err := w.Write(data); err != nil {
		s.config.Logger.DebugContext(r.Context(), "management response write failed")
	}
	return result.status
}

func attachRequestID(w http.ResponseWriter) string {
	id, err := newID()
	if err != nil {
		return ""
	}
	w.Header().Set("X-Request-ID", id)
	return id
}

func (s *Service) log(r *http.Request, requestID, route, producer, id string, status int, code string, start time.Time) {
	if !resourceID.MatchString(id) {
		id = ""
	}
	s.config.Logger.InfoContext(r.Context(), "HTTP request", "request_id", requestID, "route", route,
		"producer_id", producer, "calendar_id", id, "status", status, "code", code, "latency", time.Since(start))
}

func (s *Service) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return "unknown"
	}
	if s.trustedProxy(addr) {
		// Walk the chain from the immediate proxy toward the caller.
		chain := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for i := len(chain) - 1; i >= 0; i-- {
			next, err := netip.ParseAddr(strings.TrimSpace(chain[i]))
			if err != nil {
				break
			}
			addr = next
			if !s.trustedProxy(addr) {
				break
			}
		}
	}
	return addr.Unmap().String()
}

func (s *Service) trustedProxy(addr netip.Addr) bool {
	for _, prefix := range s.config.TrustedProxies {
		if prefix.Contains(addr.Unmap()) {
			return true
		}
	}
	return false
}

type rateLimit struct {
	mu     sync.Mutex
	window int64
	budget int
	counts map[string]int
}

func newRateLimit(budget int) *rateLimit {
	return &rateLimit{budget: budget, counts: make(map[string]int)}
}

func (r *rateLimit) allow(key string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	window := now.Unix() / 60
	if window > r.window {
		r.window = window
		clear(r.counts)
	}
	if r.counts[key] >= r.budget || (r.counts[key] == 0 && len(r.counts) >= 4096) {
		return false
	}
	r.counts[key]++
	return true
}
