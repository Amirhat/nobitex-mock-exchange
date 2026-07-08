# nobitex-exchange

A production-grade, high-fidelity **mock of the Nobitex spot exchange API**
(`https://apiv2.nobitex.ir`). It behaves byte-compatibly with the real API for the
implemented endpoints so it can stand in for Nobitex when developing and testing
[`routexec`](../routexec) (which places/queries/cancels orders and reads wallets)
and [`market-data-collector`](../market-data-collector) (whose NATS market-data
feed this service consumes).

It is a fuller sibling of the minimal single-file [`nobitex-mock`](../nobitex-mock)
stub: it adds TiDB persistence, a Dragonfly cache, a NATS-fed internal orderbook,
a real matching engine, both Nobitex auth schemes, and the full public + private +
trading surface — while keeping the stub's laptop-friendliness via graceful
in-memory fallbacks.

**Documentation:**
- [docs/agent-guide.md](docs/agent-guide.md) — exact wire contract for AI agents
  / automated integrators (JSON shapes, signature recipe, WS frames, behaviors).
- [docs/developer-guide.md](docs/developer-guide.md) — setup, run modes, config,
  testing, troubleshooting for humans.
- [docs/implementation-status.md](docs/implementation-status.md) — what's
  implemented/partial/missing + recommended future work.

---

## The precision rule (read this first)

Everywhere **except OHLCV candles**, Nobitex expresses IRT (Toman) as **RLS
(Rials) = 10× the Toman value**. This service keeps every monetary value in the
canonical **Rials** form internally and on the wire, and only divides by 10 when
rendering OHLCV.

| Endpoint | Unit | Example (USDT) |
|---|---|---|
| `/market/stats`, orderbook, trades, orders, wallets | **Rials** | `bestBuy = "1741100"` |
| `/market/udf/history` (OHLCV) | **Toman** | `close = 174110` |

`routexec` mirrors this: it sends `srcCurrency`/`dstCurrency` **lowercase** with
`irt → rls` and multiplies rial prices/amounts by 10, so the mock and routexec
agree on rials everywhere but OHLCV.

---

## Quick start (no infrastructure)

```bash
make run          # or: make dev
# server on :9110 (REST) and :9111 (WebSocket)
```

With TiDB / Dragonfly / NATS unreachable, the service logs a warning and falls
back to in-memory implementations, so it always boots. Public market data is
empty until a NATS feed exists; trading still works (market orders self-fill at
the last price after a short delay, like the old stub).

Smoke test:

```bash
curl localhost:9110/check
# create a user, mint a token, top up, place an order:
UID=$(curl -s -XPOST localhost:9110/internal/users -d '{"username":"alice"}' | jq -r .user.id)
TOK=$(curl -s -XPOST localhost:9110/internal/users/$UID/token | jq -r .token)
curl -s -XPOST localhost:9110/internal/wallets/increase -d "{\"user\":$UID,\"currency\":\"rls\",\"amount\":\"100000000000\"}"
curl -s -XPOST localhost:9110/market/orders/add -H "Authorization: Token $TOK" \
  -d '{"type":"buy","execution":"market","srcCurrency":"btc","dstCurrency":"rls","amount":"0.001"}'
```

## Standalone mock with CSV price feeds (`cmd/mock`)

Need live-looking market data with **zero** infrastructure? `cmd/mock` is the
identical API surface with the NATS feed swapped for CSV scenario replay —
orderbooks and trades per pair are read from `scenarios/default/` (or any
folder), replayed on a realistic schedule, and looped forever:

```bash
make mock          # or: go run ./cmd/mock --scenarios-folder ./scenarios/default
```

The committed catalog covers calm baselines plus adversarial cases (silences,
flash crashes, bursts, crossed/empty books, precision extremes) for
stress-testing downstream consumers. CSV format spec, scenario catalog, and
details: [docs/mock-guide.md](docs/mock-guide.md).

---

## Endpoints

### Public market data (no auth)
- `GET /market/stats?srcCurrency=&dstCurrency=` (all markets if omitted)
- `GET /v3/orderbook/{symbol}` and `/v3/orderbook/all`
- `GET /v2/depth/{symbol}` (`lastUpdate` is a string here — Nobitex quirk)
- `GET /v2/trades/{symbol}`
- `GET /market/udf/config`, `/market/udf/history` (**Toman**), `/market/udf/search`, `/market/udf/symbols`
- `GET /v2/options`

