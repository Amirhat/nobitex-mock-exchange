# nobitex-exchange — Developer Guide

Practical setup, testing, and day-to-day usage of the Nobitex spot exchange
mock. For the exact wire contract (JSON shapes, auth recipe, WS frames) see
[agent-guide.md](agent-guide.md); for what's implemented vs missing see
[implementation-status.md](implementation-status.md).

---

## 1. Prerequisites

- Go 1.26+ (`go version`)
- Nothing else for the basic mode. Optional: Docker (compose mode), the
  `local-dev` stack (TiDB/Dragonfly/NATS), `nats-server` + `nats` CLI for
  hand-feeding market data, `jq` for the curl examples.

## 2. Run it — three modes

### Mode A: zero infrastructure (fastest, default for laptops)
```bash
make run           # builds bin/nobitex-exchange and starts it
# or: make dev     # go run
```
Everything falls back to in-memory automatically when TiDB/Dragonfly/NATS are
unreachable (watch the startup log: `store: in-memory…`, `cache: …`,
`nats: unreachable, market feed inactive`). Behavior in this mode:
- All endpoints serve; public market data is EMPTY (no feed).
- Market orders self-fill after ~400ms at the configured
  `market.fallback_price` (default `50000000000` rials) — the old stub's
  behavior, now with real balance accounting.
- Restart wipes all state.

To skip the connection-attempt warnings entirely:
```bash
NOBITEX_DATABASE_ENABLED=false NOBITEX_CACHE_ENABLED=false NOBITEX_NATS_ENABLED=false make run
```

### Mode B: full stack via local-dev (real TiDB + Dragonfly + NATS + real market data)
```bash
cd ../../local-dev
docker compose up -d tidb dragonfly nats
./scripts/svc.sh start market-data-collector   # optional: real Nobitex feed → NATS
./scripts/svc.sh start nobitex-exchange        # uses configs/nobitex-exchange/config.yaml
./scripts/svc.sh logs nobitex-exchange
```
The schema database (`nobitex_exchange`) is created and goose-migrated
automatically on first boot. With the collector running, public endpoints
serve real Nobitex data and orders match against the live book.

### Mode C: bundled docker compose (full stack: TiDB + NATS + Dragonfly + the mock)
```bash
cp .env.template .env    # fill in the four credentials, then:
make compose-up          # deployments/docker/docker-compose.yml
```
The compose file runs a real persistence stack: single-node **TiDB** in
`unistore` mode (no separate PD+TiKV cluster — one container, own volume),
**NATS** (JetStream + username/password auth + monitoring on `:8222`, persisted
to a volume), **Dragonfly**, and the mock, all on a private `nme-network`
bridge. Credentials come from `.env`, which the `Makefile` auto-includes and
exports; the four keys are:

```
NOBITEX_DATABASE_USERNAME=<string>
NOBITEX_DATABASE_PASSWORD=<string>
NOBITEX_NATS_USERNAME=<string>
NOBITEX_NATS_PASSWORD=<string>
```

There's no market-data-collector in this compose, so public data stays empty
until you feed NATS by hand (§5); trading still works via the fallback path. Use
Mode B when you also want a real Nobitex market feed.

## 3. Ports & endpoints at a glance

| Port | What |
|---|---|
| 9110 | REST API (health: `/check`, `/health/live`) |
| 9111 | WebSocket (`/connection/websocket`) |

Binds `127.0.0.1` by default — `/internal/*` is unauthenticated, so don't
expose it. Override with `NOBITEX_SERVER_HOST=0.0.0.0` (Docker compose does).

## 4. Five-minute manual session

