package e2e

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/marketdata"
	"nobitex-exchange/internal/repos"
	"nobitex-exchange/internal/repos/memory"
	"nobitex-exchange/internal/trading"
	"nobitex-exchange/internal/transport/http/handler/internaladmin"
	"nobitex-exchange/internal/transport/http/handler/orders"
	"nobitex-exchange/internal/transport/http/middleware"
	"nobitex-exchange/internal/transport/http/server"

	"go.uber.org/zap"
)

// e2eFaultStore fails order creation once armed, simulating a mid-request
// backend outage. The HTTP layer must degrade to a clean 500, not crash.
type e2eFaultStore struct {
	repos.Store
	failCreate atomic.Bool
}

func (f *e2eFaultStore) Orders() repos.OrderRepo { return &e2eFaultOrders{f, f.Store.Orders()} }

type e2eFaultOrders struct {
	f *e2eFaultStore
	repos.OrderRepo
}

func (o *e2eFaultOrders) Create(ctx context.Context, ord *entities.Order) error {
	if o.f.failCreate.Load() {
		return context.DeadlineExceeded // simulate a DB timeout
	}
	return o.OrderRepo.Create(ctx, ord)
}

func TestE2E_StoreFaultDegradesGracefully(t *testing.T) {
	cfg := &config.Config{Fees: config.FeesConfig{Maker: "0.0025", Taker: "0.0025"}, Market: config.MarketConfig{FallbackPrice: "0"}}
	fs := &e2eFaultStore{Store: memory.New()}
	md := marketdata.New()
	md.ApplyOrderbook("BTC-IRT", [][2]string{{"100", "1000"}}, nil, time.Now().UnixNano())
	svc := trading.New(fs, md, cfg, zap.NewNop())
	app := server.New(cfg, zap.NewNop()).App
	authMw := middleware.Auth(fs, cfg.Auth)
	internaladmin.New(fs).Register(app)
	orders.New(svc).Register(app, authMw)

	h := &harness{app: app, md: md, svc: svc}
	id, token, _ := h.account(t)
	h.fund(t, id, "rls", "1000000")
	auth := map[string]string{"Authorization": "Token " + token}

	// arm the fault: order creation now times out
	fs.failCreate.Store(true)
	st, r := h.req(t, "POST", "/market/orders/add",
		`{"type":"buy","execution":"market","srcCurrency":"btc","dstCurrency":"rls","amount":"0.001"}`, auth)
	if st != 500 || r["status"] != "failed" || r["code"] != "InternalError" {
		t.Fatalf("store fault should yield clean 500 InternalError, got %d %v", st, r)
	}

	// recover: disarm and the same request now succeeds
	fs.failCreate.Store(false)
	st, r = h.req(t, "POST", "/market/orders/add",
		`{"type":"buy","execution":"market","srcCurrency":"btc","dstCurrency":"rls","amount":"0.001"}`, auth)
	if st != 200 || r["status"] != "ok" {
		t.Fatalf("recovery failed: %d %v", st, r)
	}
}