Symbols accept both ticker (`BTCIRT`) and dash (`BTC-IRT`) forms.

### User data (auth)
- `GET /users/profile`
- `GET /users/wallets/list`
- `POST /users/wallets/balance` `{ "currency": "btc" }`
- `GET|POST /users/wallets/transactions/list`

### Spot trading (auth)
- `POST /market/orders/add`
- `POST /market/orders/status` `{ "id": 123 }`
- `GET|POST /market/orders/list`
- `POST /market/orders/update-status` `{ "order": 123, "status": "canceled" }`
- `POST /market/orders/cancel-old` (mass cancel)
- `GET|POST /market/trades/list`

### API-key management (auth)
- `POST /users/api-keys/generate`, `GET /users/api-keys/list`, `POST /users/api-keys/delete`

### Internal admin (NO auth, `/internal/*` — not part of real Nobitex)
- `POST /internal/users` → `{ user: { id, uid, username, ... } }`
- `POST /internal/users/{id}/keypair` → `{ publicKey, privateKey }` (Ed25519, url-base64)
- `POST /internal/users/{id}/token` → `{ token }`
- `POST /internal/wallets/increase` / `POST /internal/wallets/decrease` `{ user, currency, amount }`

`amount` is in the **stored unit** — for rial markets that means **Rials**.

### WebSocket (best-effort)
- `GET /auth/ws/token/` (auth) mints a WS token.
- `ws://<host>:9111/connection/websocket` — a Centrifugo-*style* stream. Send
  `{"id":1,"connect":{}}` then `{"id":2,"subscribe":{"channel":"public:orderbook-BTCIRT"}}`
  (also `trade-<TICKER>`). This is an approximation of the Centrifugo protocol,
  not a byte-exact reimplementation; routexec's WS path is currently disabled.

Excluded per spec: withdrawals, address book, secure-withdrawal, security
settings, referral, login/get-token, logout/burn-token. Spot only.

---

## Authentication

Both real mechanisms are implemented; either satisfies an authed route.

1. **Token** — `Authorization: Token <token>`.
2. **Ed25519 signature** (byte-compatible with routexec):
   - `Nobitex-Key`: url-base64 of the 32-byte Ed25519 public key.
   - `Nobitex-Timestamp`: unix seconds.
   - `Nobitex-Signature`: url-base64 of `Ed25519.Sign(priv, "<ts><METHOD><path><body>")`.
   - The client's `secret_key` is url-base64 of the 32-byte seed
     (`ed25519.NewKeyFromSeed`). This is exactly what
     `/internal/users/{id}/keypair` returns as `privateKey`.

Set `auth.timestamp_tolerance_seconds > 0` to enforce clock-skew freshness (0 = off).

---

## Fees

Configurable (`fees.taker`, default `0.0025` = 0.25%). The fee is taken from the
asset the trader **receives** (real Nobitex behaviour): **buy** fills pay the fee
in the base/src asset, **sell** fills pay it in the quote/dst asset.

> Note: the build spec phrases this as "buy → quote, sell → base". That phrasing
> is inconsistent with real Nobitex and with routexec balance sizing (it would
> require extra balance to place an order), so this mock follows real Nobitex.
> Change `fees.*` for the rate; the side is fixed to the received asset.

Limit orders fill at their **limit price**; market orders fill at the book
**VWAP**. Resting limit orders and stop orders are filled/triggered by a
background sweeper as the live book moves.

---

## Running with TiDB + Dragonfly + NATS

### Via local-dev (real TiDB)
The service is registered in [`local-dev`](../../local-dev):

```bash
cd ../../local-dev
docker compose up -d tidb dragonfly nats     # bring up infra
./scripts/svc.sh start market-data-collector # optional: real market feed
./scripts/svc.sh start nobitex-exchange       # config: configs/nobitex-exchange/config.yaml
```

The schema is created and migrated automatically on first boot (embedded goose
migrations). To run migrations manually: `make migrate-up`.

