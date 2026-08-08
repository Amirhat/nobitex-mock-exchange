// Package testctl is the directable-mock control plane: an in-memory registry
// of single-shot, per-pair directives that make the next matching order reject
// or partially fill.
//
// IT MUST NOT EXIST unless the operator asked for it. `Enabled()` reads the
// ENABLE_TEST_CONTROL environment variable and nothing else — not a config file,
// which travels with a deployment and can be copied into an environment nobody
// intended. When it is off, `New` returns nil, no route is mounted, and the
// trading service holds a nil registry whose Take() is a nil-receiver no-op. The
// unfilled code path is therefore byte-identical to the mock with this package
// absent, which is the property that lets it ship at all.
//
// Directives are keyed by canonical pair and consumed on first match, so two
// specs running in parallel against different pairs cannot take each other's.
// Two specs arming the SAME pair still race — see the README.
package testctl

import (
	"os"
	"strings"
	"sync"

	"github.com/shopspring/decimal"
)

// EnvFlag is the only switch that mounts this package.
const EnvFlag = "ENABLE_TEST_CONTROL"

// Behaviours a directive can impose on the next matching order.
const (
	// BehaviourReject makes the venue refuse the order with its normal
	// rejection shape — nothing is placed, nothing fills.
	BehaviourReject = "reject"
	// BehaviourPartial fills Fraction of the requested amount and leaves the
	// order terminal-CANCELLED carrying a real filled amount. This is the
	// `partial-then-cancel` shape: filled_amount > 0 on a cancelled order.
	BehaviourPartial = "partial"
)

// Directive is one armed instruction.
type Directive struct {
	Behaviour string          `json:"behaviour"`
	Fraction  decimal.Decimal `json:"-"`
	// Pair is the canonical dash form ("BTC-USDT"), for the /state readout.
	Pair string `json:"pair"`
}

// Registry holds the armed directives. The zero value is not usable; use New.
// A nil *Registry is a valid, permanently-empty registry — that is how the
// trading service carries "test control is off".
type Registry struct {
	mu sync.Mutex
	d  map[string]Directive
}

// Enabled reports whether the test-control plane was explicitly switched on.
// Accepts "1", "true", "yes" (case-insensitive); anything else is off, and an
// unset variable is off.
func Enabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvFlag))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// New returns a Registry when, and only when, Enabled() is true. It returns nil
// otherwise so callers cannot accidentally hold a usable one: there is no way
// to arm a directive in a process that was not started with the flag.
func New() *Registry {
	if !Enabled() {
		return nil
	}
	return &Registry{d: map[string]Directive{}}
}

// Arm installs (or replaces) the directive for a pair.
func (r *Registry) Arm(pair string, d Directive) {
	if r == nil {
		return
	}
	d.Pair = pair
	r.mu.Lock()
	defer r.mu.Unlock()
	r.d[pair] = d
}

// Take removes and returns the directive armed for pair, if any. Single-shot:
// the second caller for the same pair gets nothing. A nil Registry always
// returns (Directive{}, false) — the disabled path.
func (r *Registry) Take(pair string) (Directive, bool) {
	if r == nil {
		return Directive{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.d[pair]
	if ok {
		delete(r.d, pair)
	}
	return d, ok
}

// Reset drops every armed directive.
func (r *Registry) Reset() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.d = map[string]Directive{}
}

// State returns a snapshot of what is armed, keyed by pair.
func (r *Registry) State() map[string]Directive {
	if r == nil {
		return map[string]Directive{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]Directive, len(r.d))
	for k, v := range r.d {
		out[k] = v
	}
	return out
}
