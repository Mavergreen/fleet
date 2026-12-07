package check

import (
	"path/filepath"
	"sort"
	"testing"
	"time"
)

func TestBudget(t *testing.T) {
	for _, c := range []struct {
		repo  string
		limit time.Duration
	}{{"fd", 500 * time.Millisecond}, {"drydock", 2 * time.Second}} {
		var runs []time.Duration
		for i := 0; i < 5; i++ {
			start := time.Now()
			r, _, err := Load(filepath.Join("testdata", "budget", c.repo))
			if err != nil {
				t.Fatal(err)
			}
			Run(r, nil)
			runs = append(runs, time.Since(start))
		}
		sort.Slice(runs, func(i, j int) bool { return runs[i] < runs[j] })
		if runs[2] > c.limit {
			t.Errorf("%s: median %v over its %v budget", c.repo, runs[2], c.limit)
		}
		t.Logf("%s: median %v", c.repo, runs[2])
	}
}
