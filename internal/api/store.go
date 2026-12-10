package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	"github.com/mattn/go-sqlite3"

	"github.com/vanphat111-lab/icsd/internal/calendar"
)

const schema = `
CREATE TABLE IF NOT EXISTS calendars (
	id TEXT PRIMARY KEY,
	producer TEXT NOT NULL,
	external_id TEXT NOT NULL,
	token_hash BLOB NOT NULL UNIQUE,
	revision INTEGER NOT NULL,
	metadata BLOB NOT NULL,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	UNIQUE (producer, external_id)
);
CREATE TABLE IF NOT EXISTS events (
	id TEXT PRIMARY KEY,
	calendar_id TEXT NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
	uid TEXT NOT NULL,
	recurrence TEXT NOT NULL,
	component BLOB NOT NULL,
	sequence INTEGER NOT NULL,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	UNIQUE (calendar_id, uid, recurrence)
);
CREATE INDEX IF NOT EXISTS events_calendar_id ON events(calendar_id, id);
CREATE TABLE IF NOT EXISTS calendar_feeds (
	calendar_id TEXT PRIMARY KEY REFERENCES calendars(id) ON DELETE CASCADE,
	revision INTEGER NOT NULL,
	content BLOB NOT NULL,
	etag TEXT NOT NULL,
	modified INTEGER NOT NULL,
	high_water INTEGER NOT NULL,
	safe_date INTEGER NOT NULL
);
PRAGMA user_version = 1;`

const (
	calendarColumns = "id, external_id, revision, metadata, created_at, updated_at"
	eventColumns    = "id, calendar_id, component, sequence, created_at, updated_at"
)

var errStoredData = errors.New("invalid persisted calendar data")

type calendarRecord struct {
	ID         string          `json:"id"`
	ExternalID string          `json:"external_id"`
	Revision   int64           `json:"revision"`
	Metadata   json.RawMessage `json:"metadata"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

type eventRecord struct {
	id, calendarID string
	component      []byte
	version        calendar.EventVersion
	event          calendar.Event
}

type eventView struct {
	ID         string    `json:"id"`
	CalendarID string    `json:"calendar_id"`
	Component  []any     `json:"component"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type feedRecord struct {
	etag      string
	modified  int64
	highWater int64
	safeDate  bool
}

type rowScanner interface{ Scan(dest ...any) error }

func openDatabase(ctx context.Context, path string) (*sql.DB, error) {
	if path == "" {
		return nil, errors.New("database path is required")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	dsn := url.URL{Scheme: "file", Path: filepath.ToSlash(absolute)}
	options := url.Values{
		"_journal_mode": {"WAL"},
		"_synchronous":  {"FULL"},
		"_foreign_keys": {"on"},
		"_busy_timeout": {"5000"},
		"_txlock":       {"immediate"},
		"_loc":          {"UTC"},
	}
	dsn.RawQuery = options.Encode()
	db, err := sql.Open("sqlite3", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("open SQLite: %w", err)
	}
	// A bounded pool serializes management writers and keeps the initial
	// transaction model simple. Feed reads release the connection before writing HTTP.
	db.SetMaxOpenConns(1)
	if err := migrate(ctx, db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

func migrate(ctx context.Context, db *sql.DB) (err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration: %w", err)
	}
	defer rollback(tx, &err)
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version > 1 {
		return fmt.Errorf("unsupported schema version %d", version)
	}
	if version == 0 {
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return fmt.Errorf("migrate schema: %w", err)
		}
	}
	return tx.Commit()
}

func rollback(tx *sql.Tx, err *error) {
	if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
		*err = errors.Join(*err, rollbackErr)
	}
}

func scanCalendar(row rowScanner) (calendarRecord, error) {
	var record calendarRecord
	var data []byte
	err := row.Scan(&record.ID, &record.ExternalID, &record.Revision, &data, &record.CreatedAt, &record.UpdatedAt)
	record.Metadata = data
	return record, err
}

func scanEvent(row rowScanner, metadata calendar.Metadata) (eventRecord, error) {
	var record eventRecord
	if err := row.Scan(&record.id, &record.calendarID, &record.component, &record.version.Sequence,
		&record.version.CreatedAt, &record.version.UpdatedAt); err != nil {
		return eventRecord{}, err
	}
	value, err := calendar.DecodeJSON(record.component)
	if err != nil {
		return eventRecord{}, fmt.Errorf("%w: decode event: %w", errStoredData, err)
	}
	record.event, err = calendar.ParseEvent(value, metadata, "")
	if err != nil {
		// Persisted data corruption is a server error, independent of the request.
		return eventRecord{}, fmt.Errorf("%w: event: %w", errStoredData, err)
	}
	return record, nil
}

func (record eventRecord) view() eventView {
	return eventView{
		ID: record.id, CalendarID: record.calendarID,
		Component: record.event.ResponseComponent(record.version),
		CreatedAt: record.version.CreatedAt, UpdatedAt: record.version.UpdatedAt,
	}
}

func parseStoredMetadata(data []byte) (calendar.Metadata, error) {
	value, err := calendar.DecodeJSON(data)
	if err != nil {
		return calendar.Metadata{}, fmt.Errorf("%w: decode metadata: %w", errStoredData, err)
	}
	metadata, err := calendar.ParseMetadata(value, calendar.Metadata{}, "/metadata")
	if err != nil {
		return calendar.Metadata{}, fmt.Errorf("%w: metadata: %w", errStoredData, err)
	}
	return metadata, nil
}

func queryEvents(ctx context.Context, tx *sql.Tx, metadata calendar.Metadata, query string, args ...any) (_ []eventRecord, err error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	records := make([]eventRecord, 0)
	for rows.Next() {
		record, err := scanEvent(rows, metadata)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

func eventValues(records []eventRecord) []calendar.Event {
	events := make([]calendar.Event, 0, len(records))
	for _, record := range records {
		events = append(events, record.event)
	}
	return events
}

func writeFeed(ctx context.Context, tx *sql.Tx, id string, revision int64, feed []byte, now time.Time) error {
	hash := sha256.Sum256(feed)
	next := feedRecord{
		etag:     `"` + hex.EncodeToString(hash[:]) + `"`,
		modified: now.Unix(), highWater: now.Unix(), safeDate: true,
	}
	var old feedRecord
	err := tx.QueryRowContext(ctx, "SELECT etag, high_water FROM calendar_feeds WHERE calendar_id = ?", id).
		Scan(&old.etag, &old.highWater)
	switch {
	case err == nil && old.etag == next.etag:
		_, err = tx.ExecContext(ctx, "UPDATE calendar_feeds SET revision = ? WHERE calendar_id = ?", revision, id)
		return err
	case err == nil:
		next.highWater = max(old.highWater, next.modified)
		next.safeDate = next.modified > old.highWater
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO calendar_feeds (calendar_id, revision, content, etag, modified, high_water, safe_date)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(calendar_id) DO UPDATE SET revision=excluded.revision,
		content=excluded.content, etag=excluded.etag, modified=excluded.modified,
		high_water=excluded.high_water, safe_date=excluded.safe_date`,
		id, revision, feed, next.etag, next.modified, next.highWater, next.safeDate)
	return err
}

func databaseBusy(err error) bool {
	var dbErr sqlite3.Error
	return errors.As(err, &dbErr) && (dbErr.Code == sqlite3.ErrBusy || dbErr.Code == sqlite3.ErrLocked)
}
