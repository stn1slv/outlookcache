package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stn1slv/outlookcache/internal/hxtest"
)

// tickBytes returns t as a .NET tick.
func tickBytes(t time.Time) []byte {
	return u64(uint64(ticksUnixEpoch + t.Unix()*ticksPerSecond))
}

// runOn runs a command on a store with these blocks and returns its output.
func runOn(t *testing.T, blocks [][]byte, args ...string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "x.hxd")
	require.NoError(t, os.WriteFile(f, hxtest.FileWithIndex(blocks, nil), 0o600))
	var out bytes.Buffer
	require.NoError(t, run(context.Background(), append(args, "-file", f), &out))
	return out.String()
}

var gap = []byte{0, 0, 1, 0, 0, 0}

func TestDiffHidesCutTextAndTimes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 24, 21, 12, 37, 0, time.UTC)
	payload := func(name string, at time.Time, tail ...byte) []byte {
		return bytes.Join([][]byte{gap, encodeU16("oc-probe-1"), gap, encodeU16(name), gap, tickBytes(at), gap, tail}, nil)
	}
	diff := func(a, b []byte) string {
		var out bytes.Buffer
		require.NoError(t, diffSnapshots(hxtest.File(hxtest.Block(8, 1, a)), hxtest.File(hxtest.Block(8, 1, b)),
			redactor{marker: markerPrefix, now: now}, keyFilter{}, &out))
		return out.String()
	}
	old := now.Add(-time.Hour)

	got := diff(payload("Margaret Alice", old), payload("Margaret Olive", old))
	lines := regexp.MustCompile(`(?m)^    [ab]: (.*)$`).FindAllStringSubmatch(got, -1)
	require.Len(t, lines, 4, "two letters differ in both copies")
	for _, l := range lines {
		assert.Regexp(t, `^\[txt:\d+\]$`, l[1], "a letter at the cut edge is masked")
	}

	got = diff(payload("Alice", old), payload("Alice", old.Add(time.Second)))
	for _, tick := range [][]byte{tickBytes(old), tickBytes(old.Add(time.Second))} {
		assert.NotContains(t, got, hex.EncodeToString(tick[:2]), "a part of the time")
	}
	assert.Contains(t, got, "[tick:")

	// Bytes that only one copy has are a difference on both sides.
	long, short := payload("Alice", old, 1, 2, 3), payload("Alice", old)
	assert.Contains(t, diff(short, long), "3 differing bytes")
	assert.Contains(t, diff(long, short), "3 differing bytes")
	assert.Contains(t, diff(long, short), "000001000000------", "missing bytes keep the place")
}

func TestRecordsHidesCutTextAndTimes(t *testing.T) {
	t.Parallel()
	recent := tickBytes(time.Now().Add(-time.Hour))
	p := bytes.Join([][]byte{gap, encodeU16("oc-probe-1"), gap, encodeU16("Alice"), gap, recent, {0xee, 0xee}}, nil)
	name := len(encodeU16("oc-probe-1")) + len(gap)
	tick := name + len(encodeU16("Alice")) + len(gap)
	probes := ""
	for _, pr := range [][2]int{{name, 1}, {name, 2}, {name + 1, 3}, {tick, 8}, {tick + 2, 4}, {tick + 8, 2}} {
		probes += "," + strconv.Itoa(pr[0]) + ":" + strconv.Itoa(pr[1])
	}
	got := runOn(t, [][]byte{hxtest.Block(8, 1, p)}, "records", "-marker", "oc-probe", "-probes", probes[1:])
	assert.Contains(t, got, " [txt:1] [txt:2] [txt:3] [tick:8] [tick:4] eeee\n")
}

func TestOffsetsOutsideThePayload(t *testing.T) {
	t.Parallel()
	blocks := [][]byte{hxtest.Block(8, 1, bytes.Join([][]byte{gap, encodeU16("oc-probe-1"), gap}, nil))}
	huge := strconv.Itoa(math.MaxInt)
	assert.NotPanics(t, func() {
		assert.Contains(t, runOn(t, blocks, "find", "-marker", "oc-probe", "-before", huge, "-after", huge), "marker hits: 1")
	})
	assert.NotPanics(t, func() {
		_, err := parseProbes(huge + ":8")
		assert.Error(t, err)
	})
}

