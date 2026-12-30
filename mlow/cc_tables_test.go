package mlow

import (
	"sync"
	"testing"
)

// The encoder and the decoder of a call reach LoadCcTables at the same time; run with -race.
func TestLoadCcTablesConcurrent(t *testing.T) {
	const n = 8
	var start, done sync.WaitGroup
	start.Add(1)
	got := make([]*CcTables, n)
	for i := range got {
		done.Add(1)
		go func() {
			defer done.Done()
			start.Wait()
			got[i] = LoadCcTables()
		}()
	}
	start.Done()
	done.Wait()
	for i, tb := range got {
		if tb == nil || tb != got[0] {
			t.Fatalf("goroutine %d got table %p, want the shared %p", i, tb, got[0])
		}
	}
}
