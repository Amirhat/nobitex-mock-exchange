# nobitex-exchange — Implementation Status & Gap Analysis

Snapshot as of 2026-07-02 (post deep-review hardening pass, commit `ffa4acd`).
Legend: ✅ implemented & validated · 🟡 partial / approximation · ❌ not implemented.

---

## 1. Implemented (with how it was validated)

### Core platform
| Area | Status | Validation |
|---|---|---|
| Go service, Fiber v3, viper config (+env overrides, `--config`/`CONFIG_PATH`), zap logging, graceful shutdown with sweeper quiescing | ✅ | boots infra-less; SIGTERM smoke |
| TiDB persistence (`database/sql` + go-sql-driver, goose migrations embedded + CLI, auto-migrate on boot, `FOR UPDATE` wallet transactions, DSN timeouts) | ✅ | live round-trip against a `tiup playground` TiDB v8.5.5 |
| DragonflyDB cache client (go-redis/v9) | ✅ wired | connect+fallback tested; not yet used on a hot path (see gaps) |
| Graceful in-memory fallback for store/cache/feed — service always boots | ✅ | all three fallback paths exercised live |
| local-dev integration (svc.sh entry :9110, config, health probes `/health/live`) | ✅ | entry + config present (uncommitted in local-dev repo, pending review) |
| Docker (multi-stage Dockerfile, compose with NATS+Dragonfly) | ✅ built | compose not yet run (Docker down during dev) |

### Market data
| Area | Status | Validation |
|---|---|---|
| NATS feed: `market.orderbook.nobitex_spot` (snapshot + `h` health variant) and `market.trade.nobitex_spot`, ns timestamps, collector wire schema | ✅ | live NATS test + decode unit tests |
| Public endpoints: `/market/stats` (single + all), `/v3/orderbook/{sym}`+`all`, `/v2/depth` (string `lastUpdate`), `/v2/trades`, `/v2/options`, UDF `config/history/search/symbols` | ✅ | live smoke diffed against real-API fixtures |
| **Precision rule**: rials everywhere, Toman (÷10) only in UDF history | ✅ | verified against live apiv2.nobitex.ir (`usdt-rls` 1741100 vs 174110) + unit tests |
| Synthetic day-stats & OHLCV candles from observed trades (monotonic buckets) | ✅ | live + unit tests |

### Trading engine
| Area | Status | Validation |
|---|---|---|
| Order types: market (book VWAP), limit (fills at limit price), stop_market, stop_limit; immutable wire `execution` + persisted `Triggered` flag | ✅ | unit + live tests |
| Balance model: reserve (blocked) for resting orders, atomic debit-gated settlement, release on cancel, `OverValueOrder` prechecks for market orders | ✅ | regression tests for every minting/theft path found in review |
| Fees: 0.25% default, configurable, charged on the received asset (buy→base, sell→quote), exact per-trade proportional split (remainder to last fill) | ✅ | exact-arithmetic unit tests |
| Background sweeper: resting-limit fills, stop triggers, fallback fills (restart-safe, bounded contexts, shutdown-quiesced) | ✅ | unit + live smoke |
| Fallback fills at last-trade/configured price; cancel when uncovered or priceless | ✅ | live smoke (Canceled with zero balance; Done at placeholder when funded) |
| Endpoints: add / status / list / update-status / cancel-old / trades/list (+GET variants) | ✅ | e2e + live |
| Input hardening: decimal length cap (40), no exponent notation, strict positivity | ✅ | unit tests |

### Accounts & auth
| Area | Status | Validation |
|---|---|---|
| Token auth (`Authorization: Token`, case-insensitive keyword) | ✅ | live |
| Ed25519 auth — byte-compatible with routexec (`<ts><METHOD><path><body>`, url-base64, seed-derived key) | ✅ | interop unit test reproducing routexec's construction + live signed request |
| `/internal/*` admin: create user, keypair, token, balance increase/decrease | ✅ | live |
| Users/profile, wallets/list, wallets/balance, wallets/transactions/list | ✅ | e2e + live |
| API-key management (generate/list/delete) | ✅ | e2e |
| Exact envelopes: `{status:ok}`, `{status:failed,code,message}`, Persian 401 detail, HTML 404 | ✅ | fixtures + e2e |

