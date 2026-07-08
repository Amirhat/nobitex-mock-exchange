# cmd/mock — standalone CSV-driven exchange

`cmd/mock` is the exact `cmd/server` API surface — same HTTP endpoints, same
WebSocket, same auth, same trading/matching engine, same error shapes — with
exactly one difference: **the price feed (orderbooks and trades per pair) comes
from CSV scenario files replayed on a loop instead of NATS.** Every external
dependency is replaced in-process: no TiDB, no DragonflyDB, no NATS, no Docker.

It exists to stress-test downstream services (routexec, dashboards, alerting)
against market conditions that are hard to reproduce on demand: silences, flash
crashes, bursts, crossed books, precision extremes.

## Running

```bash
go run ./cmd/mock                                  # scenarios/default, :9110 + :9111
go run ./cmd/mock --scenarios-folder ./my-scenarios
NOBITEX_SCENARIOS_FOLDER=./my-scenarios go run ./cmd/mock
make mock                                          # equivalent to the first line
```

Flags/precedence: `--scenarios-folder` > `NOBITEX_SCENARIOS_FOLDER` env >
`./scenarios/default`. Config flags (`--config-folder`, `--config-name`,
`--config`/`CONFIG_PATH`) and every `NOBITEX_*` env override work exactly as in
`cmd/server`; the `database`, `cache`, and `nats` connection settings are
**ignored** (the mock never dials out — only `nats.orderbook_subject`/
`nats.trade_subject` are still used, internally, as dispatch keys).

The whole scenario folder is validated before the server accepts traffic;
errors are reported as `file.csv:LINE: message` and abort startup with exit
code 1. The process runs until SIGINT/SIGTERM and then shuts down with the same
discipline as `cmd/server` (HTTP drain → sweeper quiesce → replay stop).

Everything else from the [developer guide](developer-guide.md) applies
unchanged: `/internal/*` admin endpoints for users/tokens/topups, both auth
schemes, order placement, the WebSocket on :9111.

## CSV scenario format

One file per market. The **filename names the market** in dash form:
`btc-irt.csv`, `btc-usdt.csv` (case-insensitive; `irt`/`rls` are aliases, so
`btc-irt.csv` and `btc-rls.csv` are the same market — defining both is a
startup error, as is any unknown market).

Required header, then one event per row:

```csv
t_ms,event,side,price,amount,bids,asks
0,book,,,,19000000000@0.5|18999000000@1.2,19001000000@0.4
250,trade,buy,19000500000,0.013,,
1000,health,down,,,,
30000,end,,,,,
```

| Column | Meaning |
|---|---|
| `t_ms` | Integer milliseconds since **loop start**. Non-decreasing. Equal values replay back-to-back in file order (bursts). |
| `event` | `book`, `trade`, `health`, or `end`. |
| `side` | `trade`: `buy`/`sell`. `health`: `up`/`down`. Empty otherwise. |
| `price`, `amount` | `trade` only. Plain positive decimals (no exponent notation, ≤64 chars). |
| `bids`, `asks` | `book` only. `price@amount` levels separated by `\|`, best level first. Empty column = empty side. Level amounts may be `0` (degenerate books); prices must be positive. |

- `#`-prefixed lines and blank lines are ignored.
- **Pricing convention**: a scenario file stands in for the collector's NATS
  wire, so for `*-irt` markets prices are written in **Toman** and the exchange
  serves them ×10 as rials (e.g. CSV `19003000000` → API `190030000000`), same
  as the live feed. Non-rial quotes (`*-usdt`) pass through verbatim.
- **Timing** is drift-free: each event fires at its absolute offset from the
  loop start, so emission latency never accumulates. Values are
  string-preserving (no float round-trip).
