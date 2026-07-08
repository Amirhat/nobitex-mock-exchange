// Package replay drives the market-data feed from CSV scenario files instead
// of NATS. It implements the same nats.Broker interface the live feed consumes
// and emits collector-wire payloads, so cmd/mock exercises the exact decode
// path (internal/feed) that cmd/server does.
//
// CSV format — one file per market, filename in dash form ("btc-irt.csv"):
//
//		t_ms,event,side,price,amount,bids,asks
//		0,book,,,,19000000000@0.5|18999000000@1.2,19001000000@0.4
//		250,trade,buy,19000500000,0.013,,
//		1000,health,down,,,,
//		30000,end,,,,,
//
//	  - t_ms    integer milliseconds since loop start, non-decreasing. Rows with
//	    equal timestamps replay back-to-back in file order (bursts).
//	  - event   book | trade | health | end
//	  - book    bids/asks hold "price@amount" levels separated by "|", best level
//	    first; an empty column is an empty side.
//	  - trade   side buy|sell, plus price and amount.
//	  - health  side up|down (the collector's book-health variant).
//	  - end     optional, last row only: sets the loop duration so a scenario can
//	    finish with silence. Without it the loop restarts at the last event.
//
// UNITS (load-bearing): a scenario stands in for the collector's NATS wire, so
// for *-irt markets every price is written in TOMAN — the exchange multiplies
// by 10 and serves rials, exactly like the live feed (CSV 19003000000 → API
// 190030000000). Copying rial values from the exchange API into a CSV makes
// every price 10x off. Non-rial quotes (*-usdt) pass through verbatim.
//
// Lines whose FIRST character is '#' and blank lines are ignored (an indented
// '#' is not a comment — encoding/csv matches the comment rune at column 0
// only). Monetary values must be plain non-exponent decimals; level amounts
// may be zero (degenerate books), everything else must be positive. The whole
// folder is validated before the server starts serving traffic.
package replay

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"nobitex-exchange/internal/domain/symbols"

	"github.com/shopspring/decimal"
)

// EventKind enumerates the replayable feed events.
type EventKind string

const (
	KindBook   EventKind = "book"
	KindTrade  EventKind = "trade"
	KindHealth EventKind = "health"

	kindEnd EventKind = "end" // parse-time marker, never emitted
)

// Event is one scheduled feed emission.
type Event struct {
	TMs    int64
	Kind   EventKind
	Side   string      // trade: "buy"|"sell"; health: "up"|"down"
	Price  string      // trade only
	Amount string      // trade only
	Bids   [][2]string // book only, never nil (empty side marshals as [])
	Asks   [][2]string // book only, never nil
}

// Scenario is one market's parsed timeline.
type Scenario struct {
	File       string
	Market     symbols.Market
	Events     []Event
	DurationMs int64 // loop length, always > 0
}

var header = []string{"t_ms", "event", "side", "price", "amount", "bids", "asks"}

// LoadFolder parses and validates every *.csv in dir (non-recursive, sorted by
// name). Filenames name the market; one file per market.
func LoadFolder(dir string) ([]Scenario, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("scenarios folder: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".csv") {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("scenarios folder %s: no .csv scenario files", dir)
	}
	sort.Strings(names)

	seen := map[string]string{} // canonical market -> defining file
	out := make([]Scenario, 0, len(names))
	for _, name := range names {
		sc, err := parseFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if prev, dup := seen[sc.Market.Dash()]; dup {
			return nil, fmt.Errorf("%s: market %s already defined by %s (one scenario file per market)",
				name, sc.Market.Dash(), prev)
		}
		seen[sc.Market.Dash()] = name
		out = append(out, sc)
	}
	return out, nil
}

