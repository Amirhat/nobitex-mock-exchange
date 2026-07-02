package trading

// faultStore wraps a real repos.Store and injects errors on demand — the chaos
// harness for exercising every failure branch of the trading engine (settle
// legs, persistence faults, transient outages) without a real backend dying.

import (
	"context"
	"errors"
	"strings"
	"sync"

	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/repos"
)

var errInjected = errors.New("injected fault")

// faultStore fails specific operations while delegating everything else.
type faultStore struct {
	repos.Store
	mu sync.Mutex

	// op keys: "wallet.apply", "wallet.getorcreate", "order.create",
	// "order.update", "order.get", "order.list", "trade.create".
	// value = how many upcoming calls to fail (-1 = fail forever, 0 = disarmed).
	fail map[string]int

	// applyTypeFilter: when non-empty, only wallet.apply calls whose mutation
	// Type matches inject a failure (e.g. only "release" or "trade").
	applyTypeFilter string
	// applyDescFilter: when non-empty, only wallet.apply calls whose
	// Description contains this substring fail (e.g. only the "credit" leg).
	applyDescFilter string
}

func newFaultStore(inner repos.Store) *faultStore {
	return &faultStore{Store: inner, fail: map[string]int{}}
}

func (f *faultStore) failNext(op string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[op] = n
}

func (f *faultStore) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = map[string]int{}
	f.applyTypeFilter = ""
	f.applyDescFilter = ""
}

// consume decrements and reports whether this call should fail.
func (f *faultStore) consume(op string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.fail[op]
	if !ok || n == 0 {
		return false
	}
	if n > 0 {
		f.fail[op] = n - 1
	}
	return true
}

func (f *faultStore) Wallets() repos.WalletRepo { return &faultWallets{f, f.Store.Wallets()} }
func (f *faultStore) Orders() repos.OrderRepo   { return &faultOrders{f, f.Store.Orders()} }
func (f *faultStore) Trades() repos.TradeRepo   { return &faultTrades{f, f.Store.Trades()} }

type faultWallets struct {
	f *faultStore
	repos.WalletRepo
}

func (w *faultWallets) Apply(ctx context.Context, m repos.WalletMutation) (*entities.Wallet, error) {
	w.f.mu.Lock()
	typeOK := w.f.applyTypeFilter == "" || m.Type == w.f.applyTypeFilter
	descOK := w.f.applyDescFilter == "" || strings.Contains(m.Description, w.f.applyDescFilter)
	n, armed := w.f.fail["wallet.apply"]
	inject := armed && n != 0 && typeOK && descOK
	if inject && n > 0 {
		w.f.fail["wallet.apply"] = n - 1
	}
	w.f.mu.Unlock()
	if inject {
		return nil, errInjected
	}
	return w.WalletRepo.Apply(ctx, m)
}

func (w *faultWallets) GetOrCreate(ctx context.Context, userID int64, ccy string) (*entities.Wallet, error) {
	if w.f.consume("wallet.getorcreate") {
		return nil, errInjected
	}
	return w.WalletRepo.GetOrCreate(ctx, userID, ccy)
}

type faultOrders struct {
	f *faultStore
	repos.OrderRepo
}

func (o *faultOrders) Create(ctx context.Context, ord *entities.Order) error {
	if o.f.consume("order.create") {
		return errInjected
	}
	return o.OrderRepo.Create(ctx, ord)
}

func (o *faultOrders) Update(ctx context.Context, ord *entities.Order) error {
	if o.f.consume("order.update") {
		return errInjected
	}
	return o.OrderRepo.Update(ctx, ord)
}

func (o *faultOrders) Get(ctx context.Context, id int64) (*entities.Order, error) {
	if o.f.consume("order.get") {
		return nil, errInjected
	}
	return o.OrderRepo.Get(ctx, id)
}

func (o *faultOrders) List(ctx context.Context, f repos.OrderFilter) ([]*entities.Order, error) {
	if o.f.consume("order.list") {
		return nil, errInjected
	}
	return o.OrderRepo.List(ctx, f)
}

type faultTrades struct {
	f *faultStore
	repos.TradeRepo
}

func (t *faultTrades) Create(ctx context.Context, tr *entities.Trade) error {
	if t.f.consume("trade.create") {
		return errInjected
	}
	return t.TradeRepo.Create(ctx, tr)
}
