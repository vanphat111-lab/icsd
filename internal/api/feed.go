package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// FeedHandler serves only public iCalendar representations.
func (s *Service) FeedHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		requestID := attachRequestID(w)
		status := s.serveFeed(w, r)
		s.log(r, requestID, "/feeds/{token}.ics", "", "", status, "", started)
	})
}

func (s *Service) serveFeed(w http.ResponseWriter, r *http.Request) int {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		return feedFailure(w, http.StatusMethodNotAllowed)
	}
	now := s.config.Clock().UTC().Truncate(time.Second)
	ip := s.clientIP(r)
	if !s.feedLimit.allow(ip, now) {
		return feedFailure(w, http.StatusTooManyRequests)
	}
	select {
	case s.feedSlots <- struct{}{}:
		defer func() { <-s.feedSlots }()
	default:
		return feedFailure(w, http.StatusServiceUnavailable)
	}

	token, ok := tokenFromPath(r.URL.EscapedPath())
	if !ok {
		return s.invalidFeed(w, ip, now)
	}
	result, err := s.readFeed(r, sha256.Sum256([]byte(token)), now)
	if errors.Is(err, sql.ErrNoRows) {
		return s.invalidFeed(w, ip, now)
	}
	if err != nil {
		return feedFailure(w, http.StatusServiceUnavailable)
	}
	if result.status == http.StatusPreconditionFailed {
		return feedFailure(w, result.status)
	}

	headers := w.Header()
	headers.Set("Date", now.Format(http.TimeFormat))
	headers.Set("ETag", result.etag)
	headers.Set("Cache-Control", "private, no-cache")
	if result.lastModified != nil {
		headers.Set("Last-Modified", result.lastModified.Format(http.TimeFormat))
	}
	if result.status == http.StatusOK {
		headers.Set("Content-Type", "text/calendar; charset=utf-8")
		headers.Set("Content-Disposition", `inline; filename="calendar.ics"`)
		headers.Set("Content-Length", strconv.FormatInt(result.size, 10))
	}
	w.WriteHeader(result.status)
	if r.Method == http.MethodGet && result.status == http.StatusOK {
		if _, err := w.Write(result.content); err != nil {
			s.config.Logger.DebugContext(r.Context(), "feed response write failed")
		}
	}
	return result.status
}

type feedResponse struct {
	etag         string
	content      []byte
	size         int64
	status       int
	lastModified *time.Time
}

func (s *Service) readFeed(r *http.Request, hash [32]byte, now time.Time) (result feedResponse, err error) {
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return feedResponse{}, err
	}
	defer rollback(tx, &err)

	var id string
	var safe bool
	var modified int64
	err = tx.QueryRowContext(ctx, `SELECT c.id, f.etag, length(f.content), f.modified, f.safe_date
		FROM calendars c JOIN calendar_feeds f ON f.calendar_id = c.id AND f.revision = c.revision
		WHERE c.token_hash = ?`, hash[:]).
		Scan(&id, &result.etag, &result.size, &modified, &safe)
	if err != nil {
		return feedResponse{}, err
	}
	last := time.Unix(modified, 0).UTC()
	if safe && !last.After(now) {
		result.lastModified = &last
	}
	result.status = feedPreconditions(r, result.etag, result.lastModified)
	if result.status == http.StatusOK && r.Method == http.MethodGet {
		if err := tx.QueryRowContext(ctx, "SELECT content FROM calendar_feeds WHERE calendar_id = ?", id).
			Scan(&result.content); err != nil {
			return feedResponse{}, err
		}
	}
	return result, tx.Commit()
}

func tokenFromPath(path string) (string, bool) {
	name, found := strings.CutPrefix(path, "/feeds/")
	token, suffix := strings.CutSuffix(name, ".ics")
	if !found || !suffix || len(token) != 43 {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	return token, err == nil && len(raw) == 32 && base64.RawURLEncoding.EncodeToString(raw) == token
}

func (s *Service) invalidFeed(w http.ResponseWriter, ip string, now time.Time) int {
	if !s.invalidLimit.allow(ip, now) {
		return feedFailure(w, http.StatusTooManyRequests)
	}
	return feedFailure(w, http.StatusNotFound)
}

func feedFailure(w http.ResponseWriter, status int) int {
	w.Header().Set("Cache-Control", "no-store")
	if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "1")
	}
	w.WriteHeader(status)
	return status
}

func feedPreconditions(r *http.Request, etag string, modified *time.Time) int {
	if matches := r.Header.Values("If-Match"); len(matches) != 0 {
		if !matchETag(strings.Join(matches, ","), etag, false) {
			return http.StatusPreconditionFailed
		}
	} else if modified != nil {
		if date, err := http.ParseTime(r.Header.Get("If-Unmodified-Since")); err == nil && modified.After(date) {
			return http.StatusPreconditionFailed
		}
	}
	if matches := r.Header.Values("If-None-Match"); len(matches) != 0 {
		if matchETag(strings.Join(matches, ","), etag, true) {
			return http.StatusNotModified
		}
	} else if modified != nil {
		if date, err := http.ParseTime(r.Header.Get("If-Modified-Since")); err == nil && !modified.After(date) {
			return http.StatusNotModified
		}
	}
	return http.StatusOK
}

func matchETag(header, current string, weak bool) bool {
	header = strings.TrimSpace(header)
	if header == "*" {
		return true
	}

	found := false
	for header != "" {
		header = strings.TrimLeft(header, " \t,")
		if header == "" {
			break
		}
		tag, weakTag := strings.CutPrefix(header, "W/")
		if tag == "" || tag[0] != '"' {
			return false
		}
		end := strings.IndexByte(tag[1:], '"')
		if end < 0 {
			return false
		}
		end += 2
		found = found || ((!weakTag || weak) && tag[:end] == current)
		header = strings.TrimLeft(tag[end:], " \t")
		if header != "" && header[0] != ',' {
			return false
		}
	}
	return found
}