func TestFindHidesCutTextAndTimes(t *testing.T) {
	t.Parallel()
	recent := tickBytes(time.Now().Add(-time.Hour))
	old := tickBytes(time.Date(1987, 6, 5, 0, 0, 0, 0, time.UTC))
	p := bytes.Join([][]byte{
		encodeU16("Alice"), gap, encodeU16("oc-probe-1"), gap, recent, gap, old, gap, encodeU16("+31 20 1234567"), gap, recent,
	}, nil)
	blocks := [][]byte{hxtest.Block(8, 1, p)}
	hit := len(encodeU16("Alice")) + len(gap)
	// The window starts inside the name and ends inside the last time.
	got := runOn(t, blocks, "find", "-marker", "oc-probe", "-before", strconv.Itoa(len(gap)+3), "-after", strconv.Itoa(len(p)-hit-4))
	for what, secret := range map[string][]byte{
		"name": {0x65, 0x00}, "recent time": recent[2:6], "old time": old[2:6], "phone number": encodeU16("1234567")[:4],
	} {
		assert.NotContains(t, got, hex.EncodeToString(secret), what)
	}
	assert.Contains(t, got, "[txt:3]")
	assert.Contains(t, got, "+6:tick(recent)")
	assert.Contains(t, got, "tick(old)")

	got = runOn(t, blocks, "find", "-marker", "oc-probe", "-ticks")
	assert.Contains(t, got, ":tick=2", "an exact time only on request")
	assert.NotContains(t, got, hex.EncodeToString(recent[2:6]), "the bytes stay masked")
}

func TestCutNamesInOtherScripts(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 24, 21, 12, 37, 0, time.UTC)
	for _, name := range [][]byte{encodeU16("Иван Петров"), []byte("Иван Петров"), encodeU16("Ελένη"), []byte("Ελένη")} {
		p := bytes.Join([][]byte{name, gap, encodeU16("oc-probe-1"), gap, name, gap}, nil)
		blocks := [][]byte{hxtest.Block(8, 1, p)}
		rel := len(encodeU16("oc-probe-1")) + len(gap)
		at := strconv.Itoa(rel)
		assert.Contains(t, runOn(t, blocks, "records", "-marker", "oc-probe", "-probes", at+":1,"+at+":2"), " [txt:1] [txt:2]\n")

		got := runOn(t, blocks, "find", "-marker", "oc-probe", "-before", strconv.Itoa(len(gap)+2), "-after", strconv.Itoa(rel+2))
		assert.Equal(t, 2, strings.Count(got, "[txt:2]"), "both cut names: %s", got)

		// The last character differs, so the printed part ends inside it.
		other := bytes.Clone(p)
		last := len(p) - len(gap) - 2
		other[last] ^= 0x01
		var out bytes.Buffer
		require.NoError(t, diffSnapshots(hxtest.File(hxtest.Block(8, 1, p)), hxtest.File(hxtest.Block(8, 1, other)),
			redactor{marker: markerPrefix, now: now}, keyFilter{}, &out))
		assert.Equal(t, 2, strings.Count(out.String(), ": [txt:9]\n"), out.String())
	}
}

func TestIDsBeforeAReplyValueStayReadable(t *testing.T) {
	t.Parallel()
	p := append(u64(testConv), 0x00, 0x09, 0x00, 0x2e, 0x00)
	assert.Equal(t, hex.EncodeToString(p), renderHex(p, payloadMask(p)))
}