```bash
B=http://127.0.0.1:9110

# 1. Bootstrap a user with money (amounts in RIALS for rls!)
USERID=$(curl -s -XPOST $B/internal/users -d '{"username":"me"}' | jq -r .user.id)
TOK=$(curl -s -XPOST $B/internal/users/$USERID/token | jq -r .token)
curl -s -XPOST $B/internal/wallets/increase \
  -d "{\"user\":$USERID,\"currency\":\"rls\",\"amount\":\"100000000000\"}" | jq

# 2. Place a market buy (token auth)
curl -s -XPOST $B/market/orders/add -H "Authorization: Token $TOK" \
  -d '{"type":"buy","execution":"market","srcCurrency":"btc","dstCurrency":"rls","amount":"0.001"}' | jq .order

# 3. Check balances and trades
curl -s $B/users/wallets/list -H "Authorization: Token $TOK" | jq .wallets
curl -s $B/market/trades/list -H "Authorization: Token $TOK" | jq '.trades[0]'

# 4. Public data (works without auth)
curl -s "$B/market/stats?srcCurrency=btc&dstCurrency=rls" | jq
curl -s $B/v3/orderbook/BTCIRT | jq
```

For Ed25519-signed requests (what routexec does), mint a keypair with
`POST /internal/users/$USERID/keypair` and follow the signature recipe in
[agent-guide.md §4b](agent-guide.md).

## 5. Feeding the market by hand (deterministic fills)

With any NATS reachable (e.g. `brew install nats-server && nats-server &`):

```bash
NS=$(( $(date +%s) * 1000000000 ))   # timestamps are NANOSECONDS
nats pub market.orderbook.nobitex_spot \
  "{\"S\":\"nobitex_spot\",\"s\":\"BTC-IRT\",\"a\":[[\"103300000000\",\"0.5\"]],\"b\":[[\"103000000000\",\"0.4\"]],\"ts\":$NS}"
nats pub market.trade.nobitex_spot \
  "{\"S\":\"nobitex_spot\",\"s\":\"BTC-IRT\",\"t\":\"buy\",\"p\":\"103100000000\",\"v\":\"0.01\",\"ts\":$NS}"
```
Now limit orders cross against your book, stats/candles populate, and the WS
streams push. This is exactly what market-data-collector publishes.

## 6. Configuration

`config/config.yaml`, every key overridable via env: prefix `NOBITEX_`,
nesting with `_` (e.g. `NOBITEX_DATABASE_HOST`, `NOBITEX_FEES_TAKER`).
The binary also accepts `--config /path/to/config.yaml` and the `CONFIG_PATH`
env var (how `svc.sh` launches it). A local `.env` (copy `.env.template`) is
auto-loaded and exported by the `Makefile`, so its vars reach `make run`/`make
compose-up` without extra wiring.

Keys you'll actually touch:

| Key | Default | Meaning |
|---|---|---|
| `server.host` / `server.port` | `127.0.0.1` / `9110` | REST bind |
| `server.log_bodies` | `true` | log full request/response bodies (verbose stub-style tracing) |
| `database.enabled` + `database.*` | on, `127.0.0.1:4000` | TiDB; unreachable → in-memory fallback |
| `cache.enabled` + `cache.addr` | on, `127.0.0.1:6379` | Dragonfly; fallback → in-memory |
| `nats.enabled` + `nats.url` | on, `nats://127.0.0.1:4222` | market feed; fallback → no feed |
| `nats.username` / `nats.password` | `""` / `""` | optional NATS auth; must be set together (both empty = no auth), else boot fails validation |
| `fees.taker` / `fees.maker` | `0.0025` | fee fraction, charged on the received asset |
| `market.fallback_fill_delay` | `200ms` | age before a liquidity-less market order fallback-fills |
| `market.match_interval` | `250ms` | sweeper cadence (resting fills, stop triggers, fallbacks) |
| `market.fallback_price` | `"50000000000"` | placeholder fill price when zero market data; `"0"` = cancel instead |
| `auth.timestamp_tolerance_seconds` | `0` (off) | Ed25519 timestamp freshness window; set e.g. `60` on shared hosts |
| `ws.enabled` / `ws.port` | on / `9111` | WebSocket server |

