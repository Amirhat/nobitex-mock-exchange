// Package feed subscribes to the market-data-collector NATS subjects and pushes
// decoded orderbook/trade events into the marketdata store.
//
// Wire schemas (market-data-collector/internal/ports/types.go), plain JSON:
//
//	orderbook:        {"S","s","a":[[px,qty]...],"b":[[px,qty]...],"ts"}
//	orderbook health: {"S","s","h":bool,"ts"}          (has "h", no "a"/"b")
//	trade:            {"S","s","t":"buy|sell","p","v","ts"}
//
// "ts" is nanoseconds; symbols are "BTC-IRT" form.
package feed

import (
	"encoding/json"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/marketdata"
	"nobitex-exchange/internal/messaging/nats"

	"go.uber.org/zap"
)

// orderbookMsg decodes both the snapshot and the health variant. Asks/Bids are
// nil for a health message; Healthy is a pointer so we can tell "absent" from
// "false".
type orderbookMsg struct {
	Source    string      `json:"S"`
	Symbol    string      `json:"s"`
	Asks      [][2]string `json:"a"`
	Bids      [][2]string `json:"b"`
	Healthy   *bool       `json:"h"`
	Timestamp int64       `json:"ts"`
}

type tradeMsg struct {
	Source    string `json:"S"`
	Symbol    string `json:"s"`
	Type      string `json:"t"`
	Price     string `json:"p"`
	Volume    string `json:"v"`
	Timestamp int64  `json:"ts"`
}

// Feed wires NATS subscriptions to the store.
type Feed struct {
	broker nats.Broker
	store  *marketdata.Store
	cfg    config.NATSConfig
	logger *zap.Logger
}

// New builds a feed.
func New(broker nats.Broker, store *marketdata.Store, cfg config.NATSConfig, logger *zap.Logger) *Feed {
	return &Feed{broker: broker, store: store, cfg: cfg, logger: logger.With(zap.String("component", "feed"))}
}

// Start subscribes to the orderbook and trade subjects. It is a no-op with a
// noop broker.
func (f *Feed) Start() error {
	if err := f.broker.Subscribe(f.cfg.OrderbookSubject, f.onOrderbook); err != nil {
		return err
	}
	if err := f.broker.Subscribe(f.cfg.TradeSubject, f.onTrade); err != nil {
		return err
	}
	if f.broker.Connected() {
		f.logger.Info("subscribed to market feed",
			zap.String("orderbook", f.cfg.OrderbookSubject),
			zap.String("trade", f.cfg.TradeSubject))
	}
	return nil
}

func (f *Feed) onOrderbook(data []byte) {
	var m orderbookMsg
	if err := json.Unmarshal(data, &m); err != nil {
		f.logger.Debug("bad orderbook message", zap.Error(err))
		return
	}
	if m.Healthy != nil && m.Asks == nil && m.Bids == nil {
		f.store.ApplyHealth(m.Symbol, *m.Healthy, m.Timestamp)
		return
	}
	f.store.ApplyOrderbook(m.Symbol, m.Asks, m.Bids, m.Timestamp)
}

func (f *Feed) onTrade(data []byte) {
	var m tradeMsg
	if err := json.Unmarshal(data, &m); err != nil {
		f.logger.Debug("bad trade message", zap.Error(err))
		return
	}
	f.store.ApplyTrade(m.Symbol, m.Type, m.Price, m.Volume, m.Timestamp)
}
