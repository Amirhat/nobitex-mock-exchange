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

var bg = context.Background

// setupFault builds a service over a fault-injecting store with a seeded book.
func setupFault(t *testing.T) (*Service, *faultStore, *memory.Store, *marketdata.Store) {
	t.Helper()
	mem := memory.New()
	fs := newFaultStore(mem)
	md := marketdata.New()
	// Wire prices are Toman; the store converts to rials (x10): best ask
	// 103300000000 rls, best bid 103000000000 rls.
	md.ApplyOrderbook("BTC-IRT",
		[][2]string{{"10330000000", "0.5"}, {"10340000000", "1.0"}},
		[][2]string{{"10300000000", "0.4"}, {"10290000000", "0.6"}},
		time.Now().UnixNano())
	cfg := &config.Config{
		Fees:   config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{FallbackFillDelay: time.Millisecond, MatchInterval: 10 * time.Millisecond, FallbackPrice: "100"},
	}
	return New(fs, md, cfg, zap.NewNop()), fs, mem, md
}

func memBal(t *testing.T, mem *memory.Store, ccy string) string {
	t.Helper()
	w, err := mem.Wallets().Get(bg(), userID, ccy)
	if err != nil {
		return "0"
	}
	return money.String(w.Balance)
}

func memBlocked(t *testing.T, mem *memory.Store, ccy string) string {
	t.Helper()
	w, err := mem.Wallets().Get(bg(), userID, ccy)
	if err != nil {
		return "0"
	}
	return money.String(w.Blocked)
}

