package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/market"
)

// The child runs with disk sync enabled. Its parent only kills this test's
// process, after an explicit signal. Neither cut relies on a timer or a port.
func TestKillDuringEval(t *testing.T) {
	if file := os.Getenv("ALERT_TEST_CHILD_DB"); file != "" {
		runUntilKilled(t, file)
		return
	}
	for _, cut := range []string{"before-save", "after-save"} {
		t.Run(cut, func(t *testing.T) {
			b := newBench(t)
			level := b.add("EVAL:A", compare(price, "gt", `{"value":100}`))
			average := b.add("EVAL:A", compare(indicatorOperand("sma", "1min"), "gte", `{"value":100}`))
			live := b.add("EUR/USD", compare(price, "crosses_above", `{"value":1}`))
			b.live("EUR/USD", start, 1)
			b.feed("EVAL:A", start, 90)
			b.stop()
			killAt(t, b.file, cut)

			began := time.Now()
			b.start()
			b.live("EUR/USD", start.Add(time.Minute), 1.01)
			if b.fired(live) != "EUR/USD@60" || time.Since(began) > 30*time.Second {
				t.Fatal("existing live rule did not cross on the first recovered tick within 30s")
			}
			checkRecovery(t, b, cut, level.ID)
			// 90, 101 and the last pre-crash tick 112 give 101. The open
			// candle and both closed candles are needed for this first SMA.
			b.feed("EVAL:A", start.Add(3*time.Minute), 113, 90, 120)
			checkOneIndicator(t, b, average.ID, "EVAL:A", 180, 101)
			if got := b.fired(level); got != "EVAL:A@60 EVAL:A@182" {
				t.Fatalf("price alerts after recovery = %q", got)
			}
		})
	}
}

func interruptedBatch() []market.Tick {
	return []market.Tick{
		{Symbol: "EVAL:A", Time: start.Add(time.Minute), Price: 101},
		{Symbol: "EVAL:A", Time: start.Add(2 * time.Minute), Price: 104},
		{Symbol: "EVAL:A", Time: start.Add(150 * time.Second), Price: 112},
	}
}

func runUntilKilled(t *testing.T, file string) {
	b := &bench{t: t, file: file, outside: &outside{}}
	b.start()
	b.db.NoSync = false
	pause := func() {
		fmt.Println("ready to kill")
		_, _ = io.Copy(io.Discard, os.Stdin)
	}
	if os.Getenv("ALERT_TEST_CUT") == "before-save" {
		// Stop inside the writer after the batch changed memory but before
		// the transaction. The real Eval path is exercised at the other cut.
		err := b.send(t.Context(), time.Time{}, func() error {
			for _, tick := range interruptedBatch() {
				b.tick(tick, time.Now())
			}
			pause()
			return nil
		})
		t.Fatalf("writer resumed unexpectedly: %v", err)
	}
	if err := b.Eval(t.Context(), interruptedBatch()); err != nil {
		t.Fatal(err)
	}
	pause()
	t.Fatal("parent closed the pipe without killing the child")
}

func killAt(t *testing.T, file, cut string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestKillDuringEval$")
	child.Env = append(os.Environ(), "ALERT_TEST_CHILD_DB="+file, "ALERT_TEST_CUT="+cut)
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close() }()
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	child.Stderr = &stderr
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	line, readErr := bufio.NewReader(stdout).ReadString('\n')
	killErr := child.Process.Kill()
	waitErr := child.Wait()
	if readErr != nil || strings.TrimSpace(line) != "ready to kill" || killErr != nil || waitErr == nil || ctx.Err() != nil {
		t.Fatalf("cut %s: %q read=%v kill=%v wait=%v stderr=%s", cut, line, readErr, killErr, waitErr, stderr.String())
	}
}

func checkRecovery(t *testing.T, b *bench, cut, id string) {
	t.Helper()
	var priceIDs []string
	for _, a := range b.all() {
		if a.RuleID == id {
			priceIDs = append(priceIDs, a.ID)
		}
	}
	if cut == "before-save" {
		if len(priceIDs) != 0 {
			t.Fatalf("uncommitted alerts survived: %v", priceIDs)
		}
		if err := b.Eval(t.Context(), interruptedBatch()); err != nil {
			t.Fatal(err)
		}
		return
	}
	if len(priceIDs) != 1 {
		t.Fatalf("committed alerts after kill: %v", priceIDs)
	}
	var order *OrderError
	if err := b.Eval(t.Context(), interruptedBatch()); !errors.As(err, &order) || order.Index != 0 {
		t.Fatalf("replaying an older batch after a lost response: %v", err)
	}
	b.restart()
	if got := b.all(); len(got) != 2 || got[0].ID != priceIDs[0] {
		t.Fatalf("replay changed saved alerts: %+v", got)
	}
}