- `book` rows are full snapshots (they replace the book, exactly like the
  collector's wire format). `health` maps to the collector's book-health
  variant (`down` marks the book unhealthy until the next `up` or snapshot).
- `end` (optional, last row only) sets the **loop duration**, letting a
  scenario finish with silence. Without it, the loop restarts right after the
  last event. Loop duration must be > 0.
- Replay **loops forever**. Wall-clock timestamps (`ts`, book `lastUpdate`,
  trade times) are stamped at emission time, so replayed data always looks
  fresh. Day-stats and candles accumulate across loops for the process
  lifetime, exactly as they would under a live feed.

## Scenario catalog (`scenarios/default/`)

One market per stressor, so a single boot exercises everything concurrently —
point a consumer at whichever market matches the failure mode you're hunting.

| File | Market | Exercises |
|---|---|---|
| `btc-irt.csv` | BTC-IRT | **Calm baseline** — tight spread, steady updates every ~2.5s, ±0.05% drift. The control group. Loop 60s. |
| `eth-irt.csv` | ETH-IRT | **Price jumps + cascade** — +25% in a single snapshot, later a 4-step −8% cascade at 500ms intervals, then recovery. Jump detectors, sanity bounds, candle rollups. Loop 45s. |
| `usdt-irt.csv` | USDT-IRT | **Rapid bursts** — ~30 events inside 450ms surrounded by calm. Ingestion queues, debouncers, rate assumptions. Loop 30s. |
| `doge-irt.csv` | DOGE-IRT | **Silent gaps** — ~5s of nothing mid-loop, ~20.5s silent tail. Staleness detection, watchdogs, reconnect logic. Loop 34s. |
| `xrp-irt.csv` | XRP-IRT | **Thin/empty/refilling book** — one-sided books, a fully empty book, a zero-amount level, deep refill; trades print while a side is missing. Best-bid/ask readers, VWAP walkers. Loop 36s. |
| `sol-irt.csv` | SOL-IRT | **Degenerate spreads** — 20%-wide, crossed (bid > ask), and locked (bid = ask) books with prints inside/outside the spread. Spread/mid math, crossed-book guards. Loop 32s. |
| `shib-irt.csv` | SHIB-IRT | **Precision boundaries** — 13-decimal wire prices (12 decimals as served), 18-decimal amounts, a near-zero print (wire `0.0000000001` → served `0.000000001` rials), 15-digit quantities. Decimal parsing/rounding/display end to end. Loop 30s. |
| `ltc-irt.csv` | LTC-IRT | **Off-book prints + stale snapshots + health flap** — identical snapshots repeating, trades 33% above / 36% below the book, health `down` for 6s with no snapshots in between. Consistency checks, health handling. Loop 40s. |
| `trx-irt.csv` | TRX-IRT | **Flash crash + V-recovery** — −30%/−50%/−80%/−99% steps within ~1.7s, bid side evaporating mid-crash, stepped recovery. Circuit breakers, valuation math. Loop 36s. |
| `btc-usdt.csv` | BTC-USDT | **USDT-quoted baseline** — decimal prices on the non-rial path (no 10× rule; UDF candles are *not* divided by 10). Loop 48s. |

Remember the house precision rule: the CSVs carry wire-Toman for `*-irt`
markets, the API serves **rials** (×10) everywhere except
`/market/udf/history`, which serves Toman again (÷10).

## Pointing downstream services at it

Identical to the real server (see README “Integrating with routexec”): REST
base `http://127.0.0.1:9110`, WebSocket `ws://127.0.0.1:9111/connection/websocket`.
Mint users/tokens/keypairs and top up balances via `/internal/*`. Trading works
against the replayed books: market orders VWAP-fill along the CSV levels, limit
orders rest and the sweeper fills them when a replayed book crosses.

Because `cmd/mock` binds the same default ports as `cmd/server`, run only one
of them at a time — or override `NOBITEX_SERVER_PORT` / `NOBITEX_WS_PORT`.

## How it works (for maintainers)

`internal/replay` implements the same `nats.Broker` interface the live feed
consumes and synthesizes byte-equivalent collector wire payloads
(`{"S","s","a","b","ts"}` / `{"S","s","h","ts"}` / `{"S","s","t","p","v","ts"}`,
nanosecond `ts`). `cmd/mock` wires it in place of `nats.ConnectOrNoop` and uses
the in-memory store/cache directly; **everything downstream of the broker —
`internal/feed` decode, marketdata store, handlers, trading, WS — is the exact
code `cmd/server` runs.** No existing package was modified.

`cmd/mock/main.go` intentionally mirrors `cmd/server/main.go`; if you change
one wiring, change the other (both files say so in their doc comments).

Tests: `internal/replay` (parser validation, wire shapes, timing/loop/burst
semantics, lifecycle, a chain test through the real feed decoder into
marketdata) and `test/e2e/mock_*` (in-process parity with the server e2e
including exact balances after CSV-driven fills, plus a process-level test that
builds the real binary, boots it against the committed catalog, and asserts
clean SIGTERM/SIGINT shutdowns). The committed catalog itself is
parse-validated in CI by `TestCommittedCatalog`.
