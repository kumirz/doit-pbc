# syntax=docker/dockerfile:1

# Build: pure-Go SQLite, so no C toolchain and a static binary.
FROM golang:1.24 AS build
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/pbc ./cmd/pbc && mkdir -p /out/data

# `docker compose run --rm test` runs the whole suite in this stage.
FROM build AS test
CMD ["go", "test", "./..."]

# Runtime: the binary alone; fixtures are embedded in it. The working
# directory is the volume, so the default pbc.db persists between commands.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/pbc /pbc
COPY --from=build --chown=65532:65532 /out/data /data
WORKDIR /data
VOLUME /data
ENTRYPOINT ["/pbc"]
CMD ["demo"]