func base(price string) PlaceRequest {
	return PlaceRequest{UserID: userID, Type: "buy", Execution: "limit",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001", Price: price}
}

// ---- validation branches ----

func TestPlaceOrder_ValidationTable(t *testing.T) {
	svc, _, mem, _ := setupFault(t)
	seed(t, mem, "rls", "100000000000")
	seed(t, mem, "btc", "10")

	cases := []struct {
		name string
		req  PlaceRequest
		code string
	}{
		{"bad-type", mut(base("100"), func(r *PlaceRequest) { r.Type = "hold" }), "InvalidOrderType"},
		{"unknown-exec", mut(base("100"), func(r *PlaceRequest) { r.Execution = "iceberg" }), "InvalidOrderType"},
		{"bad-src", mut(base("100"), func(r *PlaceRequest) { r.SrcCurrency = "zzz" }), "InvalidCurrency"},
		{"bad-dst", mut(base("100"), func(r *PlaceRequest) { r.DstCurrency = "zzz" }), "InvalidCurrency"},
		{"unsupported-market", mut(base("100"), func(r *PlaceRequest) { r.SrcCurrency = "rls"; r.DstCurrency = "btc" }), "InvalidSymbol"},
		{"amount-zero", mut(base("100"), func(r *PlaceRequest) { r.Amount = "0" }), "AmountTooLow"},
		{"amount-neg", mut(base("100"), func(r *PlaceRequest) { r.Amount = "-1" }), "AmountTooLow"},
		{"amount-exp", mut(base("100"), func(r *PlaceRequest) { r.Amount = "1e3" }), "AmountTooLow"},
		{"limit-no-price", mut(base(""), func(r *PlaceRequest) {}), "InvalidOrderPrice"},
		{"stopmarket-no-stop", PlaceRequest{UserID: userID, Type: "buy", Execution: "stop_market", SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001"}, "InvalidOrderPrice"},
		{"stoplimit-no-price", PlaceRequest{UserID: userID, Type: "buy", Execution: "stop_limit", SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001", StopPrice: "100"}, "InvalidOrderPrice"},
		{"stoplimit-no-stop", PlaceRequest{UserID: userID, Type: "buy", Execution: "stop_limit", SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001", Price: "100"}, "InvalidOrderPrice"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, e := svc.PlaceOrder(bg(), c.req)
			if e == nil || e.Code != c.code {
				t.Fatalf("got %v, want code %s", e, c.code)
			}
			if e.HTTP != 400 {
				t.Errorf("HTTP = %d, want 400", e.HTTP)
			}
		})
	}
}

func TestError_String(t *testing.T) {
	e := &Error{Code: "X", Message: "y", HTTP: 400}
	if e.Error() != "X: y" {
		t.Errorf("Error() = %q", e.Error())
	}
}

// ---- TotalOrderPrice per execution ----

func TestTotalOrderPrice(t *testing.T) {
	svc, _, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")

	limit, _ := svc.PlaceOrder(bg(), base("90000000000"))
	if money.String(limit.TotalOrderPrice) != "90000000" { // 0.001*90e9
		t.Errorf("limit TOP = %s", money.String(limit.TotalOrderPrice))
	}
	stopM, _ := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "stop_market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001", StopPrice: "80000000000"})
	if money.String(stopM.TotalOrderPrice) != "80000000" { // 0.001*80e9
		t.Errorf("stop-market TOP = %s", money.String(stopM.TotalOrderPrice))
	}
	// plain market: no reference price -> TotalOrderPrice 0
	seed(t, mem, "rls", "1")
	mkt, _ := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001"})
	if !mkt.TotalOrderPrice.IsZero() {
		t.Errorf("market TOP = %s, want 0", money.String(mkt.TotalOrderPrice))
	}
}

// ---- settle failure legs (fault injection) ----

func TestMarketCreateFails_Internal(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	fs.failNext("order.create", 1)
	_, e := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001"})
	if e == nil || e.Code != "InternalError" || e.HTTP != 500 {
		t.Fatalf("got %v, want InternalError/500", e)
	}
}

func TestMarketSettleDebitFails_Cancels(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	fs.applyDescFilter = "debit"
	fs.failNext("wallet.apply", 1)
	_, e := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001"})
	if e == nil || e.Code != "OverValueOrder" {
		t.Fatalf("got %v, want OverValueOrder", e)
	}
	// The order was created then canceled (PlaceOrder returns nil on failure).
	orders, _ := mem.Orders().List(bg(), repos.OrderFilter{UserID: userID})
	if len(orders) != 1 || orders[0].Status != entities.StatusCanceled {
		t.Fatalf("order should be canceled, got %+v", orders)
	}
	if memBal(t, mem, "btc") != "0" {
		t.Fatalf("btc minted despite failed debit: %s", memBal(t, mem, "btc"))
	}
}

func TestReserveNonBalanceError_Internal(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	fs.failNext("wallet.apply", 1) // reserve is the first apply; fails with a non-insufficient error
	_, e := svc.PlaceOrder(bg(), base("90000000000"))
	if e == nil || e.Code != "InternalError" {
		t.Fatalf("got %v, want InternalError", e)
	}
}

func TestLimitCreateFailsAfterReserve_ReleasesAndInternal(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	fs.failNext("order.create", 1)
	_, e := svc.PlaceOrder(bg(), base("90000000000"))
	if e == nil || e.Code != "InternalError" {
		t.Fatalf("got %v, want InternalError", e)
	}
	if b := memBlocked(t, mem, "rls"); b != "0" {
		t.Fatalf("reservation not released after failed create: blocked=%s", b)
	}
}

func TestSettleCreditLegFails_LogsAndFinalizes(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	fs.applyDescFilter = "credit"
	fs.failNext("wallet.apply", 1)
	// crossing limit buy at the ask -> fills; credit leg fails.
	o, e := svc.PlaceOrder(bg(), base("103300000000"))
	if e != nil {
		t.Fatal(e)
	}
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Status != entities.StatusDone {
		t.Fatalf("order should finalize Done despite credit fault, got %s", got.Status)
	}
	// quote was debited, base NOT credited (inconsistent-by-design, logged CRITICAL)
	if memBal(t, mem, "btc") != "0" {
		t.Fatalf("btc credited despite credit fault: %s", memBal(t, mem, "btc"))
	}
	if memBal(t, mem, "rls") == "1000000000000" {
		t.Fatal("quote debit did not happen")
	}
}

func TestExecuteLimitSettleFails_StaysActive(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	fs.applyDescFilter = "debit"
	fs.failNext("wallet.apply", 1)
	o, e := svc.PlaceOrder(bg(), base("103300000000")) // would cross
	if e != nil {
		t.Fatal(e)
	}
	got, _ := mem.Orders().Get(bg(), o.ID)
	if got.Status != entities.StatusActive {
		t.Fatalf("settle-failed limit should stay Active, got %s", got.Status)
	}
}

func TestFinalizeUpdateFails_ReturnsDoneOrder(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	fs.failNext("order.update", 1) // finalize's Update fails
	o, e := svc.PlaceOrder(bg(), base("103300000000"))
	if e != nil {
		t.Fatal(e)
	}
	if o.Status != entities.StatusDone { // finalize mutated the in-memory order before Update
		t.Fatalf("returned order = %s, want Done", o.Status)
	}
}

func TestTradeCreateFails_FillStillApplies(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	fs.failNext("trade.create", -1)
	o, e := svc.PlaceOrder(bg(), base("103300000000"))
	if e != nil {
		t.Fatal(e)
	}
	if o.Status != entities.StatusDone {
		t.Fatalf("order = %s, want Done", o.Status)
	}
	if memBal(t, mem, "btc") != "0.0009975" {
		t.Fatalf("fill not applied despite trade-create fault: %s", memBal(t, mem, "btc"))
	}
}

// ---- multi-fill fee split + market partial ----

func TestMarketMultiFillFeeSplitExact(t *testing.T) {
	svc, _, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	// 0.7 walks 0.5@103300000000 + 0.2@103400000000 -> two fills
	o, e := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.7"})
	if e != nil {
		t.Fatal(e)
	}
	if o.Status != entities.StatusDone {
		t.Fatalf("status %s", o.Status)
	}
	trades, _ := mem.Trades().List(bg(), repos.TradeFilter{UserID: userID})
	if len(trades) != 2 {
		t.Fatalf("want 2 trades, got %d", len(trades))
	}
	sum := trades[0].Fee.Add(trades[1].Fee)
	if !sum.Equal(o.Fee) {
		t.Fatalf("per-trade fee sum %s != order fee %s", money.String(sum), money.String(o.Fee))
	}
}

func TestMarketPartialFillThinBook(t *testing.T) {
	mem := memory.New()
	md := marketdata.New()
	md.ApplyOrderbook("BTC-IRT", [][2]string{{"10", "0.3"}}, nil, time.Now().UnixNano()) // only 0.3 available @100 rls (Toman wire x10)
	cfg := &config.Config{Fees: config.FeesConfig{Maker: "0.0025", Taker: "0.0025"}, Market: config.MarketConfig{FallbackPrice: "0"}}
	svc := New(mem, md, cfg, zap.NewNop())
	seed(t, mem, "rls", "1000000")
	o, e := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "1"})
	if e != nil {
		t.Fatal(e)
	}
	if o.Status != entities.StatusDone || !o.Partial || !o.MatchedAmount.Equal(money.MustFromString("0.3")) {
		t.Fatalf("thin-book market: status=%s partial=%v matched=%s", o.Status, o.Partial, money.String(o.MatchedAmount))
	}
}

func TestLimitPartialFillRestsActivePartial(t *testing.T) {
	mem := memory.New()
	md := marketdata.New()
	md.ApplyOrderbook("BTC-IRT", [][2]string{{"10", "0.3"}}, nil, time.Now().UnixNano()) // 0.3 @100 rls (Toman wire x10)
	cfg := &config.Config{Fees: config.FeesConfig{Maker: "0.0025", Taker: "0.0025"}, Market: config.MarketConfig{}}
	svc := New(mem, md, cfg, zap.NewNop())
	seed(t, mem, "rls", "1000000")
	o, _ := svc.PlaceOrder(bg(), PlaceRequest{UserID: userID, Type: "buy", Execution: "limit",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "1", Price: "100"})
	if o.Status != entities.StatusActive || !o.Partial || !o.MatchedAmount.Equal(money.MustFromString("0.3")) {
		t.Fatalf("limit partial: status=%s partial=%v matched=%s", o.Status, o.Partial, money.String(o.MatchedAmount))
	}
}

// ---- Cancel branches ----

func TestCancel_NotFound(t *testing.T) {
	svc, _, _, _ := setupFault(t)
	_, e := svc.Cancel(bg(), userID, 999)
	if e == nil || e.Code != "OrderNotFound" || e.HTTP != 404 {
		t.Fatalf("got %v", e)
	}
}

func TestCancel_GetError_Internal(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), base("90000000000"))
	fs.failNext("order.get", 1)
	_, e := svc.Cancel(bg(), userID, o.ID)
	if e == nil || e.Code != "InternalError" {
		t.Fatalf("got %v, want InternalError", e)
	}
}