### Quality
- **171 test functions across 29 files**, entire suite green under `-race`; `go vet` clean.
- **Core business logic at 100% statement coverage** (matching engine, fee
  calculations, wallet state transitions, reservation math, execution handling):
  `internal/matching`, `internal/trading`, `internal/domain/{money,symbols,entities}`,
  `internal/repos/memory` — plus `internal/repos/tidb` `Apply` (wallet transitions)
  at 100% via sqlmock fault injection. `internal/feed` and `internal/marketdata`
  also 100%. Whole module ≈85% (≈90% excluding `cmd` entrypoints).
- Test layers: exhaustive unit (every bound/zero/edge), integration (real TiDB via
  testcontainers or a live DSN — CRUD/precision, `FOR UPDATE` rollback,
  corrupt-balance abort, `triggered` column; live NATS round trip; WS
  connect/subscribe/push/keepalive/shutdown), full in-process HTTP E2E (complex
  journeys, all public + authed endpoints), chaos/concurrency (fault-injecting
  store, concurrent-placement balance conservation under `-race`, DB-timeout
  rollback on every `Apply` leg), and explicit unhappy paths (insufficient funds,
  invalid/tampered/unknown-key signatures, malformed JSON, missing/already-done
  orders). Run with `make test` / `make test-race` / `make test-integration` /
  `make cover`.
- Deep review by 3 independent agents (concurrency, money/persistence, API
  contract); all critical/major findings fixed with regression tests
  (commit `ffa4acd`), remainder documented below.

---

## 2. Partial / approximations (🟡)

| Item | State | Notes |
|---|---|---|
| WebSocket | 🟡 | Centrifugo-*style* (connect/subscribe/push, ping/pong keepalive, tracked conns) but not byte-exact Centrifuge protocol; public channels only; the `/auth/ws/token/` token is issued but not enforced; **no private order/trade channels**. routexec's WS path is disabled today, so nothing consumes this yet. |
| Dragonfly cache | 🟡 | Connected with fallback, but no endpoint reads through it yet — the in-memory marketdata store already serves hot paths. Becomes useful for multi-instance or persistence of last-known books across restarts. |
| Day-stats / OHLCV realism | 🟡 | Derived from feed data seen during process lifetime only; `dayOpen/High/Low` reset on restart; no historical backfill from TiDB (trades ARE persisted, so backfill is buildable). |
| `/v2/options`, UDF symbols metadata | 🟡 | Static plausible subset, not a live copy of production flags/precisions (`pricescale` hardcoded 100). |
| Order listing pagination | 🟡 | Fixed newest-first `LIMIT 100`; real API supports `page`/`pageSize` and more filters (`fromId`, date ranges). |
| Wallets list | 🟡 | Returns only wallets that exist (touched by topup/trade); real Nobitex returns every supported currency with zero balances. routexec tolerates this. |
| Settlement atomicity | 🟡 | Debit-gated with loud logging, but debit+credit+trade+order-update are separate store calls, not one DB transaction. A crash exactly between legs can still lose the credit (window is microseconds; acceptable for a mock — see recommendation R1). |
| Credit-leg failure handling | 🟡 | If the credit Apply fails after a successful debit (backend fault mid-settle), we log CRITICAL and finalize (prevents double-debit retry) rather than reconcile. |

---

## 3. Not implemented (❌)

**Excluded by spec (intentional):** withdrawals (fiat/crypto), address book,
secure withdrawal mode, security settings, referral program, login (get token),
logout (burn token), margin/futures/leverage — spot only.