func TestObjAndFieldcmpHideTimes(t *testing.T) {
	t.Parallel()
	t1, t2 := tickBytes(time.Now().Add(-time.Hour)), tickBytes(time.Now().Add(-26*time.Hour))
	object := func(id uint64, tick []byte) []byte {
		body := make([]byte, 40)
		body[10] = 0x4d
		copy(body[20:], tick)
		copy(body[30:], u32(uint32(id)<<16))
		return hxtest.Block(8, id, hxtest.Framing(id, 0x1e3, 0, body))
	}
	blocks := [][]byte{object(0x18750001, t1), object(0x18750002, t2)}
	word := func(b []byte, i int) string { return " " + hex.EncodeToString([]byte{b[i+1], b[i]}) }

	got := runOn(t, blocks, "fieldcmp", "-type", "1e3")
	for _, tick := range [][]byte{t1, t2} {
		assert.NotContains(t, got, word(tick, 2))
		assert.NotContains(t, got, word(tick, 4))
	}
	assert.Contains(t, got, " tick")
	assert.Contains(t, got, " 0001", "other values stay readable")

	got = runOn(t, blocks, "obj", "-value", "18750001", "-type", "1e3")
	assert.NotContains(t, got, hex.EncodeToString(t1))
	assert.Contains(t, got, "[tick:8]")
}

func TestFramesinIgnoresFalseMarkers(t *testing.T) {
	t.Parallel()
	// The marker bytes, then text where the ID, type and length would be.
	p := bytes.Join([][]byte{hxtest.Framing(0x18750001, 0x1e3, 40, nil), objMagic, []byte("Alice Example <alice@example.com>")}, nil)
	data := hxtest.File(hxtest.Block(8, 1, p))
	var out bytes.Buffer
	require.NoError(t, framesIn(data, 0x1000, &out))
	assert.Contains(t, out.String(), "id=18750001 type=0x01e3 size=40")
	assert.Equal(t, 2, bytes.Count(out.Bytes(), []byte("\n")), "one line for the block and one for the object")
}

func TestProbeNamesHideGluedLowerCaseNames(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"oc-probe-1":                "\"oc-probe-1\"",
		"oc-probe-12 alice example": "\"oc-probe-12\"+" + shape(" alice example"),
		"oc-probe-1-alice":          "\"oc-probe-1\"+" + shape("-alice"),
		"oc-probe-1-alice.txt":      "\"oc-probe-1\"+" + shape("-alice.txt"),
		"oc-probe-0612345678":       "\"oc-probe\"+" + shape("-0612345678"),
		"oc-probe alice":            "\"oc-probe\"+" + shape(" alice"),
		"RE: oc-probe-1":            shape("RE: ") + "+\"oc-probe-1\"",
		"Inbox":                     shape("Inbox"),
	} {
		assert.Equal(t, want, probeText(in), in)
	}
	// The caller typed the marker, so all of it can be printed.
	r := redactor{marker: "oc-probe-1 body"}
	assert.Equal(t, "\"oc-probe-1 body\"+"+shape(" alice"), r.show("OC-probe-1 Body alice"))
}

// testConv is the conversation of all items of itemBlock.
const testConv = 0x18810001

// itemBlock returns the block of an item with a receive time.
func itemBlock(id uint64, subject, preview string, received []byte) []byte {
	return itemBlockIn(0x18750010, id, subject, preview, received)
}

func itemBlockIn(folder, id uint64, subject, preview string, received []byte) []byte {
	obj := make([]byte, msgMinLen)
	copy(obj[itemReceivedAt:], received)
	copy(obj[itemConvAt:], u64(testConv))
	copy(obj[msgFolderAt-itemShift:], u64(folder))
	binary.LittleEndian.PutUint16(obj[lenSubject:], uint16(len(encodeU16(subject))+2))
	binary.LittleEndian.PutUint16(obj[lenPreview:], uint16(len(encodeU16(preview))+2))
	run := bytes.Join([][]byte{u64(id), {0, 0, 0xc7, 0, 0, 0, 0, 0, 0, 0, 0, 0}, u64(testConv)}, nil)
	for _, s := range []string{"IPM.Note", preview, subject} {
		run = append(append(run, encodeU16(s)...), 0, 0)
	}
	return hxtest.Block(8, id, hxtest.Framing(id, 0xc7, 0, bytes.Join([][]byte{obj[18:], run, make([]byte, 8)}, nil)))
}

