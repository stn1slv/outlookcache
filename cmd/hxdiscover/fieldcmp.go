package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode"

	"github.com/stn1slv/outlookcache/internal/hxstore"
)

// fieldCompare takes the last folder (class 0x4d) framing of type typ for every ID (framing ID
// equal to the block key, so the object is the main one of its block) and
// prints one line per ID with the u16 values at the offsets that differ
// between IDs. Text spans, and any single u16 that decodes as a letter or
// digit in any script (short names, CJK), are printed as "txt", and the
// parts of a time as "tick".
func fieldCompare(data []byte, typ uint16, w io.Writer) error {
	objs, masks := map[uint64][]byte{}, map[uint64][]hidden{}
	_, _, err := hxstore.Scan(data, "HxStore.hxd", func(b hxstore.Block) error {
		forEachFraming(b.Payload, func(o int, id uint64, ftyp uint16, obj []byte) {
			if ftyp != typ || id != b.Key || len(obj) < 34 || binary.LittleEndian.Uint16(obj[28:]) != 0x4d {
				return
			}
			objs[id] = obj
			masks[id] = payloadMask(b.Payload)[o : o+len(obj)]
		})
		return nil
	})
	if err != nil {
		return err
	}
	ids := make([]uint64, 0, len(objs))
	minLen := -1
	for id, o := range objs {
		ids = append(ids, id)
		if minLen < 0 || len(o) < minLen {
			minLen = len(o)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var offs []int
	for i := 18; i+2 <= minLen; i += 2 {
		first := binary.LittleEndian.Uint16(objs[ids[0]][i:])
		for _, id := range ids[1:] {
			if binary.LittleEndian.Uint16(objs[id][i:]) != first {
				offs = append(offs, i)
				break
			}
		}
	}
	_, _ = fmt.Fprintf(w, "type=0x%x ids=%d min_size=%d differing u16 offsets=%v\n", typ, len(ids), minLen, offs)
	for _, id := range ids {
		o, m := objs[id], masks[id]
		var sb strings.Builder
		for _, i := range offs {
			if m[i] == hiddenTick || m[i+1] == hiddenTick {
				sb.WriteString(" tick")
				continue
			}
			if m[i] != 0 || m[i+1] != 0 || textUnit(binary.LittleEndian.Uint16(o[i:])) {
				sb.WriteString(" txt")
				continue
			}
			_, _ = fmt.Fprintf(&sb, " %04x", binary.LittleEndian.Uint16(o[i:]))
		}
		_, _ = fmt.Fprintf(w, "%x size=%d%s\n", id, len(o), sb.String())
	}
	return nil
}

// textUnit reports a UTF-16 code unit that could be part of a name.
func textUnit(v uint16) bool {
	r := rune(v)
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}
