package trading

import (
	"context"
	"testing"
	"time"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/marketdata"
	"nobitex-exchange/internal/repos"
	"nobitex-exchange/internal/repos/memory"

	"go.uber.org/zap"
)

func stopReq(side, exec, stop, price string) PlaceRequest {
	return PlaceRequest{UserID: userID, Type: side, Execution: exec,
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001", StopPrice: stop, Price: price}
}

func TestSweep_ListError(t *testing.T) {
	svc, fs, _, _ := setupFault(t)
	fs.failNext("order.list", 1)
	svc.sweep() // must not panic; logs and returns
}

func TestSweep_SkipsInvalidCurrencyOrder(t *testing.T) {
	svc, _, mem, _ := setupFault(t)
	// Insert an order with an unsupported market directly; sweep must skip it.
	bad := &entities.Order{UserID: userID, Type: "buy", Execution: entities.ExecutionLimit,
		SrcCurrency: "zzz", DstCurrency: "rls", Amount: money.MustFromString("1"),
		Price: money.MustFromString("1"), Status: entities.StatusActive}
	if err := mem.Orders().Create(bg(), bad); err != nil {
		t.Fatal(err)
	}
	svc.sweep() // skips the bad order without error
	got, _ := mem.Orders().Get(bg(), bad.ID)
	if got.Status != entities.StatusActive {
		t.Fatalf("bad order should be untouched, got %s", got.Status)
	}
}

func TestMaybeTriggerStop_NoBook(t *testing.T) {
	svc, _, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	// stop on a market with no book (ETH-IRT is not seeded)
	o, e := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "stop_limit",
		SrcCurrency: "eth", DstCurrency: "rls", Amount: "0.001", Price: "100", StopPrice: "100"})
	if e != nil {
		t.Fatal(e)
	}
	svc.sweep()
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Triggered {
		t.Fatal("no-book stop must not trigger")
	}
}

func TestMaybeTriggerStop_EmptyLastTradePrice(t *testing.T) {
	svc, _, mem, _ := setupFault(t) // BTC-IRT book seeded but NO trades -> LastTradePrice ""
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), stopReq("buy", "stop_market", "100", ""))
	svc.sweep()
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Triggered {
		t.Fatal("empty last-trade-price must not trigger")
	}
}

func TestMaybeTriggerStop_LastPriceNotPositive(t *testing.T) {
	svc, _, mem, md := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	md.ApplyTrade("BTC-IRT", "buy", "0", "1", time.Now().UnixNano()) // last price "0"
	o, _ := svc.PlaceOrder(bg(), stopReq("buy", "stop_market", "100", ""))
	svc.sweep()
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Triggered {
		t.Fatal("non-positive last price must not trigger")
	}
}

func TestMaybeTriggerStop_NotTriggeredYet(t *testing.T) {
	svc, _, mem, md := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	md.ApplyTrade("BTC-IRT", "buy", "5", "1", time.Now().UnixNano()) // last 50 rls (Toman wire x10) < stop 100
	o, _ := svc.PlaceOrder(bg(), stopReq("buy", "stop_market", "100", ""))
	svc.sweep()
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Triggered {
		t.Fatal("buy stop should not fire below stop price")
	}
}

func TestMaybeTriggerStop_SellTriggersBelow(t *testing.T) {
	svc, _, mem, md := setupFault(t)
	seed(t, mem, "btc", "1")
	md.ApplyTrade("BTC-IRT", "sell", "9", "1", time.Now().UnixNano()) // last 90 rls (Toman wire x10) <= stop 100
	o, _ := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "sell", Execution: "stop_market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001", StopPrice: "100"})
	svc.sweep()
	got, _ := mem.Orders().Get(bg(), o.ID)
	if !got.Triggered {
		t.Fatal("sell stop should fire at/below stop price")
	}
}

func TestStopMarketTrigger_ReleaseErrorKeepsUntriggered(t *testing.T) {
	svc, fs, mem, md := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), stopReq("buy", "stop_market", "100", ""))
	md.ApplyTrade("BTC-IRT", "buy", "15", "1", time.Now().UnixNano()) // 150 rls stored (Toman wire x10)
	fs.applyTypeFilter = entities.TxnRelease
	fs.failNext("wallet.apply", 1)
	svc.sweep()
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Triggered {
		t.Fatal("release failure must leave stop untriggered")
	}
	if memBlocked(t, mem, "rls") == "0" {
		t.Fatal("reservation should be intact after failed release")
	}
}

