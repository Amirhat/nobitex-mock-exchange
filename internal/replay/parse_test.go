package replay

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const hdr = "t_ms,event,side,price,amount,bids,asks\n"

func writeScenario(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadFolder_Valid(t *testing.T) {
	dir := t.TempDir()
	writeScenario(t, dir, "btc-irt.csv", `# leading comment

`+hdr+`0,book,,,,100@1|99@2,101@3
# mid-file comment
250,trade,buy,100.5,0.25,,
250,trade,sell,100.4,0.5,,
1000,health,down,,,,
2000,health,up,,,,
5000,end,,,,,
`)
	writeScenario(t, dir, "eth-irt.csv", hdr+`0,book,,,,,
100,book,,,,50@0,
`)
	writeScenario(t, dir, "notes.txt", "not a scenario")

	scs, err := LoadFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(scs) != 2 {
		t.Fatalf("scenarios = %d, want 2", len(scs))
	}
	// sorted by filename
	btc, eth := scs[0], scs[1]
	if btc.Market.Dash() != "BTC-IRT" || eth.Market.Dash() != "ETH-IRT" {
		t.Fatalf("markets = %s, %s", btc.Market.Dash(), eth.Market.Dash())
	}

	if btc.DurationMs != 5000 {
		t.Errorf("btc duration = %d, want 5000 (from end row)", btc.DurationMs)
	}
	if len(btc.Events) != 5 {
		t.Fatalf("btc events = %d, want 5", len(btc.Events))
	}
	book := btc.Events[0]
	if book.Kind != KindBook || len(book.Bids) != 2 || len(book.Asks) != 1 {
		t.Fatalf("book event wrong: %+v", book)
	}
	if book.Bids[0] != [2]string{"100", "1"} || book.Asks[0] != [2]string{"101", "3"} {
		t.Fatalf("levels wrong: %+v", book)
	}
	if btc.Events[1].TMs != 250 || btc.Events[2].TMs != 250 {
		t.Error("equal timestamps (burst) must be preserved")
	}
	if btc.Events[1].Side != "buy" || btc.Events[1].Price != "100.5" || btc.Events[1].Amount != "0.25" {
		t.Fatalf("trade event wrong: %+v", btc.Events[1])
	}
	if btc.Events[3].Kind != KindHealth || btc.Events[3].Side != "down" {
		t.Fatalf("health event wrong: %+v", btc.Events[3])
	}

	// eth: no end row -> duration = last event; empty book sides are non-nil.
	if eth.DurationMs != 100 {
		t.Errorf("eth duration = %d, want 100", eth.DurationMs)
	}
	if eth.Events[0].Bids == nil || eth.Events[0].Asks == nil {
		t.Error("empty sides must be non-nil (marshal as [], not null)")
	}
	// zero-amount level is allowed (degenerate book)
	if eth.Events[1].Bids[0] != [2]string{"50", "0"} {
		t.Fatalf("zero-amount level: %+v", eth.Events[1].Bids)
	}
}

func TestLoadFolder_Errors(t *testing.T) {
	cases := []struct {
		name    string
		file    string
		content string
		want    string
	}{
		{"missing header", "btc-irt.csv", "", "missing header"},
		{"wrong header column", "btc-irt.csv", "time,event,side,price,amount,bids,asks\n", `header column 1 is "time"`},
		{"wrong field count", "btc-irt.csv", hdr + "0,book,,,\n", "wrong number of fields"},
		{"unknown event", "btc-irt.csv", hdr + "0,quote,,,,,\n", `unknown event "quote"`},
		{"t not integer", "btc-irt.csv", hdr + "abc,book,,,,,\n", `t_ms "abc"`},
		{"t negative", "btc-irt.csv", hdr + "-5,book,,,,,\n", `t_ms "-5"`},
		{"t decreasing", "btc-irt.csv", hdr + "100,book,,,,,\n50,book,,,,,\n", "non-decreasing"},
		{"trade bad side", "btc-irt.csv", hdr + "0,trade,hold,100,1,,\n", `trade side "hold"`},
		{"trade with book cols", "btc-irt.csv", hdr + "0,trade,buy,100,1,90@1,\n", "trade rows use only"},
		{"trade zero amount", "btc-irt.csv", hdr + "0,trade,buy,100,0,,\n", "zero"},
		{"trade negative price", "btc-irt.csv", hdr + "0,trade,buy,-100,1,,\n", "negative"},
		{"trade exponent price", "btc-irt.csv", hdr + "0,trade,buy,1e5,1,,\n", "exponent"},
		{"trade empty price", "btc-irt.csv", hdr + "0,trade,buy,,1,,\n", "empty"},
		{"trade overlong price", "btc-irt.csv", hdr + "0,trade,buy," + strings.Repeat("9", 65) + ",1,,\n", "64 chars"},
		{"book with trade cols", "btc-irt.csv", hdr + "0,book,buy,,,90@1,\n", "book rows use only"},
		{"level missing @", "btc-irt.csv", hdr + "0,book,,,,100,\n", "want price@amount"},
		{"level bad price", "btc-irt.csv", hdr + "0,book,,,,x@1,\n", "level price"},
		{"level zero price", "btc-irt.csv", hdr + "0,book,,,,0@1,\n", "zero"},
		{"level negative amount", "btc-irt.csv", hdr + "0,book,,,,100@-1,\n", "negative"},
		{"health bad side", "btc-irt.csv", hdr + "0,health,offline,,,,\n", `health side "offline"`},
		{"health with price", "btc-irt.csv", hdr + "0,health,up,5,,,\n", "health rows use only"},
		{"end with values", "btc-irt.csv", hdr + "0,book,,,,,\n10,end,,5,,,\n", "end rows take no values"},
		{"rows after end", "btc-irt.csv", hdr + "0,book,,,,,\n10,end,,,,,\n20,book,,,,,\n", "rows after the end marker"},
		{"end only", "btc-irt.csv", hdr + "10,end,,,,,\n", "no events"},
		{"empty file body", "btc-irt.csv", hdr, "no events"},
		{"zero duration", "btc-irt.csv", hdr + "0,book,,,,,\n", "loop duration is 0ms"},
		{"unknown market filename", "wat-irt.csv", hdr + "0,book,,,,,\n1000,end,,,,,\n", "filename must be a known market"},
		{"non-dash filename", "btcirt.csv", hdr + "0,book,,,,,\n1000,end,,,,,\n", "filename must be a known market"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeScenario(t, dir, tc.file, tc.content)
			_, err := LoadFolder(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestLoadFolder_ErrorsCarryFileAndLine(t *testing.T) {
	dir := t.TempDir()
	// comments and blanks before the bad row: reported line must be the
	// physical file line (6), not the record index.
	writeScenario(t, dir, "btc-irt.csv", "# one\n\n"+hdr+"0,book,,,,,\n# two\n5,trade,hold,1,1,,\n")
	_, err := LoadFolder(dir)
	if err == nil || !strings.Contains(err.Error(), "btc-irt.csv:6:") {
		t.Fatalf("err = %v, want btc-irt.csv:6: prefix", err)
	}
}

func TestLoadFolder_DuplicateMarketAcrossAliases(t *testing.T) {
	dir := t.TempDir()
	body := hdr + "0,book,,,,,\n1000,end,,,,,\n"
	writeScenario(t, dir, "btc-irt.csv", body)
	writeScenario(t, dir, "btc-rls.csv", body) // rls is the canonical spelling of irt
	_, err := LoadFolder(dir)
	if err == nil || !strings.Contains(err.Error(), "already defined") {
		t.Fatalf("err = %v, want duplicate-market error", err)
	}
}

func TestLoadFolder_FolderProblems(t *testing.T) {
	if _, err := LoadFolder(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Error("missing folder must error")
	}
	empty := t.TempDir()
	if _, err := LoadFolder(empty); err == nil || !strings.Contains(err.Error(), "no .csv") {
		t.Errorf("empty folder: %v", err)
	}
}

func TestParse_PrecisionPreserved(t *testing.T) {
	dir := t.TempDir()
	price := "17.499999999999999999"
	amount := "0.000000000000000001"
	lvlAmt := "123456789012.345678"
	writeScenario(t, dir, "shib-irt.csv",
		hdr+"0,book,,,,17.412345678901@"+lvlAmt+",\n10,trade,sell,"+price+","+amount+",,\n")
	scs, err := LoadFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := scs[0].Events[0].Bids[0]; got != [2]string{"17.412345678901", lvlAmt} {
		t.Fatalf("level not preserved verbatim: %v", got)
	}
	if tr := scs[0].Events[1]; tr.Price != price || tr.Amount != amount {
		t.Fatalf("trade not preserved verbatim: %+v", tr)
	}
}

// TestCommittedCatalog guards the scenario files shipped in the repo: they must
// always parse, cover distinct markets, and keep their documented count.
func TestCommittedCatalog(t *testing.T) {
	scs, err := LoadFolder(filepath.Join("..", "..", "scenarios", "default"))
	if err != nil {
		t.Fatalf("committed catalog is broken: %v", err)
	}
	if len(scs) < 10 {
		t.Fatalf("catalog has %d scenarios, want >= 10", len(scs))
	}
	for _, sc := range scs {
		if len(sc.Events) == 0 || sc.DurationMs <= 0 {
			t.Errorf("%s: empty or zero-length", sc.File)
		}
	}
}
