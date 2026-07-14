ARG DOCKER_REGISTRY

FROM ${DOCKER_REGISTRY}golang:1.26.1-alpine3.23 AS builder

ARG APK_PROXY

RUN echo "${APK_PROXY}/v3.23/main" > /etc/apk/repositories && \
    echo "${APK_PROXY}/v3.23/community" >> /etc/apk/repositories

RUN apk add --no-cache git ca-certificates

WORKDIR /app

COPY go.mod go.sum ./

ARG GOPROXY
ARG GONOSUMDB
ARG GONOSUMCHECK
ARG GOFLAGS

RUN go mod download && go mod verify

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /app/bin/nobitex-exchange ./cmd/server
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /app/bin/migrate ./cmd/migrate

FROM ${DOCKER_REGISTRY}alpine:3.23

ARG APK_PROXY

RUN echo "${APK_PROXY}/v3.23/main" > /etc/apk/repositories && \
    echo "${APK_PROXY}/v3.23/community" >> /etc/apk/repositories

RUN apk add --no-cache ca-certificates tzdata

WORKDIR /app

COPY --from=builder /app/bin/nobitex-exchange /app/nobitex-exchange
COPY --from=builder /app/bin/migrate /app/migrate
COPY api/openapi/swagger.yaml /app/api/openapi/swagger.yaml

ENTRYPOINT ["/app/nobitex-exchange", "--config-folder", "/app/config", "--config-name", "config"]