func TestStopMarketTrigger_UpdateErrorCancels(t *testing.T) {
	svc, fs, mem, md := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), stopReq("buy", "stop_market", "100", ""))
	md.ApplyTrade("BTC-IRT", "buy", "15", "1", time.Now().UnixNano()) // 150 rls stored (Toman wire x10)
	fs.failNext("order.update", 1)                                    // trigger-persist update fails -> cancel path
	svc.sweep()
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Status != entities.StatusCanceled {
		t.Fatalf("update-failed trigger should cancel, got %s", got.Status)
	}
}

func TestStopMarketTrigger_FillsAgainstBook(t *testing.T) {
	svc, _, mem, md := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), stopReq("buy", "stop_market", "100000000000", ""))
	md.ApplyTrade("BTC-IRT", "buy", "10330000000", "1", time.Now().UnixNano()) // 103300000000 rls (Toman wire x10) >= stop, book has asks
	svc.sweep()
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Status != entities.StatusDone || got.Execution != entities.ExecutionStopMarket || !got.Triggered {
		t.Fatalf("triggered stop-market: status=%s exec=%s triggered=%v", got.Status, got.Execution, got.Triggered)
	}
}

func TestStopMarketTrigger_FallbackWhenBookEmpty(t *testing.T) {
	mem := memory.New()
	md := marketdata.New()
	md.ApplyTrade("BTC-IRT", "buy", "15", "1", time.Now().UnixNano()) // last price 150 rls (Toman wire x10), but empty book
	cfg := &config.Config{Fees: config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{FallbackFillDelay: time.Millisecond, FallbackPrice: "100"}}
	svc := New(mem, md, cfg, zap.NewNop())
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), stopReq("buy", "stop_market", "100", ""))
	time.Sleep(3 * time.Millisecond) // age past fallback delay
	svc.sweep()
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Status != entities.StatusDone {
		t.Fatalf("stop-market fallback should fill: %s", got.Status)
	}
}

func TestStopLimitTrigger_UpdateErrorReturns(t *testing.T) {
	svc, fs, mem, md := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), stopReq("buy", "stop_limit", "100", "103300000000"))
	md.ApplyTrade("BTC-IRT", "buy", "15", "1", time.Now().UnixNano()) // 150 rls stored (Toman wire x10)
	fs.failNext("order.update", 1)
	svc.sweep()
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Triggered {
		t.Fatal("stop-limit update failure must leave untriggered")
	}
}

func TestStopLimitTrigger_FillsAsLimit(t *testing.T) {
	svc, _, mem, md := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), stopReq("buy", "stop_limit", "100000000000", "103300000000"))
	md.ApplyTrade("BTC-IRT", "buy", "10330000000", "1", time.Now().UnixNano()) // 103300000000 rls (Toman wire x10)
	svc.sweep()
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Status != entities.StatusDone || got.Execution != entities.ExecutionStopLimit || !got.Triggered {
		t.Fatalf("triggered stop-limit: status=%s exec=%s triggered=%v", got.Status, got.Execution, got.Triggered)
	}
}

// ---- StartSweeper lifecycle ----

func TestStartSweeper_DefaultIntervalAndStop(t *testing.T) {
	mem := memory.New()
	md := marketdata.New()
	cfg := &config.Config{Fees: config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{MatchInterval: 0}} // 0 -> default 250ms
	svc := New(mem, md, cfg, zap.NewNop())
	ctx, cancel := context.WithCancel(bg())
	done := svc.StartSweeper(ctx)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("sweeper did not stop on ctx cancel")
	}
}

func TestStartSweeper_TickFillsRestingLimit(t *testing.T) {
	mem := memory.New()
	md := marketdata.New()
	cfg := &config.Config{Fees: config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{MatchInterval: 5 * time.Millisecond}}
	svc := New(mem, md, cfg, zap.NewNop())
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), base("100")) // rests (no book)
	ctx, cancel := context.WithCancel(bg())
	defer cancel()
	svc.StartSweeper(ctx)
	// Move a crossing book in (ask 90 rls, Toman wire x10); a tick should fill it.
	md.ApplyOrderbook("BTC-IRT", [][2]string{{"9", "1"}}, nil, time.Now().UnixNano())
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := svc.store.Orders().Get(bg(), o.ID)
		if got.Status == entities.StatusDone {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("sweeper tick did not fill the resting limit")
}

var _ = repos.OrderFilter{}
