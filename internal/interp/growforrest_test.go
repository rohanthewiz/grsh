package interp

import (
	"bytes"
	"testing"
)

// growForRest's estimate (N-030). Its two callers -- sortMapKeys' text
// fallback over a map's keys, and appendStructKeyedMap over its values --
// both render n instances of one type and call it after the first, so the
// claim to pin is: for entries as wide as the first, the rest fit without
// another reallocation, and the content already written survives.
func TestGrowForRestHoldsTheRest(t *testing.T) {
	for _, c := range []struct {
		name  string
		first string
		n     int
	}{
		{"typical", "P{X: 12, Y: \"ab\"}", 1000},
		{"one entry", "abc", 1},
		{"empty first entry", "", 50},
		{"wide entries", string(bytes.Repeat([]byte("x"), 4096)), 64},
	} {
		t.Run(c.name, func(t *testing.T) {
			buf := []byte(c.first)
			buf = growForRest(buf, c.n)
			if string(buf) != c.first {
				t.Fatalf("content changed: %q", buf)
			}
			need := c.n * len(c.first)
			if cap(buf) < need {
				t.Errorf("cap %d < %d: entries as wide as the first would reallocate", cap(buf), need)
			}
			// The headroom is for SPREAD: an eighth over, plus a floor so a
			// tiny or empty first entry still leaves room to start.
			if cap(buf) < len(c.first)+16 {
				t.Errorf("cap %d leaves no headroom over %d", cap(buf), len(c.first))
			}
			before := &buf[:cap(buf)][0]
			for i := 1; i < c.n; i++ {
				buf = append(buf, c.first...)
			}
			if cap(buf) > 0 && &buf[:1][0] != before {
				t.Error("appending the rest reallocated the slab")
			}
		})
	}
}

// Why there is no caller-level allocation test here: a render of a
// struct-keyed map allocates per entry for reasons that have nothing to
// do with the slab (key slices, the decode arena), so counting a whole
// render's allocations at two sizes cannot isolate the slab's growth --
// it was tried, and a 1024-entry map allocates more than a 16-entry one
// with or without the estimate. The estimate is pinned above, where it
// is observable, and both callers use it identically: one call after
// their first entry, over entries of one type.
