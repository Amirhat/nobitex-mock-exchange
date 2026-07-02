# nobitex-exchange — Integration Guide for AI Agents & Automated Systems

This document is the precise, machine-oriented contract for consuming the
`nobitex-exchange` mock. Every JSON shape below is exact. Base URLs (defaults):

- REST: `http://127.0.0.1:9110`
- WebSocket: `ws://127.0.0.1:9111/connection/websocket`

All request/response bodies are JSON (`Content-Type: application/json`; the
server also tolerates a missing content type and parses the raw body as JSON).

---

## 1. The unit rule (apply before anything else)

**Every monetary value is in RIALS (= 10 × Toman) for rial-quoted markets,
except the OHLCV endpoint `/market/udf/history`, which is in TOMAN.**

- If your reference price for BTC-IRT is 10,330,000,000 Toman, you must send
  and expect `"103300000000"` on every endpoint except UDF history, where the
  same price appears as the float `10330000000`.
- USDT-quoted markets have no conversion; values are plain USDT.
- Monetary values are **decimal strings** everywhere (except UDF history:
  floats). Never send exponent notation (`1e3` is rejected); max 40 characters.

## 2. Symbols

Three encodings exist; use the right one per context:

| Context | Form | Example |
|---|---|---|
| `srcCurrency`/`dstCurrency` fields | lowercase codes, Toman = `rls` (aliases `irt`, `toman` accepted) | `"btc"`, `"rls"` |
| Path/ticker (`/v3/orderbook/{sym}`, UDF `symbol=`) | concatenated uppercase, Toman = `IRT` | `BTCIRT`, `BTCUSDT` |
| `order.market` field, NATS payloads, stats iteration | dash uppercase | `BTC-IRT` |
| `/market/stats` response map keys | dash lowercase, Toman = `rls` | `btc-rls` |

Supported bases: the full routexec set (btc, eth, usdt, xrp, doge, sol, … 111
codes — see `internal/domain/symbols/symbols.go`). Quotes: `rls`, `usdt`.

## 3. Bootstrap flow (do this first)

The `/internal/*` endpoints are unauthenticated test scaffolding (NOT part of
real Nobitex). Sequence:

```
POST /internal/users
  body: {"username":"agent1","email":"a@b.c","level":44}   (all optional)
  → 200 {"status":"ok","user":{"id":1,"uid":"<uuidv4>","username":"agent1","email":"a@b.c","level":44}}

POST /internal/users/1/token
  → 200 {"status":"ok","token":"<40-hex-chars>","userId":1}

POST /internal/users/1/keypair
  → 200 {"status":"ok","userId":1,
         "publicKey":"<url-base64 32-byte Ed25519 public key>",
         "privateKey":"<url-base64 32-byte Ed25519 seed>"}

POST /internal/wallets/increase          (also: /internal/wallets/decrease)
  body: {"user":1,"currency":"rls","amount":"100000000000"}   // RIALS!
  → 200 {"status":"ok","wallet":{"currency":"rls","balance":"100000000000",
         "blockedBalance":"0","activeBalance":"100000000000"}}
```

`publicKey` maps to routexec's `api_key` config; `privateKey` to `secret_key`.

## 4. Authentication (two mechanisms; either works on any authed route)

### 4a. Token
```
Authorization: Token <token>
```
(The `Token` keyword is case-insensitive.)

### 4b. Ed25519 signature (byte-compatible with routexec)
Headers:
```
Nobitex-Key:       <publicKey from keypair, url-base64>
Nobitex-Timestamp: <unix seconds, e.g. 1782914900>
Nobitex-Signature: <url-base64 signature>
```
Signature construction (exact):
```
message   = "<timestamp><METHOD><path><body>"     // plain concatenation
            // METHOD uppercase ("GET"/"POST"), path WITH leading slash and
            // WITHOUT host or query string, body = raw bytes ("" for GET)
privateKey = ed25519.NewKeyFromSeed(base64url_decode(privateKeySeed))
signature  = base64url_encode(ed25519.Sign(privateKey, message))
```
Example message for a GET: `1782914900GET/users/wallets/list`.