func TestTicksNeedsAProbeSubject(t *testing.T) {
	t.Parallel()
	received := time.Now().Add(-time.Hour)
	exact := received.UTC().Format("2006-01-02T15:04:05")
	var out bytes.Buffer
	data := hxtest.FileWithIndex([][]byte{itemBlock(0x18800001, "oc-probe-1 plain", "Hello", tickBytes(received))}, nil)
	require.NoError(t, probeTicks(data, 0x18800001, true, time.Now(), &out))
	assert.Contains(t, out.String(), exact)

	out.Reset()
	data = hxtest.FileWithIndex([][]byte{itemBlock(0x18800001, "Budget", "oc-probe-1 quoted in a real mail", tickBytes(received))}, nil)
	require.Error(t, probeTicks(data, 0x18800001, true, time.Now(), &out))
	assert.NotContains(t, out.String(), exact)
}

func TestTicksNeedsAConversationOfProbes(t *testing.T) {
	t.Parallel()
	received := time.Now().Add(-time.Hour)
	obj := make([]byte, msgMinLen)
	copy(obj[msgAccountAt:], u64(0x18750001))
	copy(obj[msgFolderAt:], u64(0x18750010))
	copy(obj[itemReceivedAt+itemShift:], tickBytes(received))
	conversation := hxtest.Block(8, testConv, hxtest.Framing(testConv, 0xc7, 0, obj[18:]))
	probe := itemBlock(0x18800001, "oc-probe-1 plain", "Hello", tickBytes(received))
	ticks := func(blocks ...[]byte) error {
		return probeTicks(hxtest.FileWithIndex(blocks, nil), testConv, true, time.Now(), &bytes.Buffer{})
	}
	require.NoError(t, ticks(conversation, probe))
	require.Error(t, ticks(conversation), "no items")
	// Also a real mail that scanItems leaves out, here for its folder ID.
	for _, folder := range []uint64{0x18750010, 0x35000010, 0} {
		require.Error(t, ticks(conversation, probe, itemBlockIn(folder, 0x18800002, "Budget", "Hello", tickBytes(received))))
	}
}

func TestDiffNoteAfterMissingBytes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 24, 21, 12, 37, 0, time.UTC)
	x := window{payload: append(tickBytes(now.Add(-time.Hour)), make([]byte, 12)...), hit: 10, to: 20}
	got := x.hex(redactor{now: now}, payloadMask(x.payload), -20, -8)
	assert.Equal(t, strings.Repeat("--", 10)+"[tick:2] +10:tick(recent)", got)
}

func TestBytecandHidesTimes(t *testing.T) {
	t.Parallel()
	// Two times whose 16-bit parts are no letters or digits.
	blocks := make([][]byte, 0, 101)
	blocks = append(blocks, itemBlock(0x18800001, "oc-probe-1 plain", "Hello", u64(0x08df250026002680)))
	for i := range 100 {
		blocks = append(blocks, itemBlock(uint64(0x18800002+i), "Budget", "Hello", u64(0x08df210022002280)))
	}
	got := runOn(t, blocks, "bytecand", "-value", "18800001")
	assert.Contains(t, got, "population=100")
	for i := range 8 {
		assert.NotContains(t, got, "+"+strconv.Itoa(itemReceivedAt+i)+" target")
	}
}

func TestTreeFindsIDsOutsideTheUsualRange(t *testing.T) {
	t.Parallel()
	const root, folder = 0x35000001, 0x35000010
	record := bytes.Join([][]byte{
		{0x01, 0x8c, 0x05, 0, 0, 0x05, 0x00, 0xd8, 0x04, 0x8c, 0x05, 0, 0, 0, 0, 0x4d},
		make([]byte, 9), u64(folder), u32(2), u64(root), make([]byte, 16),
		recordHead, u64(root),
		{0x0e, 0x01, 0x01, 0x01, 0x01, 0x00},
		encodeU16("Inbox"),
		{0, 0},
	}, nil)
	got := runOn(t, [][]byte{
		hxtest.Block(8, root, bytes.Join([][]byte{record, hxtest.Framing(root, 0x2e0, 40, nil)}, nil)),
		hxtest.Block(8, folder, hxtest.Framing(folder, 0x1e3, 40, nil)),
	}, "tree")
	assert.Contains(t, got, `35000010 owner=35000001 name="Inbox"`)
}

// recordHead comes before the parent ID in a folder record.
var recordHead = []byte{0xe3, 0x01, 0, 0, 0, 0, 0, 0, 0, 0}
