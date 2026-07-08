# Build stage
FROM golang:1.26-alpine AS builder

RUN apk add --no-cache git ca-certificates

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /app/bin/nobitex-exchange ./cmd/server
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /app/bin/migrate ./cmd/migrate

# Run stage
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /app/bin/nobitex-exchange /app/nobitex-exchange
COPY --from=builder /app/bin/migrate /app/migrate
COPY api/openapi/swagger.yaml /app/api/openapi/swagger.yaml

EXPOSE 9110 9111
ENTRYPOINT ["/app/nobitex-exchange", "--config-folder", "/app/config", "--config-name", "config"]