## 7. Testing

```bash
make test        # unit + HTTP e2e, with coverage
make test-race   # race detector (the suite is race-clean)
make bench       # matching/order-placement benchmarks
make vet
```

Layout: table-driven unit tests live next to their packages
(`internal/domain/money`, `symbols`, `auth` incl. the routexec byte-compat
interop test, `matching`, `feed`, `ws`); balance/fee/lifecycle regression tests
in `internal/trading/service_test.go`; a full in-process HTTP e2e in
`test/e2e/` (spins the real Fiber app on the memory store — no sockets, no infra).

Migrations against a real TiDB: `make migrate-up` / `migrate-status` /
`migrate-down` (also applied automatically at server boot).

## 8. Wiring routexec at the mock

Opt-in (don't change the local-dev default):
```yaml
# routexec config — sources:
nobitex_spot:
  enabled: true
  base_url: "http://127.0.0.1:9110"
  ws_base_url: "ws://127.0.0.1:9111/connection/websocket"
```
```bash
# routexec .env — from POST /internal/users/<id>/keypair:
SOURCES_NOBITEX_SPOT_API_KEY=<publicKey>
SOURCES_NOBITEX_SPOT_SECRET_KEY=<privateKey>
```
Remember to top up the user's `rls`/`usdt`/base balances first, or every order
comes back `OverValueOrder`.

## 9. Troubleshooting

| Symptom | Cause / fix |
|---|---|
| `{"detail":"اطلاعات برای اعتبارسنجی ارسال نشده است."}` | Missing/invalid auth. Token header is `Authorization: Token <t>`; for signatures check the message construction (`<ts><METHOD><path><body>`, path without query/host) and that the key is registered (mint via `/internal/.../keypair`). |
| `OverValueOrder` on every order | Wallet not funded, or funded in Toman instead of RIALS (×10), or funds blocked by resting orders (`activeBalance`). |
| Public endpoints return empty books/zero stats | No NATS feed. Start NATS + market-data-collector, or hand-publish (§5). The shape is still valid — clients shouldn't crash. |
| Market order stuck `Active` for ~half a second then fills at `50000000000` | That's the fallback path (no book liquidity). Feed a book for realistic fills, or tune `market.fallback_price`/`fallback_fill_delay`. |
| Market order ends `Canceled` you didn't cancel | Fallback fill couldn't be covered by the balance, or `fallback_price: "0"` with no last-trade price. The log line `fill aborted, canceling order` has the cause. |
| `store: TiDB unreachable, falling back to in-memory` in local-dev | `docker compose up -d tidb` in local-dev first; TiDB takes ~30s to accept connections. |
| Everything vanished after restart | You were on the in-memory fallback. Check the boot log for `store: TiDB`. |
| Windows/host can't reach it | Default bind is `127.0.0.1`. Set `NOBITEX_SERVER_HOST=0.0.0.0` — and remember `/internal/*` is then open to that network. |
| Amount rejected with `AmountTooLow`/`InvalidOrderPrice` despite looking valid | Decimal strings are capped at 40 chars, exponent notation (`1e5`) is rejected, values must be strictly positive. |

## 10. Repo layout (where to change what)

```
cmd/server, cmd/migrate         entrypoints
internal/config                 config keys + defaults
internal/domain/{money,symbols,entities}   units rule, symbol forms, model
internal/auth                   Ed25519 + tokens
internal/transport/http/...     Fiber routes/middleware/wire shapes
internal/marketdata             book/trades/stats/candles store
internal/feed + messaging/nats  NATS → marketdata
internal/matching               pure matcher      internal/trading  lifecycle/balances/sweeper
internal/repos/{tidb,memory}    persistence       internal/cache/{dragonfly,memory}
internal/ws                     WebSocket         migrations/tidb   goose SQL
test/e2e                        HTTP end-to-end
```