### Via the bundled compose (full stack: TiDB + NATS + Dragonfly + the mock)
```bash
cp .env.template .env      # then fill in the credentials
make compose-up            # deployments/docker/docker-compose.yml
```
The compose file now brings up a real persistence stack: single-node **TiDB**
(`unistore` — no separate PD+TiKV cluster needed), **NATS** (JetStream, with
username/password auth), **Dragonfly**, and the mock, all on a private bridge
network. Credentials are read from `.env` (the `Makefile` auto-loads it), so the
file must exist before `make compose-up`:

```
NOBITEX_DATABASE_USERNAME=<string>
NOBITEX_DATABASE_PASSWORD=<string>
NOBITEX_NATS_USERNAME=<string>
NOBITEX_NATS_PASSWORD=<string>
```

There is still no market-data-collector in this compose, so public market data
is empty until you feed NATS (see the developer guide); trading works via the
fallback path.

### Configuration
`config/config.yaml`, overridable by env vars (`NOBITEX_` prefix, `_` separators):
`NOBITEX_SERVER_PORT`, `NOBITEX_DATABASE_HOST`, `NOBITEX_DATABASE_ENABLED`,
`NOBITEX_CACHE_ADDR`, `NOBITEX_NATS_URL`, `NOBITEX_NATS_USERNAME`,
`NOBITEX_NATS_PASSWORD`, `NOBITEX_FEES_TAKER`, … Each infra section has an
`enabled` flag; a disabled or unreachable backend falls back to in-memory. NATS
`username`/`password` are optional but must be set together (auth off if both
empty).

---

## Integrating with routexec

Point routexec's `nobitex_spot` source at the mock (opt-in — do not change the
local-dev default):

```yaml
# routexec config
sources:
  nobitex_spot:
    enabled: true
    base_url: "http://127.0.0.1:9110"
    ws_base_url: "ws://127.0.0.1:9111/connection/websocket"
```

```bash
# routexec .env — mint these from the mock:
#   kp=$(curl -s -XPOST localhost:9110/internal/users/$UID/keypair)
SOURCES_NOBITEX_SPOT_API_KEY=<publicKey>
SOURCES_NOBITEX_SPOT_SECRET_KEY=<privateKey>
```

Because market data comes from the same NATS subjects the collector publishes,
running both `market-data-collector` and `nobitex-exchange` in local-dev gives
routexec a consistent, real-data-backed view.

---

## Testing

```bash
make test        # unit + e2e + golden shapes
make test-race   # race detector
make bench       # matching / order-placement benchmarks
```

Coverage highlights: money precision (incl. the ÷10 OHLCV rule), symbol
encodings, **Ed25519 sign/verify interop with routexec's exact construction**,
matching (market/limit/stop, partial fills, VWAP), trading balance + fee math,
feed decode (incl. the orderbook health variant), the WebSocket stream, and a
full in-memory HTTP e2e (`test/e2e`).

---

## Project layout

```
cmd/{server,mock,migrate}     entrypoints (mock = CSV-replay feed, no infra)
internal/config               viper config + env overrides
internal/domain/{money,symbols,entities}
internal/auth                 Ed25519 sign/verify, keypair/token/uid gen
internal/repos/{tidb,memory}  Store impls (database/sql + goose ; in-memory)
internal/cache/{dragonfly,memory}
internal/messaging/nats       core NATS broker (+ noop)
internal/replay               CSV scenario replay broker (cmd/mock feed)
internal/feed                 NATS -> marketdata decode
internal/marketdata           in-memory book/trades/stats/candles
internal/matching             pure book-walking matcher
internal/trading              order lifecycle, balances, fees, sweeper
internal/ws                   Centrifugo-style WebSocket
internal/transport/http/...   Fiber server, middleware, handlers
migrations/tidb               goose SQL
test/e2e                      full HTTP e2e
```

## Known divergences from real Nobitex (deliberate)
- `order.market` is emitted in dash form (`BTC-IRT`) so routexec's `-` splitter
  works; real Nobitex sometimes returns concatenated forms per endpoint.
- Synthetic day-stats and OHLCV are derived from observed feed data over the
  process lifetime (no historical seeding), so values are realistic in shape but
  not identical to production history.
- WebSocket is a Centrifugo approximation, not byte-exact.
