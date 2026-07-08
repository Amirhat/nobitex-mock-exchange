package replay

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"nobitex-exchange/internal/config"

	"go.uber.org/zap"
)

// wireSource is the collector source tag; internal/feed ignores it, it exists
// for wire fidelity with market-data-collector payloads.
const wireSource = "nobitex_spot"

// The three collector wire shapes (market-data-collector/internal/ports/types.go).
// The health variant must carry "h" and neither "a" nor "b" — internal/feed
// distinguishes the two by exactly that.
type wireBook struct {
	Source string      `json:"S"`
	Symbol string      `json:"s"`
	Asks   [][2]string `json:"a"`
	Bids   [][2]string `json:"b"`
	Ts     int64       `json:"ts"`
}

type wireHealth struct {
	Source  string `json:"S"`
	Symbol  string `json:"s"`
	Healthy bool   `json:"h"`
	Ts      int64  `json:"ts"`
}

type wireTrade struct {
	Source string `json:"S"`
	Symbol string `json:"s"`
	Type   string `json:"t"`
	Price  string `json:"p"`
	Volume string `json:"v"`
	Ts     int64  `json:"ts"`
}

// Broker replays CSV scenarios to subscribers. It satisfies nats.Broker, so it
// slots in wherever the live NATS broker does; like NATS, publishing to a
// subject nobody subscribed to silently drops the message.
type Broker struct {
	scenarios []Scenario
	obSubject string
	trSubject string
	logger    *zap.Logger

	mu       sync.RWMutex
	handlers map[string][]func([]byte)

	lifecycle sync.Mutex
	started   bool
	closed    bool
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	connected atomic.Bool
}

// NewBroker builds a replay broker over parsed scenarios. Subjects come from
// the same NATS config the feed subscribes with, so they always agree.
func NewBroker(scenarios []Scenario, cfg config.NATSConfig, logger *zap.Logger) *Broker {
	return &Broker{
		scenarios: scenarios,
		obSubject: cfg.OrderbookSubject,
		trSubject: cfg.TradeSubject,
		logger:    logger.With(zap.String("component", "replay")),
		handlers:  map[string][]func([]byte){},
	}
}

// Subscribe registers a handler for a subject. Never fails; subscribing after
// Start is allowed and picks up from the next emission.
func (b *Broker) Subscribe(subject string, handler func([]byte)) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[subject] = append(b.handlers[subject], handler)
	return nil
}

// Connected reports whether replay is running.
func (b *Broker) Connected() bool { return b.connected.Load() }

// Start launches one replay goroutine per scenario. Call it after the feed has
// subscribed so the t=0 events of the very first loop are delivered. Starting
// twice or after Close is a no-op.
func (b *Broker) Start(ctx context.Context) {
	b.lifecycle.Lock()
	defer b.lifecycle.Unlock()
	if b.started || b.closed {
		return
	}
	b.started = true
	ctx, b.cancel = context.WithCancel(ctx)
	b.connected.Store(true)
	for i := range b.scenarios {
		b.wg.Add(1)
		go b.run(ctx, b.scenarios[i])
	}
	b.logger.Info("replay started", zap.Int("scenarios", len(b.scenarios)))
}

// Close stops every replay goroutine and waits for them to finish. Idempotent;
// safe before Start.
func (b *Broker) Close() {
	b.lifecycle.Lock()
	if b.closed {
		b.lifecycle.Unlock()
		return
	}
	b.closed = true
	cancel := b.cancel
	b.lifecycle.Unlock()

	b.connected.Store(false)
	if cancel != nil {
		cancel()
	}
	b.wg.Wait()
}

// run replays one scenario forever with drift-free scheduling: every deadline
// is an absolute offset from the loop start, so emission latency never
// accumulates across events or loops.
func (b *Broker) run(ctx context.Context, sc Scenario) {
	defer b.wg.Done()
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()

	dur := time.Duration(sc.DurationMs) * time.Millisecond
	loopStart := time.Now()
	for {
		for i := range sc.Events {
			deadline := loopStart.Add(time.Duration(sc.Events[i].TMs) * time.Millisecond)
			if !sleepUntil(ctx, timer, deadline) {
				return
			}
			b.emit(&sc, &sc.Events[i])
		}
		if !sleepUntil(ctx, timer, loopStart.Add(dur)) {
			return
		}
		loopStart = loopStart.Add(dur)
		if time.Since(loopStart) > dur {
			// The process was suspended (laptop sleep, debugger): skip the
			// missed loops instead of bursting through them to catch up.
			loopStart = time.Now()
		}
	}
}

// sleepUntil blocks until the absolute deadline or ctx cancellation, reusing
// timer. It returns false when the context is done. Past deadlines return
// immediately (catch-up bursts) but still honor cancellation.
func sleepUntil(ctx context.Context, timer *time.Timer, deadline time.Time) bool {
	d := time.Until(deadline)
	if d <= 0 {
		select {
		case <-ctx.Done():
			return false
		default:
			return true
		}
	}
	timer.Reset(d)
	select {
	case <-ctx.Done():
		if !timer.Stop() {
			<-timer.C
		}
		return false
	case <-timer.C:
		return true
	}
}

func (b *Broker) emit(sc *Scenario, ev *Event) {
	ts := time.Now().UnixNano()
	symbol := sc.Market.Dash()

	var (
		subject string
		payload any
	)
	switch ev.Kind {
	case KindBook:
		subject = b.obSubject
		payload = wireBook{Source: wireSource, Symbol: symbol, Asks: ev.Asks, Bids: ev.Bids, Ts: ts}
	case KindHealth:
		subject = b.obSubject
		payload = wireHealth{Source: wireSource, Symbol: symbol, Healthy: ev.Side == "up", Ts: ts}
	case KindTrade:
		subject = b.trSubject
		payload = wireTrade{Source: wireSource, Symbol: symbol, Type: ev.Side, Price: ev.Price, Volume: ev.Amount, Ts: ts}
	default:
		return
	}

	data, err := json.Marshal(payload)
	if err != nil {
		b.logger.Error("marshal replay event", zap.Error(err))
		return
	}
	b.dispatch(subject, data)
}

func (b *Broker) dispatch(subject string, data []byte) {
	b.mu.RLock()
	hs := b.handlers[subject]
	b.mu.RUnlock()
	// hs is a snapshot of the slice header. Concurrent Subscribes only append —
	// they never mutate the first len(hs) elements — so iterating outside the
	// lock is safe and a slow handler cannot block Subscribe.
	for _, h := range hs {
		h(data)
	}
}
