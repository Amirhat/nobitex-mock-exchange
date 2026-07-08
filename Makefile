ifneq (,$(wildcard ./.env))
include .env
export
endif

.PHONY: build build-mock dev run mock test test-race bench vet tidy clean \
        migrate-up migrate-down migrate-status \
        docker-build compose-up compose-down

BIN         := bin/nobitex-exchange
MOCK_BIN    := bin/nobitex-exchange-mock
MIGRATE_BIN := bin/migrate
SERVER_CMD  := ./cmd/server
MOCK_CMD    := ./cmd/mock
MIGRATE_CMD := ./cmd/migrate

build:
	@mkdir -p bin
	@go build -o $(BIN) $(SERVER_CMD)

build-mock:
	@mkdir -p bin
	@go build -o $(MOCK_BIN) $(MOCK_CMD)

# Run from source (graceful in-memory fallback if TiDB/Dragonfly/NATS are absent).
dev:
	@go run $(SERVER_CMD) --config-folder ./config --config-name config

run: build
	@./$(BIN) --config-folder ./config --config-name config

# Standalone mock: identical API surface, CSV-replay price feed, zero external
# deps (docs/mock-guide.md).
mock:
	@go run $(MOCK_CMD) --config-folder ./config --config-name config --scenarios-folder ./scenarios/default

test:
	@go test -count=1 -cover ./...

test-race:
	@go test -race -count=1 ./...

bench:
	@go test -run=^$$ -bench=. -benchmem ./internal/trading/... ./internal/matching/...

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
