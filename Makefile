.PHONY: build dev run test test-race bench vet tidy clean \
        migrate-up migrate-down migrate-status \
        docker-build compose-up compose-down

BIN        := bin/nobitex-exchange
MIGRATE_BIN := bin/migrate
SERVER_CMD := ./cmd/server
MIGRATE_CMD := ./cmd/migrate

build:
	@mkdir -p bin
	@go build -o $(BIN) $(SERVER_CMD)

# Run from source (graceful in-memory fallback if TiDB/Dragonfly/NATS are absent).
dev:
	@go run $(SERVER_CMD) --config-folder ./config --config-name config

run: build
	@./$(BIN) --config-folder ./config --config-name config

test:
	@go test -count=1 -cover ./...

test-race:
	@go test -race -count=1 ./...

# Integration tests need real infra. Point at a running TiDB (or set
# NOBITEX_TIDB_TESTCONTAINER=1 with a Docker daemon) and a nats-server; tests
# skip gracefully when infra is absent.
#   NOBITEX_TIDB_HOST=127.0.0.1 NOBITEX_TIDB_PORT=4000 NOBITEX_NATS_URL=nats://127.0.0.1:4222 make test-integration
test-integration:
	@go test -race -count=1 ./internal/repos/tidb/... ./internal/messaging/nats/...

bench:
	@go test -run=^$$ -bench=. -benchmem ./internal/trading/... ./internal/matching/...

# Coverage report emphasising the core business-logic packages (target 100%).
cover:
	@go test -count=1 -coverprofile=coverage.out \
		-coverpkg=./internal/matching/...,./internal/trading/...,./internal/domain/...,./internal/repos/memory/... \
		./internal/matching/... ./internal/trading/... ./internal/domain/... ./internal/repos/memory/...
	@go tool cover -func=coverage.out | tail -1
	@echo "HTML: go tool cover -html=coverage.out"

vet:
	@go vet ./...

tidy:
	@go mod tidy

clean:
	@rm -rf bin

# --- migrations (require a reachable TiDB per config) ---
migrate-up:
	@go run $(MIGRATE_CMD) up

migrate-down:
	@go run $(MIGRATE_CMD) down

migrate-status:
	@go run $(MIGRATE_CMD) status

# --- docker ---
docker-build:
	@docker build -f deployments/docker/Dockerfile -t nobitex-exchange:latest .

compose-up:
	@cd deployments/docker && docker compose up -d

compose-down:
	@cd deployments/docker && docker compose down
