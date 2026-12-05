# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.27.4-bookworm AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# CGO is off: the SQLite driver (modernc.org/sqlite) is pure Go, so the binary is static.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/parley ./cmd/parley
# The data directory is created here so the nonroot user owns it when a named
# volume is first mounted over it.
RUN mkdir /data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/parley /parley
COPY --from=build --chown=65532:65532 /data /data
ENV PARLEY_ADDR=0.0.0.0:8080 \
    PARLEY_DB=/data/parley.db \
    PARLEY_BACKUP_DIR=/data/backups
USER nonroot:nonroot
EXPOSE 8080
VOLUME ["/data"]
# The runtime image has no shell or curl, so the binary probes itself.
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 CMD ["/parley", "healthcheck"]
ENTRYPOINT ["/parley"]
CMD ["serve"]
