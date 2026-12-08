package time

import (
	"strconv"
	"testing"
	stime "time"
)

// Tolerance for wall-clock comparisons. Clock reads can straddle a tick and
// a loaded CI machine can be slow, so bounds are deliberately generous.
const clockSlackMs = 2000

func TestNowMsIsCurrent(t *testing.T) {
	before := stime.Now().UnixMilli()
	got := NowMs()
	after := stime.Now().UnixMilli()

	if got < before-clockSlackMs || got > after+clockSlackMs {
		t.Errorf("NowMs() = %d, want within [%d, %d]", got, before-clockSlackMs, after+clockSlackMs)
	}
}

func TestNowSecIsCurrent(t *testing.T) {
	before := stime.Now().Unix()
	got := NowSec()
	after := stime.Now().Unix()

	if got < before-2 || got > after+2 {
		t.Errorf("NowSec() = %d, want within [%d, %d]", got, before-2, after+2)
	}
}

func TestNowMsAdvances(t *testing.T) {
	first := NowMs()
	second := NowMs()
	if second < first {
		t.Errorf("NowMs went backwards: %d then %d", first, second)
	}
}

func TestFormatDefaultIsRFC3339(t *testing.T) {
	got := Format("")
	if got == "" {
		t.Fatal("Format(\"\") returned empty string")
	}
	parsed, err := stime.Parse(stime.RFC3339, got)
	if err != nil {
		t.Fatalf("Format(\"\") = %q is not RFC3339: %v", got, err)
	}
	delta := stime.Since(parsed)
	if delta < -clockSlackMs*stime.Millisecond || delta > stime.Minute {
		t.Errorf("Format(\"\") parsed to %v, which is not close to now (delta %v)", parsed, delta)
	}
}

func TestFormatCustomLayout(t *testing.T) {
	layouts := []string{
		"2006-01-02",
		"15:04:05",
		"2006/01/02 15:04",
		"Monday, 02 Jan 2006",
	}
	for _, layout := range layouts {
		got := Format(layout)
		if _, err := stime.Parse(layout, got); err != nil {
			t.Errorf("Format(%q) = %q does not round-trip: %v", layout, got, err)
		}
	}
}

func TestFormatLiteralOnlyLayout(t *testing.T) {
	if got := Format("literal"); got != "literal" {
		t.Errorf("Format(\"literal\") = %q, want literal", got)
	}
}

func TestFormatYearMatchesClock(t *testing.T) {
	got, err := strconv.Atoi(Format("2006"))
	if err != nil {
		t.Fatalf("Format(\"2006\") did not produce a year: %v", err)
	}
	want := stime.Now().Year()
	if diff := got - want; diff < -1 || diff > 1 {
		t.Errorf("Format(\"2006\") = %d, want %d", got, want)
	}
}

func TestSleepZeroReturns(t *testing.T) {
	start := stime.Now()
	Sleep(0)
	if elapsed := stime.Since(start); elapsed > stime.Second {
		t.Errorf("Sleep(0) took %v, want immediate return", elapsed)
	}
}

func TestSleepNegativeReturns(t *testing.T) {
	start := stime.Now()
	Sleep(-100)
	if elapsed := stime.Since(start); elapsed > stime.Second {
		t.Errorf("Sleep(-100) took %v, want immediate return", elapsed)
	}
}

func TestSleepWaitsAtLeastRequested(t *testing.T) {
	const ms = 20
	start := stime.Now()
	Sleep(ms)
	elapsed := stime.Since(start)

	if elapsed < ms*stime.Millisecond {
		t.Errorf("Sleep(%d) returned after %v, want at least %dms", ms, elapsed, ms)
	}
	if elapsed > 5*stime.Second {
		t.Errorf("Sleep(%d) took %v, want a generous upper bound of 5s", ms, elapsed)
	}
}

func TestSinceMs(t *testing.T) {
	start := NowMs()
	if got := SinceMs(start); got < 0 {
		t.Errorf("SinceMs(now) = %d, want >= 0", got)
	}

	past := NowMs() - 50
	if got := SinceMs(past); got < 45 || got > 5000 {
		t.Errorf("SinceMs(now-50ms) = %d, want roughly [45, 5000]", got)
	}

	future := NowMs() + 100000
	if got := SinceMs(future); got >= 0 {
		t.Errorf("SinceMs(future) = %d, want negative", got)
	}
}