By default the timestamp freshness check is OFF (`auth.timestamp_tolerance_seconds: 0`)
so replay is possible — this is a dev convenience; see the developer guide to
enable it.

**Failure shape** — missing/invalid credentials return exactly:
```
HTTP 401  {"detail":"اطلاعات برای اعتبارسنجی ارسال نشده است."}
```

## 5. Response envelopes

- Success: `HTTP 200` `{"status":"ok", ...payload}`
- Business error: `HTTP 4xx` `{"status":"failed","code":"<Code>","message":"<text>"}`
- Unauthenticated: the 401 detail body above.
- Unknown route: `HTTP 404` with an HTML "Not Found" page (Django-style), NOT JSON.

Error codes you must handle on trading routes: `OverValueOrder` (insufficient
balance), `InvalidOrderPrice`, `InvalidOrderType`, `InvalidCurrency`,
`AmountTooLow`, `OrderNotFound`, `OrderAlreadyDone`, `InvalidOrderStatus`,
`ParseError`, `InternalError` (HTTP 500).

## 6. Trading endpoints (auth required)

### POST /market/orders/add
```json
{"type":"buy","execution":"limit","srcCurrency":"btc","dstCurrency":"rls",
 "amount":"0.001","price":"103300000000"}
```
- `type`: `buy` | `sell` (lowercase)
- `execution`: `market` | `limit` | `stop_market` | `stop_limit` (lowercase;
  omitted → `limit`)
- `price`: required for `limit`/`stop_limit`
- `stopPrice` (alias `param1`): required for `stop_market`/`stop_limit`
- optional `clientOrderId`

Response (order object shape used by add/status/list):
```json
{"status":"ok","order":{
  "id": 1,
  "type": "buy",
  "execution": "Limit",              // CamelCase: Market|Limit|StopMarket|StopLimit
  "tradeType": "spot",
  "srcCurrency": "btc",
  "dstCurrency": "rls",
  "market": "BTC-IRT",               // always dash form
  "price": "103300000000",           // literal "market" for market/stop_market
  "amount": "0.001",
  "matchedAmount": "0.001",
  "unmatchedAmount": "0",
  "totalPrice": "103300000",         // filled notional (quote)
  "totalOrderPrice": "103300000",    // ordered notional
  "averagePrice": "103300000000",
  "fee": "0.0000025",                // in the RECEIVED asset (see §8)
  "status": "Done",                  // Active | Done | Canceled
  "partial": false,
  "param1": "100",                   // only for stop orders (stop price)
  "user": "1",
  "created_at": "2026-07-02T08:52:49.123456+00:00"
}}
```
`execution` always reports what was PLACED — a fired stop order keeps
`StopMarket`/`StopLimit` on the wire. `created_at` layout:
`2006-01-02T15:04:05.999999-07:00` (UTC offset `+00:00`, microseconds trimmed
of trailing zeros).

### POST /market/orders/status
`{"id":1}` → `{"status":"ok","order":{...}}`. Unknown/foreign id → 404
`OrderNotFound`. Backend fault → 500 `InternalError`.

### GET|POST /market/orders/list
Filters via query params or JSON body: `status` (`open`/`done`/`canceled`),
`srcCurrency`, `dstCurrency`. Returns newest-first, max 100:
`{"status":"ok","orders":[{...order},...]}`

### POST /market/orders/update-status  (cancel)
`{"order":1,"status":"canceled"}` → `{"status":"ok","updatedStatus":"Canceled"}`.
Canceling a `Done` order → 400 `OrderAlreadyDone`. Canceling an already
canceled order is idempotent (200 ok).

### POST /market/orders/cancel-old  (mass cancel)
`{"srcCurrency":"btc","dstCurrency":"rls"}` (both optional; empty = all
markets) → `{"status":"ok","canceledCount":3}`

