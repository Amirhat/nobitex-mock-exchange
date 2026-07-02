package trading

import (
	"testing"
	"time"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/marketdata"
	"nobitex-exchange/internal/repos/memory"

	"go.uber.org/zap"
)

// emptyBookSvc builds a service with NO market data (market orders rest).
func emptyBookSvc(t *testing.T, fallbackPrice string) (*Service, *memory.Store, *marketdata.Store) {
	t.Helper()
	mem := memory.New()
	md := marketdata.New()
	cfg := &config.Config{
		Fees:   config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{FallbackFillDelay: time.Millisecond, MatchInterval: 5 * time.Millisecond, FallbackPrice: fallbackPrice},
	}
	return New(mem, md, cfg, zap.NewNop()), mem, md
}

func TestReleaseAfterFailedCreate_ReleaseAlsoFails(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	fs.failNext("order.create", 1)
	fs.applyTypeFilter = entities.TxnRelease
	fs.failNext("wallet.apply", 1) // the compensating release also fails -> logged
	_, e := svc.PlaceOrder(bg(), base("90000000000"))
	if e == nil || e.Code != "InternalError" {
		t.Fatalf("got %v, want InternalError", e)
	}
}

func TestPrecheckSell_GetOrCreateError(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "btc", "10")
	fs.failNext("wallet.getorcreate", 1)
	_, e := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "sell", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001"})
	if e == nil || e.Code != "InternalError" {
		t.Fatalf("got %v, want InternalError", e)
	}
}

func TestPrecheckBuy_GetOrCreateError(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	fs.failNext("wallet.getorcreate", 1)
	_, e := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001"})
	if e == nil || e.Code != "InternalError" {
		t.Fatalf("got %v, want InternalError", e)
	}
}

func TestSweep_MarketOrderFillsWhenBookArrives(t *testing.T) {
	svc, mem, md := emptyBookSvc(t, "0")
	seed(t, mem, "rls", "1000000000000")
	o, e := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001"})
	if e != nil {
		t.Fatal(e)
	}
	if o.Status != entities.StatusActive { // no book -> rests
		t.Fatalf("market order should rest, got %s", o.Status)
	}
	md.ApplyOrderbook("BTC-IRT", [][2]string{{"100", "1"}}, nil, time.Now().UnixNano())
	svc.sweep() // EffectiveMarket branch -> executeMarketFill returns true -> continue
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Status != entities.StatusDone {
		t.Fatalf("market order should fill on sweep, got %s", got.Status)
	}
}

func TestSweep_MarketSettleFailCancels(t *testing.T) {
	mem := memory.New()
	fs := newFaultStore(mem)
	md := marketdata.New()
	cfg := &config.Config{Fees: config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{FallbackFillDelay: time.Hour, MatchInterval: 5 * time.Millisecond, FallbackPrice: "0"}}
	svc := New(fs, md, cfg, zap.NewNop())
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001"}) // rests (no book)
	md.ApplyOrderbook("BTC-IRT", [][2]string{{"100", "1"}}, nil, time.Now().UnixNano())
	fs.applyDescFilter = "debit"
	fs.failNext("wallet.apply", 1)
	svc.sweep() // executeMarketFill -> settle debit fails -> cancelAfterFailedFill
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Status != entities.StatusCanceled {
		t.Fatalf("settle-failed market sweep should cancel, got %s", got.Status)
	}
}

func TestFallbackFill_NoReferencePriceCancels(t *testing.T) {
	svc, mem, _ := emptyBookSvc(t, "0") // fallback price 0, no book -> no reference
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001"})
	time.Sleep(3 * time.Millisecond)
	svc.sweep() // fallbackFill -> ref not positive -> cancel
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Status != entities.StatusCanceled {
		t.Fatalf("priceless fallback should cancel, got %s", got.Status)
	}
}

func TestMarketSettleFail_CancelUpdateAlsoFails(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	fs.applyDescFilter = "debit"
	fs.failNext("wallet.apply", 1) // settle debit fails
	fs.failNext("order.update", 1) // cancelAfterFailedFill's Update also fails -> logged
	_, e := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001"})
	if e == nil || e.Code != "OverValueOrder" {
		t.Fatalf("got %v, want OverValueOrder", e)
	}
}

func TestSettle_SellDebitFails(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "btc", "10")
	fs.applyDescFilter = "debit"
	fs.failNext("wallet.apply", 1)
	_, e := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "sell", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001"})
	if e == nil || e.Code != "OverValueOrder" {
		t.Fatalf("got %v, want OverValueOrder", e)
	}
}

func TestSettle_SellCreditFails(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "btc", "10")
	fs.applyDescFilter = "credit"
	fs.failNext("wallet.apply", 1)
	o, e := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "sell", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001"})
	if e != nil {
		t.Fatal(e)
	}
	if o.Status != entities.StatusDone {
		t.Fatalf("sell should finalize Done despite credit fault, got %s", o.Status)
	}
	// base debited, quote NOT credited
	if memBal(t, mem, "rls") != "0" {
		t.Fatalf("quote credited despite credit fault: %s", memBal(t, mem, "rls"))
	}
}

func TestGetOrder_Success(t *testing.T) {
	svc, _, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), base("90000000000"))
	got, err := svc.GetOrder(bg(), userID, o.ID)
	if err != nil || got.ID != o.ID {
		t.Fatalf("GetOrder success = %v, %v", got, err)
	}
}