**In-scope-adjacent but missing:**
| Item | Impact |
|---|---|
| `SmallOrder` (min-notional) rejection | Mock accepts dust orders prod would reject; routexec's `ErrNotionalConditionNotMet` mapping untestable. |
| `MarketClosed` rejection | `isClosed` is always `false`; no way to simulate a closed market (routexec's `ErrMarketClosed` untestable). |
| `AmountTooHigh` / per-market lot-size & price-precision rules | Any positive amount ≤40 chars accepted; real venue enforces per-market steps. |
| OCO orders, `mode` (default/oco), order modification | Not modeled. |
| Rate limiting | Explicitly excluded by spec (real venue: 300/10min on add, etc.). Nothing simulates 429s or `TooManyRequests`. |
| Maker fills / maker-taker distinction | Everything records `isMaker:false` with the taker rate; resting orders filled by the book are economically maker. |
| Self-fill liquidity consumption | Fills never consume book depth (snapshots are authoritative from the feed), so two agents can both buy the same displayed liquidity. |
| Replay protection by default | Ed25519 timestamp tolerance defaults to 0 (off) and there's no nonce cache even when on. Fine for localhost; enable the tolerance on shared hosts. |
| `/internal/*` authentication | Deliberately open; mitigated by the 127.0.0.1 default bind. |
| Historical UDF backfill, deposit-address/deposit simulation, notification/announcement endpoints | Not present. |

---

## 4. Recommended future work (priority-ordered)

**R1 — Transactional settlement (robustness).** Wrap debit+credit+trades+order
update in a single store transaction (`Store.WithTx(func(Store) error)`), both
backends. Closes the remaining crash-window and removes the CRITICAL-log
compensation paths.

**R2 — Market rules engine (fidelity).** Per-market config (min notional →
`SmallOrder`, amount/price precision steps → `AmountTooLow/InvalidOrderPrice`,
`isClosed` → `MarketClosed`) plus an `/internal/markets/...` toggle. This makes
every routexec error-mapping branch testable — the main fidelity gap left.

**R3 — Failure-injection admin API (testability).** `/internal/chaos`: force
error codes per endpoint, inject latency, drop N requests, force 429s. Turns
the mock into a proper resilience-testing harness for routexec's
throttler/breaker logic.

**R4 — Private WebSocket channels.** `private:orders#<param>` /
`private:trades#<param>` pushing user order-state transitions — required the day
routexec re-enables its WS path (the commented-out code already names these
channels). Then enforce the ws token.

**R5 — Historical seeding & stats persistence.** On boot, rebuild day-stats and
candles from the trades already persisted in TiDB (and optionally seed from the
real API's public history) so restarts don't zero the public data.

**R6 — Testcontainers CI job. (DONE)** `make test-integration` now covers the
TiDB store (testcontainers or a live DSN) — migrations, CRUD/precision, the
`FOR UPDATE` Apply transaction with rollback + corrupt-balance abort, the
`triggered`-column round trip — plus a live NATS round trip. Remaining: run it
in CI on every push so parity bugs (like the missing-`execution`-column class)
are caught automatically.

**R7 — Smaller items.**
- Wallet ledger: record blocked-delta on reserve/release rows (auditability).
- Maker/taker: mark sweeper fills of resting orders as maker with `fees.maker`.
- Optional book-depletion mode (fills consume a local copy of the book until
  the next snapshot) for multi-agent scenarios.
- Startup identifier validation for `database.name` (backtick-quoted CREATE).
- Wallets list: enumerate all supported currencies with zero balances.
- Prometheus metrics + `/metrics` (house convention in sibling services).

---

## 5. Known deliberate divergences from real Nobitex

Documented choices, not bugs:
1. `order.market` always dash-form (`BTC-IRT`) — routexec's splitter requires it.
2. Limit orders fill at the limit price even when the book is better (keeps
   reservation arithmetic exact; slightly worse fills than a real venue).
3. Public data is empty (not erroring) when no feed exists.
4. `/internal/*` endpoints exist at all (test scaffolding).
5. Fallback fills at a configurable placeholder when zero market data exists
   (the old stub's laptop-friendly behavior, now balance-safe).
6. `dayChange` renders like the live API (`"1.1"`, not `"1.10"`); stats derived
   from observed data only.
