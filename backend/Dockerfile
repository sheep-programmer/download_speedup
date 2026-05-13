# syntax=docker/dockerfile:1.6
# ---------- build stage ----------
FROM golang:1.22-alpine AS builder

WORKDIR /src

# Cache module downloads (no external deps but keeps layer stable)
COPY go.mod ./
RUN go mod download

COPY . .

# Build a small, static binary
ARG VERSION=dev
ARG COMMIT=unknown
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) \
    go build \
      -trimpath \
      -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
      -o /out/speedup \
      ./...

# ---------- runtime stage ----------
FROM gcr.io/distroless/static-debian12:nonroot

LABEL org.opencontainers.image.title="download-speedup" \
      org.opencontainers.image.description="Streaming proxy for accelerating downloads of GitHub/external resources" \
      org.opencontainers.image.source="https://github.com/elsecode/download-speedup"

WORKDIR /app
COPY --from=builder /out/speedup /app/speedup

USER nonroot:nonroot
EXPOSE 8080

ENTRYPOINT ["/app/speedup"]