### GET|POST /market/trades/list
Filters `srcCurrency`/`dstCurrency`. Newest-first, max 100:
```json
{"status":"ok","trades":[{
  "id":1,"orderId":1,"srcCurrency":"btc","dstCurrency":"rls","market":"BTC-IRT",
  "type":"buy","price":"103300000000","amount":"0.001","total":"103300000",
  "fee":"0.0000025","feeCurrency":"btc","isMaker":false,
  "timestamp":"2026-07-02T08:52:49.123456+00:00"}]}
```

## 7. Order lifecycle semantics (expected behaviors)

The internal orderbook is fed by real Nobitex data republished on NATS
(`market.orderbook.nobitex_spot`, `market.trade.nobitex_spot`). Matching runs
against that book; **your fills do not consume book liquidity** (snapshots are
authoritative from the feed).

| Order | Immediate behavior | Deferred behavior (background sweeper, every `match_interval` = 250ms) |
|---|---|---|
| market | Fills at book VWAP if liquidity exists → `Done` (`partial:true` if book was thin). Balance is prechecked → `OverValueOrder` if uncovered. | If NO liquidity: rests `Active`; once older than `fallback_fill_delay` (200ms) it fills at the last trade price, else the configured `fallback_price`; if no usable price or uncovered balance → `Canceled`. |
| limit | If crossable, fills **at the limit price** → `Done`; else rests `Active` with funds blocked (buy: `price*amount` quote; sell: `amount` base). | Re-matched each sweep; fills when the book crosses. |
| stop_market / stop_limit | Rests `Active` with funds blocked (stop_market buys reserve `stopPrice*amount`). | Triggers when last trade price crosses `stopPrice` (buy: ≥, sell: ≤), then behaves as market/limit. `execution` on the wire never changes; stop_market reservations are released at trigger and the fill debits free balance. |

Balance model: `balance` (total), `blockedBalance` (reserved by resting
orders), `activeBalance = balance - blocked`. Fills debit/credit atomically;
cancel releases the unfilled remainder of the reservation.

## 8. Fees

Rate: configurable, default `0.0025` (0.25%), taken **from the asset you
receive**:
- buy 0.001 BTC → you receive `0.001 - 0.001*0.0025 = 0.0009975` BTC; the quote
  debit is exactly `price*amount` (no fee added on top).
- sell 0.001 BTC at 103,000,000,000 → base debit `0.001`; you receive
  `103000000 - 257500 = 102742500` rials.

`order.fee` accumulates in the received asset; each trade row carries its
proportional share (`feeCurrency` tells you the asset).

## 9. Public market data (no auth)

### GET /market/stats?srcCurrency=btc&dstCurrency=rls  (omit both = all markets)
```json
{"status":"ok","stats":{"btc-rls":{"isClosed":false,"bestSell":"103300000000",
 "bestBuy":"103000000000","volumeSrc":"0.03","volumeDst":"3096000000",
 "latest":"103250000000","mark":"103250000000","dayLow":"103100000000",
 "dayHigh":"103250000000","dayOpen":"103100000000","dayClose":"103250000000",
 "dayChange":"0.15"}},"global":{"binance":{}}}
```
Unknown currency → 400 `{"status":"failed","code":"InvalidCurrency","message":"The symbol \"zzz\" is not a valid currency."}`

### GET /v3/orderbook/BTCIRT   (and /v3/orderbook/all)
```json
{"status":"ok","lastUpdate":1782920687000,"lastTradePrice":"103250000000",
 "bids":[["103000000000","0.4"],...],"asks":[["103300000000","0.5"],...]}
```
`lastUpdate` is ms epoch (number). Bids descending, asks ascending, levels are
`[price, quantity]` string pairs. `/all` nests each market under its ticker key.

### GET /v2/depth/BTCIRT
Same levels; **`lastUpdate` is a STRING** here (real Nobitex quirk):
`{"status":"ok","lastUpdate":"1782920687000","bids":[...],"asks":[...]}`

### GET /v2/trades/BTCIRT
`{"status":"ok","trades":[{"time":1782920687000,"price":"103250000000","volume":"0.02","type":"sell"},...]}`
Newest first, max 100. `time` ms epoch, `type` = taker side.

