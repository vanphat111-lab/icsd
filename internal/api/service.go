// Package api implements the icsd management and feed HTTP listeners.
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Producer defines a configured producer and its SHA-256 credential hashes.
type Producer struct {
	ID      string
	Enabled bool
	Hashes  []string
}

// Config contains the runtime settings shared by the HTTP listeners.
type Config struct {
	FeedBaseURL      string
	Producers        []Producer
	TrustedProxies   []netip.Prefix
	MaxRequestBytes  int64
	MaxFeedBytes     int
	MaxEvents        int
	RequestsPerIP    int
	InvalidPerIP     int
	FeedConcurrency  int
	AdminConcurrency int
	Logger           *slog.Logger
	Clock            func() time.Time
}

// Service holds the shared calendar store and listener state.
type Service struct {
	db           *sql.DB
	config       Config
	auth         map[[32]byte]Producer
	cursorKey    [32]byte
	feedLimit    *rateLimit
	invalidLimit *rateLimit
	adminLimit   *rateLimit
	feedSlots    chan struct{}
	adminSlots   chan struct{}
	feedBase     string
}

// Open creates a service and initializes its SQLite database.
func Open(ctx context.Context, path string, config Config) (*Service, error) {
	base, err := url.Parse(config.FeedBaseURL)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil ||
		base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return nil, errors.New("feed base URL must be an HTTPS URL without credentials, query or fragment")
	}
	if config.MaxRequestBytes < 0 || config.MaxFeedBytes < 0 || config.MaxEvents < 0 ||
		config.RequestsPerIP < 0 || config.InvalidPerIP < 0 || config.FeedConcurrency < 0 || config.AdminConcurrency < 0 {
		return nil, errors.New("service limits cannot be negative")
	}
	applyDefaults(&config)
	auth, err := verifyProducers(config.Producers)
	if err != nil {
		return nil, err
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, fmt.Errorf("generate cursor key: %w", err)
	}
	db, err := openDatabase(ctx, path)
	if err != nil {
		return nil, err
	}
	return &Service{
		db: db, config: config, auth: auth, cursorKey: key,
		feedBase:  strings.TrimRight(base.String(), "/"),
		feedLimit: newRateLimit(config.RequestsPerIP), invalidLimit: newRateLimit(config.InvalidPerIP),
		adminLimit: newRateLimit(config.RequestsPerIP),
		feedSlots:  make(chan struct{}, config.FeedConcurrency), adminSlots: make(chan struct{}, config.AdminConcurrency),
	}, nil
}

// Close closes the database after the HTTP listeners have shut down.
func (s *Service) Close() error { return s.db.Close() }

func applyDefaults(config *Config) {
	if config.MaxRequestBytes <= 0 {
		config.MaxRequestBytes = 8 << 20
	}
	if config.MaxFeedBytes <= 0 {
		config.MaxFeedBytes = 8 << 20
	}
	if config.MaxEvents <= 0 {
		config.MaxEvents = 10_000
	}
	if config.RequestsPerIP <= 0 {
		config.RequestsPerIP = 600
	}
	if config.InvalidPerIP <= 0 {
		config.InvalidPerIP = 60
	}
	if config.FeedConcurrency <= 0 {
		config.FeedConcurrency = 32
	}
	if config.AdminConcurrency <= 0 {
		config.AdminConcurrency = 16
	}
	if config.Clock == nil {
		config.Clock = time.Now
	}
	if config.Logger == nil {
		config.Logger = slog.Default()
	}
}

func verifyProducers(producers []Producer) (map[[32]byte]Producer, error) {
	hashes := make(map[[32]byte]Producer)
	ids := make(map[string]bool)
	for _, producer := range producers {
		if strings.TrimSpace(producer.ID) != producer.ID || producer.ID == "" || len(producer.Hashes) == 0 {
			return nil, errors.New("producer ID and key hashes are required")
		}
		if ids[producer.ID] {
			return nil, errors.New("duplicate producer ID")
		}
		ids[producer.ID] = true
		for _, input := range producer.Hashes {
			bytes, err := hex.DecodeString(input)
			if err != nil || len(bytes) != sha256.Size {
				return nil, errors.New("producer key hash must be a hex SHA-256 digest")
			}
			hash := [32]byte(bytes)
			if _, exists := hashes[hash]; exists {
				return nil, errors.New("duplicate producer key hash")
			}
			hashes[hash] = producer
		}
	}
	if len(hashes) == 0 {
		return nil, errors.New("at least one producer key is required")
	}
	return hashes, nil
}

func (s *Service) token() (string, [32]byte, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", [32]byte{}, fmt.Errorf("generate feed token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(random[:])
	return s.feedBase + "/feeds/" + token + ".ics", sha256.Sum256([]byte(token)), nil
}

func newID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("generate resource ID: %w", err)
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", value[:4], value[4:6], value[6:8], value[8:10], value[10:]), nil
}

func (s *Service) authenticate(r *http.Request) (Producer, error) {
	auth := r.Header.Values("Authorization")
	if len(auth) != 1 {
		return Producer{}, fail(http.StatusUnauthorized, "unauthorized")
	}
	fields := strings.Fields(auth[0])
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") || !bearerToken.MatchString(fields[1]) {
		return Producer{}, fail(http.StatusUnauthorized, "unauthorized")
	}
	producer, ok := s.auth[sha256.Sum256([]byte(fields[1]))]
	if !ok {
		return Producer{}, fail(http.StatusUnauthorized, "unauthorized")
	}
	if !producer.Enabled {
		return Producer{}, fail(http.StatusForbidden, "producer_disabled")
	}
	return producer, nil
}