func TestCancel_UserMismatch(t *testing.T) {
	svc, _, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), base("90000000000"))
	_, e := svc.Cancel(bg(), userID+1, o.ID)
	if e == nil || e.Code != "OrderNotFound" {
		t.Fatalf("got %v, want OrderNotFound", e)
	}
}

func TestCancel_AlreadyDone(t *testing.T) {
	svc, _, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), base("103300000000")) // fills -> Done
	_, e := svc.Cancel(bg(), userID, o.ID)
	if e == nil || e.Code != "OrderAlreadyDone" {
		t.Fatalf("got %v, want OrderAlreadyDone", e)
	}
}

func TestCancel_Idempotent(t *testing.T) {
	svc, _, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), base("90000000000"))
	if _, e := svc.Cancel(bg(), userID, o.ID); e != nil {
		t.Fatal(e)
	}
	got, e := svc.Cancel(bg(), userID, o.ID) // second cancel: idempotent
	if e != nil || got.Status != entities.StatusCanceled {
		t.Fatalf("idempotent cancel: %v %v", got, e)
	}
}

func TestCancel_ReleaseErrorStillCancels(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), base("90000000000"))
	fs.applyTypeFilter = entities.TxnRelease
	fs.failNext("wallet.apply", 1)
	got, e := svc.Cancel(bg(), userID, o.ID)
	if e != nil || got.Status != entities.StatusCanceled {
		t.Fatalf("release-error cancel: %v %v", got, e)
	}
}

