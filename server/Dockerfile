# The official golang images set GOTOOLCHAIN=local, so the builder must
# already be the Go version that go.mod asks for.
FROM golang:1.26-alpine AS builder
WORKDIR /app
RUN apk add --no-cache ca-certificates git tzdata
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/trims ./cmd/trims

FROM alpine:3.24
RUN apk --no-cache add ca-certificates tzdata curl && \
    addgroup -S trims && adduser -S -G trims trims && \
    mkdir -p /app/data && chown -R trims:trims /app
WORKDIR /app

COPY --from=builder /out/trims ./trims
COPY migrations ./migrations

USER trims
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=20s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8080/ready >/dev/null || exit 1

CMD ["./trims"]
