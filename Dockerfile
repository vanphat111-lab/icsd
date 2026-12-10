FROM golang:1.27.5-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build

ENV CGO_ENABLED=1 GOTOOLCHAIN=local
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download && go mod verify

COPY LICENSE ./
COPY cmd/ ./cmd/
COPY internal/ ./internal/

RUN go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" -o /out/icsd ./cmd/icsd
RUN mkdir -p /out/licenses \
    && cp LICENSE /out/licenses/icsd.txt \
    && cp "$(go env GOROOT)/LICENSE" /out/licenses/go.txt \
    && go list -m -f '{{if not .Main}}{{.Path}}{{end}}' all > /tmp/icsd-modules \
    && while IFS= read -r module; do \
        [ -n "$module" ] || continue; \
        source="$(go list -m -f '{{.Dir}}' "$module")"; \
        target="/out/licenses/modules/$module"; \
        mkdir -p "$target"; \
        cp "$source/LICENSE" "$target/"; \
        if [ -f "$source/NOTICE" ]; then cp "$source/NOTICE" "$target/"; fi; \
    done < /tmp/icsd-modules

FROM debian:bookworm-20261123-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e

RUN install -d -m 0700 -o 10001 -g 10001 /data
COPY --from=build /out/icsd /usr/local/bin/icsd
COPY --from=build /out/licenses /usr/share/doc/icsd

WORKDIR /data
USER 10001:10001
EXPOSE 8080 8081
ENTRYPOINT ["/usr/local/bin/icsd"]
CMD ["-config", "/etc/icsd/icsd.yaml"]