func TestCancel_UpdateError_Internal(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), base("90000000000"))
	fs.failNext("order.update", 1)
	_, e := svc.Cancel(bg(), userID, o.ID)
	if e == nil || e.Code != "InternalError" {
		t.Fatalf("got %v, want InternalError", e)
	}
}

// ---- MassCancel branches ----

func TestMassCancel_ListError(t *testing.T) {
	svc, fs, _, _ := setupFault(t)
	fs.failNext("order.list", 1)
	_, err := svc.MassCancel(bg(), userID, "", "")
	if err == nil {
		t.Fatal("want list error")
	}
}

func TestMassCancel_Counts(t *testing.T) {
	svc, _, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	svc.PlaceOrder(bg(), base("90000000000"))
	svc.PlaceOrder(bg(), base("91000000000"))
	n, err := svc.MassCancel(bg(), userID, "btc", "rls")
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v want 2", n, err)
	}
}

func TestMassCancel_ReleaseErrorSkips(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	svc.PlaceOrder(bg(), base("90000000000"))
	fs.applyTypeFilter = entities.TxnRelease
	fs.failNext("wallet.apply", -1)
	n, err := svc.MassCancel(bg(), userID, "", "")
	if err != nil || n != 0 { // release failed -> skipped, not counted
		t.Fatalf("n=%d err=%v want 0", n, err)
	}
}

func TestMassCancel_UpdateErrorSkips(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	svc.PlaceOrder(bg(), base("90000000000"))
	fs.failNext("order.update", -1)
	n, err := svc.MassCancel(bg(), userID, "", "")
	if err != nil || n != 0 {
		t.Fatalf("n=%d err=%v want 0", n, err)
	}
}

// ---- GetOrder / list passthrough ----

func TestGetOrder_Error(t *testing.T) {
	svc, fs, mem, _ := setupFault(t)
	seed(t, mem, "rls", "1000000000000")
	o, _ := svc.PlaceOrder(bg(), base("90000000000"))
	fs.failNext("order.get", 1)
	if _, err := svc.GetOrder(bg(), userID, o.ID); err == nil {
		t.Fatal("want get error")
	}
	// user mismatch
	if _, err := svc.GetOrder(bg(), userID+1, o.ID); err == nil {
		t.Fatal("want not-found on user mismatch")
	}
	// list passthrough
	if _, err := svc.ListOrders(bg(), repos.OrderFilter{UserID: userID}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListTrades(bg(), repos.TradeFilter{UserID: userID}); err != nil {
		t.Fatal(err)
	}
}

// helpers ------------------------------------------------------------

func seed(t *testing.T, mem *memory.Store, ccy, amount string) {
	t.Helper()
	if _, err := mem.Wallets().Apply(bg(), repos.WalletMutation{
		UserID: userID, Currency: ccy, BalanceDelta: money.MustFromString(amount), Type: "seed",
	}); err != nil {
		t.Fatal(err)
	}
}

func mut(r PlaceRequest, f func(*PlaceRequest)) PlaceRequest {
	f(&r)
	return r
}
