// Command icsd serves the calendar management API and iCalendar feeds.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/vanphat111-lab/icsd/internal/api"
)

type configFile struct {
	Server struct {
		APIHost          string   `yaml:"api_host"`
		FeedHost         string   `yaml:"feed_host"`
		FeedPort         int      `yaml:"feed_port"`
		APIPort          int      `yaml:"api_port"`
		FeedBaseURL      string   `yaml:"feed_base_url"`
		TrustedProxies   []string `yaml:"trusted_proxies"`
		MaxRequestBytes  int64    `yaml:"max_request_bytes"`
		MaxFeedBytes     int      `yaml:"max_feed_bytes"`
		MaxEvents        int      `yaml:"max_events"`
		RequestsPerIP    int      `yaml:"requests_per_ip_per_minute"`
		InvalidPerIP     int      `yaml:"invalid_token_requests_per_ip_per_minute"`
		FeedConcurrency  int      `yaml:"feed_concurrency"`
		AdminConcurrency int      `yaml:"management_concurrency"`
	} `yaml:"server"`
	Database struct {
		Path string `yaml:"path"`
	} `yaml:"database"`
	Auth struct {
		Producers []struct {
			ID      string `yaml:"id"`
			Enabled bool   `yaml:"enabled"`
			Keys    []struct {
				SecretHash string `yaml:"secret_hash"`
			} `yaml:"keys"`
		} `yaml:"producers"`
	} `yaml:"auth"`
}

func main() {
	filename := flag.String("config", "icsd.yaml", "path to the service configuration")
	flag.Parse()
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, *filename, logger)
	stop()
	if err != nil {
		logger.Error("icsd stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, filename string, logger *slog.Logger) (err error) {
	config, err := readConfig(filename)
	if err != nil {
		return err
	}
	options, err := config.options(logger)
	if err != nil {
		return err
	}
	service, err := api.Open(ctx, config.Database.Path, options)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, service.Close()) }()

	management := httpServer(config.Server.APIHost, config.Server.APIPort, service.ManagementHandler())
	feed := httpServer(config.Server.FeedHost, config.Server.FeedPort, service.FeedHandler())
	listenerConfig := net.ListenConfig{}
	adminListener, err := listenerConfig.Listen(ctx, "tcp", management.Addr)
	if err != nil {
		return fmt.Errorf("listen for management requests: %w", err)
	}
	feedListener, err := listenerConfig.Listen(ctx, "tcp", feed.Addr)
	if err != nil {
		return errors.Join(fmt.Errorf("listen for feed requests: %w", err), adminListener.Close())
	}

	stopped := make(chan error, 2)
	go func() { stopped <- management.Serve(adminListener) }()
	go func() { stopped <- feed.Serve(feedListener) }()
	logger.Info("icsd listening", "management_port", config.Server.APIPort, "feed_port", config.Server.FeedPort)

	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-stopped:
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	closed := make(chan error, 2)
	go func() { closed <- shutdownServer(shutdown, management) }()
	go func() { closed <- shutdownServer(shutdown, feed) }()
	return errors.Join(serveErr, <-closed, <-closed)
}

func httpServer(host string, port int, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              net.JoinHostPort(host, strconv.Itoa(port)),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

func shutdownServer(ctx context.Context, server *http.Server) error {
	if err := server.Shutdown(ctx); err != nil {
		return errors.Join(err, server.Close())
	}
	return nil
}

func readConfig(filename string) (_ configFile, err error) {
	//nolint:gosec // G304: The local operator chooses this path through the startup flag.
	file, err := os.Open(filename)
	if err != nil {
		return configFile{}, fmt.Errorf("open configuration: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()

	const maxConfigBytes = 1 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil {
		return configFile{}, fmt.Errorf("read configuration: %w", err)
	}
	if len(data) > maxConfigBytes {
		return configFile{}, errors.New("configuration exceeds the byte limit")
	}

	var config configFile
	config.Server.APIHost = "127.0.0.1"
	config.Server.APIPort = 8081
	config.Server.FeedPort = 8080
	config.Database.Path = "icsd.db"
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		return configFile{}, errors.New("invalid YAML configuration")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return configFile{}, errors.New("configuration must contain one YAML document")
	}
	if config.Server.APIPort < 1 || config.Server.APIPort > 65535 ||
		config.Server.FeedPort < 1 || config.Server.FeedPort > 65535 || config.Server.APIPort == config.Server.FeedPort {
		return configFile{}, errors.New("configure two distinct valid HTTP ports")
	}
	return config, nil
}

func (c configFile) options(logger *slog.Logger) (api.Config, error) {
	options := api.Config{
		FeedBaseURL: c.Server.FeedBaseURL, Logger: logger,
		MaxRequestBytes: c.Server.MaxRequestBytes, MaxFeedBytes: c.Server.MaxFeedBytes, MaxEvents: c.Server.MaxEvents,
		RequestsPerIP: c.Server.RequestsPerIP, InvalidPerIP: c.Server.InvalidPerIP,
		FeedConcurrency: c.Server.FeedConcurrency, AdminConcurrency: c.Server.AdminConcurrency,
	}
	for _, producer := range c.Auth.Producers {
		option := api.Producer{ID: producer.ID, Enabled: producer.Enabled}
		for _, key := range producer.Keys {
			option.Hashes = append(option.Hashes, key.SecretHash)
		}
		options.Producers = append(options.Producers, option)
	}
	for _, value := range c.Server.TrustedProxies {
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			return api.Config{}, errors.New("invalid trusted proxy network")
		}
		options.TrustedProxies = append(options.TrustedProxies, prefix)
	}
	return options, nil
}
