package listcore

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLimiterAllowsMaxThenRefuses(t *testing.T) {
	now := t0
	l := NewLimiter(func() time.Time { return now })
	for i := 0; i < 3; i++ {
		if !l.Allow("k", 3, time.Hour) {
			t.Fatalf("hit %d refused", i)
		}
	}
	if l.Allow("k", 3, time.Hour) {
		t.Fatal("fourth hit allowed")
	}
}

func TestLimiterWindowSlides(t *testing.T) {
	now := t0
	l := NewLimiter(func() time.Time { return now })
	l.Allow("k", 2, time.Hour)
	now = now.Add(30 * time.Minute)
	l.Allow("k", 2, time.Hour)
	if l.Allow("k", 2, time.Hour) {
		t.Fatal("allowed inside the window")
	}
	now = now.Add(31 * time.Minute) // first hit is now 61 minutes old
	if !l.Allow("k", 2, time.Hour) {
		t.Fatal("refused after the oldest hit aged out")
	}
	if l.Allow("k", 2, time.Hour) {
		t.Fatal("window should be full again")
	}
}

func TestLimiterKeysAreIndependent(t *testing.T) {
	l := NewLimiter(func() time.Time { return t0 })
	l.Allow("a", 1, time.Hour)
	if !l.Allow("b", 1, time.Hour) {
		t.Fatal("key b was limited by key a")
	}
}

func TestLimiterRefusedHitsDoNotExtendTheWindow(t *testing.T) {
	now := t0
	l := NewLimiter(func() time.Time { return now })
	l.Allow("k", 1, time.Hour)
	for i := 0; i < 50; i++ {
		now = now.Add(time.Minute)
		l.Allow("k", 1, time.Hour)
	}
	// 50 minutes in; hammering must not push the unlock time out.
	now = t0.Add(61 * time.Minute)
	if !l.Allow("k", 1, time.Hour) {
		t.Fatal("refused hits were counted")
	}
}

func TestLimiterIsSafeUnderContention(t *testing.T) {
	l := NewLimiter(func() time.Time { return t0 })
	var ok int64
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.Allow("k", 10, time.Hour) {
				atomic.AddInt64(&ok, 1)
			}
		}()
	}
	wg.Wait()
	if ok != 10 {
		t.Fatalf("admitted %d, want 10", ok)
	}
}

func TestLimiterSweepsIdleKeys(t *testing.T) {
	now := t0
	l := NewLimiter(func() time.Time { return now })
	for i := 0; i < 100; i++ {
		l.Allow(string(rune('a'+i%26))+string(rune('a'+i/26)), 1, time.Hour)
	}
	if l.Len() != 100 {
		t.Fatalf("len = %d", l.Len())
	}
	now = now.Add(2 * time.Hour)
	l.Allow("fresh", 1, time.Hour)
	if l.Len() != 1 {
		t.Fatalf("len after sweep = %d", l.Len())
	}
}
