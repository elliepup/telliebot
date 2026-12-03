# syntax=docker/dockerfile:1

# The build stage runs on the build machine's platform and cross-compiles
# (the binary is pure Go), which is much faster than emulating arm64.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG TARGETOS TARGETARCH
# The version the bot logs at startup. Releases set it to the tag.
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags="-s -w -X main.version=$VERSION" -o /out/telliebot ./cmd/telliebot \
 && mkdir -p /out/data

# distroless/static ships CA certs (needed for HTTPS) and runs as non-root.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/telliebot /telliebot
# The database lives on a volume at /data. Creating the directory here, owned
# by the nonroot user (65532), gives a fresh named volume the same ownership.
COPY --from=build --chown=65532:65532 /out/data /data
ENV DB_PATH=/data/telliebot.db
# An empty DB_PATH in .env overrides the line above, and the bot then uses
# telliebot.db in the working directory, so make that the volume too.
WORKDIR /data
ENTRYPOINT ["/telliebot"]
