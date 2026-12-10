//go:build e2e

package e2e_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCompose(t *testing.T) {
	image := os.Getenv("ICSD_IMAGE")
	if image == "" {
		t.Fatal("set ICSD_IMAGE to the image under test")
	}
	workspace, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(randomBytes(t, 32))
	path := writeConfig(t, key)
	compose := composeProject{
		workspace: workspace,
		name:      "icsd-smoke-" + hex.EncodeToString(randomBytes(t, 8)),
		env: append(os.Environ(),
			"ICSD_IMAGE="+image, "ICSD_CONFIG="+path, "ICSD_API_PORT=0", "ICSD_FEED_PORT=0"),
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if output, err := compose.run(ctx, "down", "--volumes"); err != nil {
			t.Errorf("clean up test project: %v\n%s", err, output)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	compose.mustRun(ctx, t, "up", "-d", "--no-build", "--pull", "never")
	admin := compose.address(ctx, t, "8081")
	feed := compose.address(ctx, t, "8080")
	client := &http.Client{Timeout: 3 * time.Second}
	waitForManagement(ctx, t, client, admin, key)

	calendars := admin + "/api/v1/calendars"
	creation := request(ctx, t, client, http.MethodPost, calendars, key, "", "",
		`{"external_id":"deployment-smoke"}`, http.StatusCreated)
	var created struct {
		FeedURL string `json:"feed_url"`
	}
	if err := json.Unmarshal(creation.body, &created); err != nil {
		t.Fatal(err)
	}
	capability, err := url.Parse(created.FeedURL)
	if err != nil || capability.Scheme != "https" || capability.Host != "calendar.example.com" ||
		!strings.HasPrefix(capability.Path, "/feeds/") {
		t.Fatal("create calendar did not return the configured public feed")
	}
	empty := request(ctx, t, client, http.MethodGet, feed+capability.Path, "", "", "", "", http.StatusOK)
	if !strings.Contains(string(empty.body), "TZID:icsd-empty\r\n") {
		t.Fatal("empty feed should contain the timezone placeholder")
	}

	location := creation.header.Get("Location")
	if !strings.HasPrefix(location, "/api/v1/calendars/") {
		t.Fatal("missing calendar location")
	}
	request(ctx, t, client, http.MethodPost, admin+location+"/events", key, "1", "",
		`{"component":["vevent",[["uid",{},"text","smoke@example.test"],["dtstart",{},"date","2026-12-10"]],[]]}`,
		http.StatusCreated)
	published := request(ctx, t, client, http.MethodGet, feed+capability.Path, "", "", "", "", http.StatusOK)
	etag := published.header.Get("ETag")
	if published.header.Get("Content-Type") != "text/calendar; charset=utf-8" || etag == "" ||
		!strings.Contains(string(published.body), "UID:smoke@example.test\r\n") {
		t.Fatal("feed did not reflect the committed event")
	}
	request(ctx, t, client, http.MethodGet, feed+capability.Path, "", "", etag, "", http.StatusNotModified)
	logs := compose.mustRun(ctx, t, "logs", "--no-color", "icsd")
	if strings.Contains(logs, key) || strings.Contains(logs, capability.Path) {
		t.Fatal("container logs expose a credential")
	}

	compose.mustRun(ctx, t, "up", "-d", "--force-recreate", "--no-build", "--pull", "never")
	admin = compose.address(ctx, t, "8081")
	feed = compose.address(ctx, t, "8080")
	waitForManagement(ctx, t, client, admin, key)
	persisted := request(ctx, t, client, http.MethodGet, feed+capability.Path, "", "", "", "", http.StatusOK)
	if persisted.header.Get("ETag") != etag || string(persisted.body) != string(published.body) {
		t.Fatal("the feed changed after recreating the container")
	}
}

func randomBytes(t *testing.T, size int) []byte {
	t.Helper()
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		t.Fatal(err)
	}
	return value
}

func writeConfig(t *testing.T, key string) string {
	t.Helper()
	template, err := os.ReadFile("../../deploy/icsd.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(key))
	config := strings.Replace(string(template), "REPLACE_WITH_SHA256_DIGEST", hex.EncodeToString(hash[:]), 1)
	path := filepath.Join(t.TempDir(), "icsd.yaml")
	//nolint:gosec // G306: The non-root container UID needs to read this config with a synthetic digest.
	if err := os.WriteFile(path, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

type composeProject struct {
	workspace string
	name      string
	env       []string
}

func (p composeProject) run(ctx context.Context, args ...string) (string, error) {
	base := []string{"compose", "-p", p.name, "-f", "docker-compose.yaml"}
	//nolint:gosec // G204: The Docker executable and Compose arguments come from the test.
	command := exec.CommandContext(ctx, "docker", append(base, args...)...)
	command.Dir = p.workspace
	command.Env = p.env
	output, err := command.CombinedOutput()
	return string(output), err
}

func (p composeProject) mustRun(ctx context.Context, t *testing.T, args ...string) string {
	t.Helper()
	output, err := p.run(ctx, args...)
	if err != nil {
		t.Fatalf("compose %v: %v\n%s", args, err, output)
	}
	return output
}

func (p composeProject) address(ctx context.Context, t *testing.T, port string) string {
	t.Helper()
	address := strings.TrimSpace(p.mustRun(ctx, t, "port", "icsd", port))
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("expected loopback binding for port %s, got %q", port, address)
	}
	return "http://" + address
}

func waitForManagement(ctx context.Context, t *testing.T, client *http.Client, endpoint, key string) {
	t.Helper()
	wait, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		req, err := http.NewRequestWithContext(wait, http.MethodGet, endpoint+"/api/v1/calendars", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := client.Do(req)
		if err == nil {
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		select {
		case <-wait.Done():
			t.Fatal("management listener did not become ready")
		case <-ticker.C:
		}
	}
}

type httpResult struct {
	header http.Header
	body   []byte
}

func request(ctx context.Context, t *testing.T, client *http.Client, method, endpoint, key, revision, etag, payload string, want int) httpResult {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if revision != "" {
		req.Header.Set("If-Calendar-Revision", revision)
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if payload != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	if resp.StatusCode != want {
		t.Fatalf("%s returned HTTP %d, want %d", method, resp.StatusCode, want)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return httpResult{header: resp.Header, body: body}
}