### GET /market/udf/history?symbol=BTCIRT&resolution=60&from=<unix>&to=<unix>
**TOMAN, floats** (the only such endpoint):
`{"s":"ok","t":[1782918000],"o":[10310000000],"h":[10325000000],"l":[10310000000],"c":[10325000000],"v":[0.03]}`
Empty range → `{"s":"no_data"}`. Resolutions: 1,5,15,30,60,180,240,360,720,D/1D,2D,3D.
Also: `/market/udf/config`, `/market/udf/search?query=`, `/market/udf/symbols?symbol=`.

### GET /v2/options — static feature flags. GET /check, /health/live, /health/ready — health.

Data caveat: stats/candles are synthesized from feed data observed during THIS
process lifetime (no historical seeding). With NATS down, public data is empty
(`bids:[]`, stats zeroed) but the API shape is intact.

## 10. WebSocket (best-effort Centrifugo-style)

Connect to `ws://host:9111/connection/websocket`, then:

```
→ {"id":1,"connect":{}}
← {"id":1,"connect":{"client":"mock-1","version":"nobitex-mock","ping":25}}
→ {"id":2,"subscribe":{"channel":"public:orderbook-BTCIRT"}}
← {"id":2,"subscribe":{"recoverable":false,"positioned":false}}
← {"push":{"channel":"public:orderbook-BTCIRT","pub":{"data":{
     "lastUpdate":1782920687000,"lastTradePrice":"103250000000",
     "bids":[["103000000000","0.4"]],"asks":[["103300000000","0.5"]]}}}}
```
Channels: `public:orderbook-<TICKER>` (snapshot every 500ms) and
`public:trades-<TICKER>` (each new trade once, shape
`{"time":...,"price":"...","volume":"...","type":"buy|sell"}`). The `public:`
prefix is optional. Empty-object frames (`{}`) are Centrifugo pings — echo them.
The server pings every 25s; reply pong (standard WS auto-reply) or be
disconnected after ~75s. This is an approximation of Centrifugo, not
byte-exact; private channels are not implemented.

`GET /auth/ws/token/` (auth) → `{"status":"ok","token":"<hex>"}` — mirrors the
real endpoint; the mock's WS does not currently require the token.

## 11. Recipes

**Complete signed trading round trip (pseudocode):**
```python
u   = post("/internal/users", {}).user
kp  = post(f"/internal/users/{u.id}/keypair", {})
post("/internal/wallets/increase", {"user":u.id,"currency":"rls","amount":"100000000000"})

body = '{"type":"buy","execution":"limit","srcCurrency":"btc","dstCurrency":"rls","amount":"0.001","price":"103300000000"}'
ts   = now_unix()
sig  = b64url(ed25519_sign(seed=b64url_dec(kp.privateKey),
                           msg=f"{ts}POST/market/orders/add{body}"))
r = post("/market/orders/add", body, headers={
      "Nobitex-Key": kp.publicKey, "Nobitex-Timestamp": str(ts),
      "Nobitex-Signature": sig})
assert r.status == "ok"
if r.order.status == "Active":       # resting: poll status
    poll("/market/orders/status", {"id": r.order.id}, until="Done|Canceled")
```

**Determinism tips for test harnesses:**
- To control fills exactly, publish your own book to NATS subject
  `market.orderbook.nobitex_spot` with payload
  `{"S":"nobitex_spot","s":"BTC-IRT","a":[["<px>","<qty>"],...],"b":[...],"ts":<ns>}`
  and trades to `market.trade.nobitex_spot` with
  `{"S":"nobitex_spot","s":"BTC-IRT","t":"buy","p":"<px>","v":"<qty>","ts":<ns>}` (ts in NANOSECONDS).
- With no NATS at all, market orders resolve via the fallback path in
  `fallback_fill_delay + match_interval` (~450ms default): plan polling accordingly.
- The mock is stateless-friendly: with TiDB disabled, restarting wipes everything.