func parseFile(path string) (Scenario, error) {
	name := filepath.Base(path)
	fail := func(line int, format string, args ...any) (Scenario, error) {
		return Scenario{}, fmt.Errorf("%s:%d: %s", name, line, fmt.Sprintf(format, args...))
	}

	m, ok := symbols.FromDash(strings.TrimSuffix(name, filepath.Ext(name)))
	if !ok {
		return Scenario{}, fmt.Errorf("%s: filename must be a known market in dash form, e.g. btc-irt.csv", name)
	}

	f, err := os.Open(path)
	if err != nil {
		return Scenario{}, fmt.Errorf("%s: %w", name, err)
	}
	defer f.Close()

	r := csv.NewReader(f)
	r.Comment = '#'
	r.TrimLeadingSpace = true
	r.FieldsPerRecord = len(header)

	rec, err := r.Read()
	if err != nil {
		return Scenario{}, fmt.Errorf("%s: missing header %q: %v", name, strings.Join(header, ","), err)
	}
	headerLine, _ := r.FieldPos(0)
	for i, want := range header {
		if strings.ToLower(strings.TrimSpace(rec[i])) != want {
			return fail(headerLine, "header column %d is %q, want %q", i+1, rec[i], want)
		}
	}

	sc := Scenario{File: name, Market: m}
	prevT := int64(-1)
	ended := false
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Scenario{}, fmt.Errorf("%s: %v", name, err) // csv errors carry line numbers
		}
		line, _ := r.FieldPos(0)
		if ended {
			return fail(line, "rows after the end marker")
		}
		for i := range rec {
			rec[i] = strings.TrimSpace(rec[i])
		}

		t, err := strconv.ParseInt(rec[0], 10, 64)
		if err != nil || t < 0 {
			return fail(line, "t_ms %q: must be a non-negative integer", rec[0])
		}
		if t < prevT {
			return fail(line, "t_ms %d is before the previous row (%d): timestamps must be non-decreasing", t, prevT)
		}
		prevT = t

		ev := Event{TMs: t, Kind: EventKind(strings.ToLower(rec[1]))}
		side, price, amount, bids, asks := rec[2], rec[3], rec[4], rec[5], rec[6]
		switch ev.Kind {
		case KindBook:
			if side != "" || price != "" || amount != "" {
				return fail(line, "book rows use only the bids/asks columns")
			}
			if ev.Bids, err = parseLevels(bids); err != nil {
				return fail(line, "bids: %v", err)
			}
			if ev.Asks, err = parseLevels(asks); err != nil {
				return fail(line, "asks: %v", err)
			}
		case KindTrade:
			if bids != "" || asks != "" {
				return fail(line, "trade rows use only the side/price/amount columns")
			}
			if side != "buy" && side != "sell" {
				return fail(line, "trade side %q: must be buy or sell", side)
			}
			if err := checkDecimal(price, false); err != nil {
				return fail(line, "trade price %q: %v", price, err)
			}
			if err := checkDecimal(amount, false); err != nil {
				return fail(line, "trade amount %q: %v", amount, err)
			}
			ev.Side, ev.Price, ev.Amount = side, price, amount
		case KindHealth:
			if price != "" || amount != "" || bids != "" || asks != "" {
				return fail(line, "health rows use only the side column (up|down)")
			}
			if side != "up" && side != "down" {
				return fail(line, "health side %q: must be up or down", side)
			}
			ev.Side = side
		case kindEnd:
			if side != "" || price != "" || amount != "" || bids != "" || asks != "" {
				return fail(line, "end rows take no values")
			}
			ended = true
			sc.DurationMs = t
			continue
		default:
			return fail(line, "unknown event %q (want book|trade|health|end)", rec[1])
		}
		sc.Events = append(sc.Events, ev)
	}

	if len(sc.Events) == 0 {
		return Scenario{}, fmt.Errorf("%s: no events", name)
	}
	if !ended {
		sc.DurationMs = prevT
	}
	if sc.DurationMs <= 0 {
		return Scenario{}, fmt.Errorf("%s: loop duration is 0ms — spread events over time or add an end row", name)
	}
	return sc, nil
}

// parseLevels parses "price@amount|price@amount". Empty input is an empty side.
func parseLevels(s string) ([][2]string, error) {
	out := make([][2]string, 0, 4)
	if s == "" {
		return out, nil
	}
	for _, lvl := range strings.Split(s, "|") {
		lvl = strings.TrimSpace(lvl)
		p, a, ok := strings.Cut(lvl, "@")
		if !ok {
			return nil, fmt.Errorf("level %q: want price@amount", lvl)
		}
		p, a = strings.TrimSpace(p), strings.TrimSpace(a)
		if err := checkDecimal(p, false); err != nil {
			return nil, fmt.Errorf("level price %q: %v", p, err)
		}
		if err := checkDecimal(a, true); err != nil {
			return nil, fmt.Errorf("level amount %q: %v", a, err)
		}
		out = append(out, [2]string{p, a})
	}
	return out, nil
}

// checkDecimal validates a plain decimal: bounded, no exponent notation, not
// negative. allowZero admits "0" (degenerate book levels only).
func checkDecimal(s string, allowZero bool) error {
	if s == "" {
		return errors.New("empty")
	}
	if len(s) > 64 {
		return errors.New("longer than 64 chars")
	}
	if strings.ContainsAny(s, "eE") {
		return errors.New("exponent notation not allowed")
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return err
	}
	if d.IsNegative() {
		return errors.New("negative")
	}
	if !allowZero && d.IsZero() {
		return errors.New("zero")
	}
	return nil
}
