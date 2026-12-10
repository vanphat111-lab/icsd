# icsd

icsd accepts calendar data from authenticated producers and publishes iCalendar subscription feeds. The management listener handles calendars, events, batch upserts and snapshots. The feed listener serves the committed ICS representation from SQLite.

## Run locally

Use Go and a C compiler with CGO enabled. The SQLite driver builds the bundled SQLite library.

Generate a producer secret and hash it. Keep the secret with the producer and put its SHA-256 hash in the configuration.

```sh
producer_key=$(openssl rand -hex 32)
printf '%s' "$producer_key" | sha256sum
```

Create `icsd.yaml` with your hash and public feed origin.

```yaml
server:
  api_host: 127.0.0.1
  api_port: 8081
  feed_port: 8080
  feed_base_url: https://calendar.example.com
database:
  path: icsd.db
auth:
  producers:
    - id: example
      enabled: true
      keys:
        - secret_hash: REPLACE_WITH_SHA256_DIGEST
```

```sh
go run ./cmd/icsd -config icsd.yaml

curl -i http://127.0.0.1:8081/api/v1/calendars \
  -H "Authorization: Bearer $producer_key" \
  -H "Content-Type: application/json" \
  --data '{"external_id":"course-2026"}'
```

For local testing, request the returned feed path on `http://127.0.0.1:8080`. For subscriptions, terminate TLS at a reverse proxy and forward `/feeds/` to the feed listener. Keep the management listener private. Configure proxy logs to redact feed URLs since the path contains the subscription credential.

Use the calendar's current `Calendar-Revision` as `If-Calendar-Revision` on subsequent writes. The service returns plaintext feed URLs on calendar creation and token rotation. Keep the database and its WAL together on persistent local storage.

## Documentation

- [OpenAPI 3.1 contract](docs/openapi.yaml)
- [Technical specification](docs/technical-spec.md)
- [Format conformance and subscription checks](docs/format-conformance.md)
- [Development checks](CONTRIBUTING.md)
