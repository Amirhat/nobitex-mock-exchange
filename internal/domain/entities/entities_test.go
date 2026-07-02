package entities

import (
	"testing"

	"github.com/shopspring/decimal"
)

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func TestWalletActive(t *testing.T) {
	w := Wallet{Balance: dec("100"), Blocked: dec("30")}
	if !w.Active().Equal(dec("70")) {
		t.Errorf("Active = %s, want 70", w.Active())
	}
	// zero blocked
	w2 := Wallet{Balance: dec("5")}
	if !w2.Active().Equal(dec("5")) {
		t.Errorf("Active = %s, want 5", w2.Active())
	}
}

func TestOrderUnmatched(t *testing.T) {
	o := Order{Amount: dec("1"), MatchedAmount: dec("0.3")}
	if !o.Unmatched().Equal(dec("0.7")) {
		t.Errorf("Unmatched = %s, want 0.7", o.Unmatched())
	}
	full := Order{Amount: dec("1"), MatchedAmount: dec("1")}
	if !full.Unmatched().IsZero() {
		t.Errorf("Unmatched = %s, want 0", full.Unmatched())
	}
}

// Exhaustive truth table over the four executions x triggered.
func TestOrderPredicates(t *testing.T) {
	type want struct {
		isMarket, isStop, stopPending, effMarket, effLimit, hasReservation bool
	}
	cases := []struct {
		exec      string
		triggered bool
		w         want
	}{
		{ExecutionMarket, false, want{isMarket: true, hasReservation: false, effMarket: true}},
		{ExecutionLimit, false, want{effLimit: true, hasReservation: true}},
		{ExecutionStopMarket, false, want{isMarket: true, isStop: true, stopPending: true, hasReservation: true}},
		{ExecutionStopMarket, true, want{isMarket: true, isStop: true, effMarket: true, hasReservation: false}},
		{ExecutionStopLimit, false, want{isStop: true, stopPending: true, hasReservation: true}},
		{ExecutionStopLimit, true, want{isStop: true, effLimit: true, hasReservation: true}},
	}
	for _, c := range cases {
		o := Order{Execution: c.exec, Triggered: c.triggered}
		got := want{o.IsMarket(), o.IsStop(), o.StopPending(), o.EffectiveMarket(), o.EffectiveLimit(), o.HasReservation()}
		if got != c.w {
			t.Errorf("exec=%s triggered=%v: got %+v want %+v", c.exec, c.triggered, got, c.w)
		}
	}
}
