package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type cursor struct {
	Producer string `json:"p"`
	Calendar string `json:"c"`
	After    string `json:"a"`
	Revision int64  `json:"r"`
	Limit    int    `json:"l"`
}

func parseQuery(r *http.Request, allowed ...string) (url.Values, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, fail(http.StatusBadRequest, "invalid_request")
	}
	for name, values := range query {
		known := false
		for _, key := range allowed {
			known = known || key == name
		}
		if !known || len(values) != 1 {
			return nil, fail(http.StatusBadRequest, "invalid_request")
		}
	}
	return query, nil
}

func (s *Service) readCursor(query url.Values, scope cursor) (cursor, error) {
	scope.Limit = 50
	if query.Has("limit") {
		limit, err := strconv.Atoi(query.Get("limit"))
		if err != nil || limit < 1 || limit > 200 {
			return cursor{}, fail(http.StatusBadRequest, "invalid_request")
		}
		scope.Limit = limit
	}
	if !query.Has("cursor") {
		return scope, nil
	}
	raw := query.Get("cursor")
	if len(raw) > 2048 {
		return cursor{}, fail(http.StatusBadRequest, "invalid_cursor")
	}
	payload, signature, ok := strings.Cut(raw, ".")
	if !ok {
		return cursor{}, fail(http.StatusBadRequest, "invalid_cursor")
	}
	mac := hmac.New(sha256.New, s.cursorKey[:])
	mac.Write([]byte(payload))
	got, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(got, mac.Sum(nil)) {
		return cursor{}, fail(http.StatusBadRequest, "invalid_cursor")
	}
	data, err := base64.RawURLEncoding.DecodeString(payload)
	var start cursor
	if err != nil || json.Unmarshal(data, &start) != nil || !resourceID.MatchString(start.After) ||
		start.Producer != scope.Producer || start.Calendar != scope.Calendar || start.Limit != scope.Limit {
		return cursor{}, fail(http.StatusBadRequest, "invalid_cursor")
	}
	if start.Revision != scope.Revision {
		return cursor{}, fail(http.StatusConflict, "stale_cursor")
	}
	return start, nil
}

func (s *Service) signCursor(scope cursor, after string) (string, error) {
	scope.After = after
	data, err := json.Marshal(scope)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(data)
	mac := hmac.New(sha256.New, s.cursorKey[:])
	mac.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}
