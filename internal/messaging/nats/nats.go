// Package nats provides a thin core-NATS broker (matching market-data-collector's
// plain Publish/Subscribe usage) with a noop fallback so the service runs when
// NATS is absent.
package nats

import (
	"time"

	"nobitex-exchange/internal/config"

	"github.com/nats-io/nats.go"
	"go.uber.org/zap"
)

// Broker subscribes to subjects; the handler receives raw message bytes.
type Broker interface {
	Subscribe(subject string, handler func([]byte)) error
	Connected() bool
	Close()
}

type natsBroker struct {
	nc     *nats.Conn
	subs   []*nats.Subscription
	logger *zap.Logger
}

// Connect dials NATS and returns a live broker, or an error for the caller to
// fall back on.
func Connect(cfg config.NATSConfig, logger *zap.Logger) (Broker, error) {
	nc, err := nats.Connect(cfg.URL,
		nats.Name("nobitex-exchange"),
		nats.UserInfo(cfg.Username, cfg.Password),
		nats.Timeout(3*time.Second),
		nats.ReconnectWait(2*time.Second),
		nats.MaxReconnects(-1),
	)
	if err != nil {
		return nil, err
	}
	return &natsBroker{nc: nc, logger: logger}, nil
}

// ConnectOrNoop returns a live broker when NATS is enabled and reachable,
// otherwise a noop broker (public market data will simply be empty until a feed
// exists).
func ConnectOrNoop(cfg config.NATSConfig, logger *zap.Logger) Broker {
	if !cfg.Enabled {
		logger.Info("nats: disabled in config, market feed inactive")
		return noop{}
	}
	b, err := Connect(cfg, logger)
	if err != nil {
		logger.Warn("nats: unreachable, market feed inactive", zap.Error(err))
		return noop{}
	}
	logger.Info("nats: connected", zap.String("url", cfg.URL))
	return b
}

func (b *natsBroker) Subscribe(subject string, handler func([]byte)) error {
	sub, err := b.nc.Subscribe(subject, func(m *nats.Msg) { handler(m.Data) })
	if err != nil {
		return err
	}
	b.subs = append(b.subs, sub)
	return nil
}

func (b *natsBroker) Connected() bool { return b.nc != nil && b.nc.IsConnected() }

func (b *natsBroker) Close() {
	for _, s := range b.subs {
		_ = s.Unsubscribe()
	}
	if b.nc != nil {
		_ = b.nc.Drain()
	}
}

// noop broker (fallback).
type noop struct{}

func (noop) Subscribe(string, func([]byte)) error { return nil }
func (noop) Connected() bool                      { return false }
func (noop) Close()                               {}
