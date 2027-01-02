package main

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"github.com/stn1slv/outlookcache/internal/hxstore"
)

// window is the part of a payload around the first marker hit. It keeps the
// whole payload, because the mask needs it (see payloadMask).
type window struct {
	block    int64
	payload  []byte
	hit      int
	from, to int // payload[from:to] is compared
}

func (x window) data() []byte { return x.payload[x.from:x.to] }

const diffSpan = 4096

func windows(data []byte, marker string, key keyFilter) ([]window, error) {
	needle := encodeU16(marker)
	var out []window
	_, _, err := hxstore.Scan(data, "HxStore.hxd", func(b hxstore.Block) error {
		if !key.match(b.Key) {
			return nil
		}
		k := bytes.Index(asciiLower(b.Payload), needle)
		if k < 0 {
			return nil
		}
		lo, hi := max(0, k-diffSpan), min(len(b.Payload), k+diffSpan)
		out = append(out, window{block: b.Offset, payload: b.Payload, hit: k, from: lo, to: hi})
		return nil
	})
	return out, err
}

// diffSnapshots reports, for every marker window in b that has no identical
// window in a, the byte ranges that differ from the most similar window in a.
func diffSnapshots(a, b []byte, r redactor, key keyFilter, w io.Writer) error {
	wa, err := windows(a, r.marker, key)
	if err != nil {
		return err
	}
	wb, err := windows(b, r.marker, key)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "windows: a=%d b=%d\n", len(wa), len(wb))
	seen := map[string]bool{}
	for _, x := range wa {
		seen[string(x.data())] = true
	}
	for _, y := range wb {
		if seen[string(y.data())] {
			continue
		}
		best, bestN := -1, 1<<30
		for i, x := range wa {
			if n := countDiff(x, y); n < bestN {
				best, bestN = i, n
			}
		}
		if best < 0 {
			_, _ = fmt.Fprintf(w, "\n### new window block@%d (no counterpart)\n", y.block)
			continue
		}
		x := wa[best]
		_, _ = fmt.Fprintf(w, "\n### block@%d vs a:block@%d, %d differing bytes, b.len=%d a.len=%d\n", y.block, x.block, bestN, y.to-y.from, x.to-x.from)
		printRanges(w, r, x, y)
	}
	return nil
}

// at returns the byte at rel, relative to the hit.
func (x window) at(rel int) (byte, bool) {
	i := x.hit + rel
	if i < x.from || i >= x.to {
		return 0, false
	}
	return x.payload[i], true
}

// sameAt reports whether both windows hold the same byte at rel.
func sameAt(x, y window, rel int) bool {
	cx, okx := x.at(rel)
	cy, oky := y.at(rel)
	return okx == oky && cx == cy
}

// span returns the range, relative to the hit, that x or y covers.
func span(x, y window) (lo, hi int) {
	return min(x.from-x.hit, y.from-y.hit), max(x.to-x.hit, y.to-y.hit)
}

func countDiff(x, y window) int {
	n := 0
	lo, hi := span(x, y)
	for rel := lo; rel < hi; rel++ {
		if !sameAt(x, y, rel) {
			n++
		}
	}
	return n
}

func printRanges(w io.Writer, r redactor, x, y window) {
	mx, my := payloadMask(x.payload), payloadMask(y.payload)
	lo, hi := span(x, y)
	for rel, shown := lo, 0; rel < hi && shown < 40; {
		if sameAt(x, y, rel) {
			rel++
			continue
		}
		start := rel
		for rel < hi && !sameAt(x, y, rel) {
			rel++
		}
		from, to := start-8, min(rel, start+24)
		_, _ = fmt.Fprintf(w, "  %+6d len=%d\n    a: %s\n    b: %s\n", start, rel-start, x.hex(r, mx, from, to), y.hex(r, my, from, to))
		shown++
	}
}

// hex prints the bytes from:to, relative to the hit. Bytes outside the
// window are printed as "--", so that both lines stay aligned.
func (x window) hex(r redactor, mask []hidden, from, to int) string {
	from, to = x.hit+from, x.hit+to
	lo, hi := max(from, x.from), min(to, x.to)
	if lo >= hi {
		return strings.Repeat("--", to-from)
	}
	out := strings.Repeat("--", lo-from) + renderHex(x.payload[lo:hi], mask[lo:hi]) + strings.Repeat("--", to-hi)
	return out + r.tickNotes(x.payload, from, lo, hi)
}
