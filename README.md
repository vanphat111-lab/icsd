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

## Run with Docker Compose

Copy the [container configuration](deploy/icsd.example.yaml) and generate a producer key using the commands above.

```sh
cp deploy/icsd.example.yaml icsd.yaml
```

Set `auth.producers[].keys[].secret_hash` to the generated digest and `server.feed_base_url` to the public HTTPS origin for subscription links. The config file must be readable by the container's UID 10001. Use `ICSD_CONFIG` to mount a different file.

Build and start from source with Docker Compose and Buildx.

```sh
export ICSD_IMAGE=icsd:compose-dev
docker compose build
docker compose up -d --no-build --pull never
```

To use the published image, pull it before starting the service.

```sh
unset ICSD_IMAGE
docker compose pull
docker compose up -d --no-build --pull never
```

Compose defaults to the stable image, `ghcr.io/vanphat111-lab/icsd:latest`. Set `ICSD_IMAGE=ghcr.io/vanphat111-lab/icsd:dev-latest` to use the development build. For a rollback, set `ICSD_IMAGE` to a previous `sha-<short-commit-sha>` tag from `main` or to a digest. Authenticate Docker to GHCR if the package requires access.

The host listens on `127.0.0.1:8081` for the management API and `127.0.0.1:8080` for ICS feeds. Override the host ports with `ICSD_API_PORT` and `ICSD_FEED_PORT`. For external subscriptions, configure a host reverse proxy to terminate TLS and forward `/feeds/` to the feed port. SQLite and its WAL live in the named `calendar-data` volume, which survives container recreation and a standard `docker compose down`.

## Container publishing

The [CI workflow](.github/workflows/quality.yml) runs Go checks, builds a local image and tests it with Compose on pull requests. The [CD workflow](.github/workflows/publish-image.yml) runs on pushes to `dev` and `main`. After CI passes for the same commit, CD builds for `linux/amd64` and `linux/arm64` and checks that the commit is still the branch head before publishing tags to GHCR.

| Branch | Published image tags |
| --- | --- |
| `dev` | `dev-latest` |
| `main` | `latest`, `sha-<short-commit-sha>` |

Run the same Compose smoke test with a local image.

```sh
docker buildx build --load -t icsd:compose-dev .
ICSD_IMAGE=icsd:compose-dev go test -tags=e2e -count=1 ./tests/e2e
```

## Documentation

- [OpenAPI 3.1 contract](docs/openapi.yaml)
- [Technical specification](docs/technical-spec.md)
- [Format conformance and subscription checks](docs/format-conformance.md)
- [Development checks](CONTRIBUTING.md)
