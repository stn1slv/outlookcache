package store

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stn1slv/outlookcache/internal/hxtest"
)

const testClassAt = 1893

// bodyRecord builds a body record: u32 size fields before the class, the
// UTF-16 class, a zero unit, then the given fields without terminators.
func bodyRecord(sizes map[int]uint32, fields ...[]byte) []byte {
	pre := make([]byte, testClassAt)
	for at, v := range sizes {
		binary.LittleEndian.PutUint32(pre[testClassAt+at:], v)
	}
	parts := append([][]byte{pre, encodeU16("IPM.Note"), {0, 0}}, fields...)
	return bytes.Join(append(parts, []byte{0, 0}), nil)
}

// bodyHead is a body record followed by an object framing that ends it.
func bodyHead(sizes map[int]uint32, fields ...[]byte) []byte {
	return append(bodyRecord(sizes, fields...), framing(tItem, typeMessage, 40, nil)...)
}

const doc = "<html><body><p>Hello</p></body></html>\r\n"

func TestParseBodyInline(t *testing.T) {
	t.Parallel()
	frag := "<div>new text</div>"
	n := uint32(len(doc)) | 0x80000000
	tests := []struct {
		name string
		head []byte
	}{
		{"body first", bodyHead(map[int]uint32{bodyMainAt: n, bodySecondAt: n}, []byte(doc), []byte(doc))},
		{"fragment sized at -214", bodyHead(map[int]uint32{bodyMainAt: n, bodyPrefixAt: uint32(len(frag))}, []byte(frag), []byte(doc))},
		{"fragment sized at -202", bodyHead(map[int]uint32{bodyMainAt: n, bodySecondAt: uint32(len(frag)) | 0x80000000}, []byte(frag), []byte(doc))},
		{"fragment without a size", bodyHead(map[int]uint32{bodyMainAt: n}, []byte(frag), []byte(doc), []byte("tail"))},
		{"fragment ending in a line break", bodyHead(map[int]uint32{bodyMainAt: n}, []byte(frag+"\r\n"), []byte(doc))},
		{"upper-case end tag and non-ASCII text", bodyHead(map[int]uint32{bodyMainAt: uint32(len("<HTML>Grüße</HTML>")) | 0x80000000}, []byte(frag+"ä"), []byte("<HTML>Grüße</HTML>"))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ref := ParseBody(tt.head)
			require.Equal(t, BodyInline, ref.Kind)
			assert.True(t, isHTMLDoc(ref.HTML))
			assert.Contains(t, []string{doc, "<HTML>Grüße</HTML>"}, string(ref.HTML))
		})
	}
}

func TestParseBodyOtherKinds(t *testing.T) {
	t.Parallel()
	path := func(dir, name string) []byte {
		return append(encodeU16("/Users/x/Library/Files/S0/"+dir+"/EFMData/"+name), 0, 0)
	}
	ext := bodyHead(map[int]uint32{bodyMainAt: 0x8200003e},
		[]byte{0x05, 0}, path("2", "17.dat"), []byte{0x05, 0}, path("2", "18.dat"), []byte{0x05, 0}, path("2", "17.dat"),
		[]byte{0x05, 0}, path("9", "99.dat"), []byte{0x05, 0}, path("2", "../x.dat"))
	assert.Equal(t, BodyRef{Kind: BodyExternal, Dir: "2", File: []string{"17.dat", "18.dat"}}, ParseBody(ext),
		"another folder and a bad name are ignored")

	assert.Equal(t, BodyNone, ParseBody(bodyHead(nil)).Kind)
	assert.Equal(t, BodyRef{Kind: BodyUnparsed, Cause: BodyLayout}, ParseBody(bodyHead(map[int]uint32{bodyMainAt: 0x00001234})), "flag 0 with a size")
	assert.Equal(t, BodyRef{Kind: BodyUnparsed, Cause: BodyNoFile}, ParseBody(bodyHead(map[int]uint32{bodyMainAt: 0x82000010})), "file flag without a path")
	assert.Equal(t, BodyRef{Kind: BodyUnparsed, Cause: BodyLayout}, ParseBody(bodyHead(map[int]uint32{bodyMainAt: 0x5d001234})), "unknown flags")
	assert.Equal(t, BodyRef{Kind: BodyUnparsed, Cause: BodyLayout}, ParseBody(bodyHead(map[int]uint32{bodyMainAt: 0x80000005}, []byte(doc))), "size that is not a document")
	assert.Equal(t, BodyRef{Kind: BodyUnparsed, Cause: BodyNoClass}, ParseBody(make([]byte, 100)), "no class")
	short := bytes.Join([][]byte{make([]byte, 10), encodeU16("IPM.Note")}, nil)
	assert.Equal(t, BodyRef{Kind: BodyUnparsed, Cause: BodyNoClass}, ParseBody(short), "class too close to the start")

	// Text before the class offset is never taken as the class, and paths
	// before the class are ignored.
	rec := bodyHead(map[int]uint32{bodyMainAt: 0x82000010}, []byte{0x05, 0}, path("2", "17.dat"))
	copy(rec[100:], encodeU16("IPM.Decoy"))
	copy(rec[400:], path("9", "99.dat"))
	assert.Equal(t, BodyRef{Kind: BodyExternal, Dir: "2", File: []string{"17.dat"}}, ParseBody(rec))
}

func TestDescribeNoClass(t *testing.T) {
	t.Parallel()
	object := framing(tItem, typeMessage, 40, nil)
	path := encodeU16("/Users/x/Files/S0/2/EFMData/17.dat")
	class := encodeU16("IPM.Note")
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	for name, c := range map[string]struct {
		payload []byte
		want    NoClassBodies
	}{
		"short head":       {join(make([]byte, 300), object), NoClassBodies{HeadMin: 300, HeadMax: 300}},
		"long head":        {join(make([]byte, 3000), object), NoClassBodies{HeadMin: 3000, HeadMax: 3000}},
		"early class":      {join(make([]byte, 1500), class, make([]byte, 484), object), NoClassBodies{EarlyClass: true, HeadMin: 2000, HeadMax: 2000, ClassMin: 1500, ClassMax: 1500}},
		"class in objects": {join(make([]byte, 300), object, class), NoClassBodies{HeadMin: 300, HeadMax: 300}},
		"HTML in the head": {join(make([]byte, 2000), []byte("<HTML>x</HTML>"), object), NoClassBodies{HTML: true, HeadMin: 2014, HeadMax: 2014}},
		"HTML in objects":  {join(make([]byte, 300), object, []byte(doc)), NoClassBodies{HTML: true, HeadMin: 300, HeadMax: 300}},
		"cut HTML":         {join(make([]byte, 300), object, []byte("<html><body>cut")), NoClassBodies{HTML: true, HeadMin: 300, HeadMax: 300}},
		"UTF-16 HTML":      {join(make([]byte, 300), object, encodeU16("<html>x</html>")), NoClassBodies{HTML: true, HeadMin: 300, HeadMax: 300}},
		"path of a file":   {join(make([]byte, 300), object, path), NoClassBodies{File: true, HeadMin: 300, HeadMax: 300}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c.want.Messages, c.want.BlocksMax = 1, 1
			assert.Equal(t, BodyNoClass, ParseBody(c.payload).Cause)
			assert.Equal(t, c.want, describeNoClass(c.payload))
		})
	}
}

func TestGroupNoClass(t *testing.T) {
	t.Parallel()
	assert.Nil(t, groupNoClass(nil))
	assert.Equal(t, []NoClassBodies{
		{Messages: 2, BlocksMax: 3, HeadMin: 100, HeadMax: 300, OtherBlocks: map[string]int{"none": 1}},
		{HTML: true, Messages: 1, HeadMin: 50, HeadMax: 50},
		{EarlyClass: true, Messages: 2, HeadMin: 1900, HeadMax: 2000, ClassMin: 10, ClassMax: 20},
	}, groupNoClass([]NoClassBodies{
		{EarlyClass: true, Messages: 1, HeadMin: 2000, HeadMax: 2000, ClassMin: 10, ClassMax: 10},
		{Messages: 1, BlocksMax: 3, HeadMin: 300, HeadMax: 300},
		{HTML: true, Messages: 1, HeadMin: 50, HeadMax: 50},
		{EarlyClass: true, Messages: 1, HeadMin: 1900, HeadMax: 1900, ClassMin: 20, ClassMax: 20},
		{Messages: 1, HeadMin: 100, HeadMax: 100, OtherBlocks: map[string]int{"none": 1}},
	}))
}

func TestLoadKeepsTheSignsOfTheCurrentBlock(t *testing.T) {
	t.Parallel()
	item := append(make([]byte, 300), itemPayload(old, time.Date(2019, 1, 2, 3, 0, 0, 0, time.UTC), true)...)
	for name, sign := range map[string][]byte{"HTML": []byte(doc), "file": encodeU16("/Users/x/Files/S0/2/EFMData/17.dat")} {
		s, err := Load(hxtest.FileWithIndex([][]byte{
			hxtest.Block(8, tRoot, rootPayload()), hxtest.Block(8, tInbox, framing(tInbox, 0x1e3, 40, nil)),
			hxtest.Block(8, tItem, append(bytes.Clone(item), sign...)), // after the head
			hxtest.Block(8, tItem, make([]byte, 100)),
		}, []bool{true, true, true, false}), "t.hxd")
		require.NoError(t, err, name)
		require.Len(t, s.Messages, 1, name)
		assert.Equal(t, BodyUnparsed, s.Messages[0].BodyKind, name)
		assert.Equal(t, 2, s.Stats.NoClassBodies[0].BlocksMax, name)
	}
}

func TestLoadDescribesBodiesWithoutClass(t *testing.T) {
	t.Parallel()
	item := itemPayload(old, time.Date(2019, 1, 2, 3, 0, 0, 0, time.UTC), true)
	s, err := Load(hxtest.FileWithIndex([][]byte{
		hxtest.Block(8, tRoot, rootPayload()),
		hxtest.Block(8, tInbox, framing(tInbox, 0x1e3, 40, nil)),
		hxtest.Block(8, tItem, append(make([]byte, 300), item...)),
	}, []bool{true, true, true}), "t.hxd")
	require.NoError(t, err)
	require.Len(t, s.Messages, 1)
	assert.Equal(t, BodyNotStored, s.Messages[0].BodyKind)
	assert.Empty(t, s.Stats.UnparsedBodies)
	assert.Equal(t, []NoClassBodies{{Messages: 1, BlocksMax: 1, HeadMin: 300, HeadMax: 300}}, s.Stats.NoClassBodies)
}

func TestLoadFindsABodyInAnotherBlock(t *testing.T) {
	t.Parallel()
	object := framing(tItem, 0x154, 40, nil)
	rec := func(html string) []byte {
		return append(bodyRecord(map[int]uint32{bodyMainAt: uint32(len(html)) | 0x80000000}, []byte(html)), object...)
	}
	item := append(make([]byte, 300), itemPayload(old, time.Date(2019, 1, 2, 3, 0, 0, 0, time.UTC), true)...)
	none := append(bodyRecord(nil), object...) // a record that says that no body is stored
	layout := append(bodyRecord(map[int]uint32{bodyMainAt: 0x5d001234}), object...)
	early := bytes.Join([][]byte{make([]byte, 1500), encodeU16("IPM.Note"), object}, nil)
	path := encodeU16("/Users/x/Files/S0/2/EFMData/17.dat")
	type other struct {
		key     uint64
		payload []byte
		direct  bool
	}
	first, second := strings.Replace(doc, "<html>", "<html><!--1-->", 1), strings.Replace(doc, "<html>", "<html><!--2-->", 1)
	for name, c := range map[string]struct {
		others []other
		want   string // the body
		left   []NoClassBodies
		stored bool // no body was read, but there is a sign of one
	}{
		"in no direct slot":     {[]other{{tItem, rec(first), false}}, first, nil, false},
		"the last one wins":     {[]other{{tItem, rec(first), false}, {tItem, rec(second), false}}, second, nil, false},
		"last direct slot wins": {[]other{{tItem, rec(first), true}, {tItem, rec(second), true}}, second, nil, false},
		"a direct slot wins":    {[]other{{tItem, rec(first), true}, {tItem, rec(second), false}}, first, nil, false},
		"an empty record first": {[]other{{tItem, rec(first), false}, {tItem, none, false}}, first, nil, false},
		"of another item":       {[]other{{0x18900009, rec(first), true}}, "", []NoClassBodies{{Messages: 1, BlocksMax: 1, HeadMin: 300, HeadMax: 300}}, false},
		"no sign of a body":     {[]other{{tItem, item, false}}, "", []NoClassBodies{{Messages: 1, BlocksMax: 2, HeadMin: 300, HeadMax: 300}}, false},
		"other records": {
			[]other{{tItem, none, false}, {tItem, none, true}, {tItem, layout, false}},
			"",
			[]NoClassBodies{{Messages: 1, BlocksMax: 4, HeadMin: 300, HeadMax: 300, OtherBlocks: map[string]int{"none": 1, "unknown_layout": 1}}},
			true,
		},
		"early class": {
			[]other{{tItem, early, false}},
			"",
			[]NoClassBodies{{EarlyClass: true, Messages: 1, BlocksMax: 2, HeadMin: 300, HeadMax: 300, ClassMin: 1500, ClassMax: 1500}},
			true,
		},
		"file path without a class": {
			[]other{{tItem, append(bytes.Clone(object), path...), false}},
			"",
			[]NoClassBodies{{File: true, Messages: 1, BlocksMax: 2, HeadMin: 300, HeadMax: 300}},
			true,
		},
		"HTML without a class": {
			[]other{{tItem, append(bytes.Clone(object), first...), false}},
			"",
			[]NoClassBodies{{HTML: true, Messages: 1, BlocksMax: 2, HeadMin: 300, HeadMax: 300}},
			true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			blocks := [][]byte{
				hxtest.Block(8, tRoot, rootPayload()), hxtest.Block(8, tInbox, framing(tInbox, 0x1e3, 40, nil)), hxtest.Block(8, tItem, item),
			}
			direct := []bool{true, true, true}
			for _, o := range c.others {
				blocks, direct = append(blocks, hxtest.Block(8, o.key, o.payload)), append(direct, o.direct)
			}
			s, err := Load(hxtest.FileWithIndex(blocks, direct), "t.hxd")
			require.NoError(t, err)
			require.Len(t, s.Messages, 1)
			ref, err := s.Body(s.Messages[0].ID)
			require.NoError(t, err)
			assert.Equal(t, s.Messages[0].BodyKind, ref.Kind, "Body agrees with BodyKind")
			assert.Equal(t, c.want, string(ref.HTML))
			assert.Equal(t, c.left, s.Stats.NoClassBodies)
			if c.want == "" {
				if c.stored {
					assert.Equal(t, BodyRef{Kind: BodyUnparsed, Cause: BodyNoClass}, ref)
					assert.Equal(t, map[BodyCause]int{BodyNoClass: 1}, s.Stats.UnparsedBodies)
				} else {
					assert.Equal(t, BodyRef{Kind: BodyNotStored}, ref)
					assert.Empty(t, s.Stats.UnparsedBodies)
				}
				assert.Zero(t, s.Stats.OtherBlockBodies)
				return
			}
			assert.Equal(t, BodyInline, ref.Kind)
			assert.Equal(t, 1, s.Stats.OtherBlockBodies)
			assert.Empty(t, s.Stats.UnparsedBodies)
		})
	}
}

func TestLoadFindsABodyFileInAnotherBlock(t *testing.T) {
	t.Parallel()
	object := framing(tItem, 0x154, 40, nil)
	path := encodeU16("/Users/x/Files/S0/2/EFMData/17.dat")
	external := bytes.Join([][]byte{bodyRecord(map[int]uint32{bodyMainAt: 0x82000044}, []byte{0x05, 0}, path, []byte{0, 0}), object}, nil)
	good := itemPayload(old, time.Date(2019, 1, 2, 3, 0, 0, 0, time.UTC), true)
	for name, c := range map[string]struct {
		item                     []byte
		messages, found, skipped int
	}{
		"message":        {good, 1, 1, 0},
		"skipped record": {bytes.ReplaceAll(good, encodeU16("IPM.Note"), encodeU16("XXX.Note")), 0, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, err := Load(hxtest.FileWithIndex([][]byte{
				hxtest.Block(8, tRoot, rootPayload()), hxtest.Block(8, tInbox, framing(tInbox, 0x1e3, 40, nil)),
				hxtest.Block(8, tItem, append(make([]byte, 300), c.item...)), hxtest.Block(8, tItem, external),
			}, []bool{true, true, true, false}), "t.hxd")
			require.NoError(t, err)
			require.Len(t, s.Messages, c.messages)
			assert.Equal(t, c.found, s.Stats.OtherBlockBodies, "only listed messages count")
			assert.Equal(t, c.skipped, s.Stats.SkippedRecords)
			if c.messages == 0 {
				return
			}
			assert.Equal(t, BodyExternal, s.Messages[0].BodyKind)
			ref, err := s.Body(s.Messages[0].ID)
			require.NoError(t, err)
			assert.Equal(t, BodyRef{Kind: BodyExternal, Dir: "2", File: []string{"17.dat"}}, ref)
		})
	}
}

func TestStoreBody(t *testing.T) {
	t.Parallel()
	_, err := (&Store{}).Body("zz")
	require.ErrorIs(t, err, ErrUnknownMessage)
	_, err = (&Store{}).Body("18800001")
	require.ErrorIs(t, err, ErrUnknownMessage)
}

// loadWithBody loads a store whose item block starts with a body record.
// With foreign, the item copy sits in a block keyed by another ID; own
// adds a separate block keyed by the item ID that holds the body record.
func loadWithBody(t *testing.T, foreign, own bool) *Store {
	t.Helper()
	sent := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	rec := bodyRecord(map[int]uint32{bodyMainAt: uint32(len(doc)) | 0x80000000}, []byte(doc))
	itemKey := uint64(tItem)
	if foreign {
		itemKey = 0x18900009
	}
	blocks := [][]byte{
		hxtest.Block(8, tRoot, rootPayload()),
		hxtest.Block(8, tInbox, framing(tInbox, 0x1e3, 40, nil)),
		hxtest.Block(8, itemKey, append(bytes.Clone(rec), itemPayload(old, sent, true)...)),
	}
	if own {
		blocks = append(blocks, hxtest.Block(8, tItem, append(bytes.Clone(rec), framing(tItem, 0x154, 40, nil)...)))
	}
	data := hxtest.FileWithIndex(blocks, []bool{true, true, true, true})
	s, err := Load(data, "t.hxd")
	require.NoError(t, err)
	require.Len(t, s.Messages, 1)
	return s
}

func TestLoadAndBody(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		foreign, own bool
		want         string
	}{
		{"own block", false, false, BodyInline},
		{"copy in a foreign block, own block present", true, true, BodyInline},
		{"copy in a foreign block only", true, false, BodyUnparsed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := loadWithBody(t, tc.foreign, tc.own)
			m := s.Messages[0]
			assert.Equal(t, tc.want, m.BodyKind)
			ref, err := s.Body(m.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.want, ref.Kind, "Body agrees with BodyKind")
			if tc.want == BodyInline {
				assert.Equal(t, doc, string(ref.HTML))
			}
		})
	}
}

func TestAlternateInlineNote(t *testing.T) {
	t.Parallel()
	const first = "<html><body>Résumé</body></html>\r\n"
	const second = "<html><body>Second</body></html>"
	n := uint32(len(first)) | 0x80000000
	sizes := map[int]uint32{-265: n, -257: n}
	head := bodyHead(sizes, []byte(first), make([]byte, 346), []byte(second))
	ref := ParseBody(append(make([]byte, 55), head...))
	require.Equal(t, BodyInline, ref.Kind)
	assert.Equal(t, first, string(ref.HTML))
	assert.Equal(t, BodyNone, ParseBody(bodyHead(sizes, []byte("missing"), []byte(first))).Kind)
	assert.Equal(t, BodyNone, ParseBody(bodyHead(sizes, []byte("<html>"))).Kind)
}

func TestShiftedBody(t *testing.T) {
	t.Parallel()
	prefix := bytes.Repeat([]byte("A"), bodyShiftSkip)
	field := []byte("<p>a field before the body</p>")
	n := uint32(len(doc)) | 0x80000000
	inline := func(main, off uint32, marker bool) map[int]uint32 {
		sizes := map[int]uint32{bodyMainAt: main, bodyAltMainAt: n, bodyShiftOffAt: off}
		if marker {
			sizes[bodyShiftAt] = bodyShift
		}
		return sizes
	}
	for _, main := range []uint32{0x4900, 0} {
		ref := ParseBody(bodyHead(inline(main, uint32(len(field)), true), prefix, field, []byte(doc)))
		require.Equal(t, BodyInline, ref.Kind)
		assert.Equal(t, doc, string(ref.HTML))
	}
	assert.Equal(t, BodyUnparsed, ParseBody(bodyHead(inline(0x4900, uint32(len(field)), false), prefix, field, []byte(doc))).Kind, "no marker")
	assert.Equal(t, BodyUnparsed, ParseBody(bodyHead(inline(0x4900, uint32(len(field))-1, true), prefix, field, []byte(doc))).Kind, "wrong offset")
	assert.Equal(t, BodyLayout, ParseBody(bodyHead(inline(0x4900, uint32(len(field))-1, true), prefix, field, []byte(doc))).Cause, "wrong offset")
	assert.Equal(t, BodyUnparsed, ParseBody(bodyHead(inline(0x4900, 0x80000000|uint32(len(field)), true), prefix, field, []byte(doc))).Kind, "offset with flags")
	assert.Equal(t, BodyUnparsed, ParseBody(bodyHead(inline(0x4900, 0, true), []byte(doc))).Kind, "body right after the class")

	other := bodyHead(inline(0x4900, uint32(len(field)), true), prefix, field, []byte(doc))
	other[testClassAt+16] = 'X' // the class is no longer exactly IPM.Note
	assert.Equal(t, BodyUnparsed, ParseBody(other).Kind, "other class")
	// The shifted start points at a different document of the same size.
	normal := inline(n, uint32(len(doc)-bodyShiftSkip), true)
	assert.Equal(t, doc, string(ParseBody(bodyHead(normal, []byte(doc), []byte(strings.ToUpper(doc)))).HTML), "the normal body wins")

	path := append(encodeU16("/Users/x/Library/Files/S0/2/EFMData/17.dat"), 0, 0)
	for _, main := range []uint32{0x1234, 0} {
		ext := map[int]uint32{bodyMainAt: main, bodyAltMainAt: 0x8200003e, bodyShiftAt: bodyShift}
		assert.Equal(t, BodyRef{Kind: BodyExternal, Dir: "2", File: []string{"17.dat"}}, ParseBody(bodyHead(ext, []byte{0x05, 0}, path)))
	}
	noPath := map[int]uint32{bodyMainAt: 0, bodyAltMainAt: 0x8200003e, bodyShiftAt: bodyShift}
	assert.Equal(t, BodyNone, ParseBody(bodyHead(noPath)).Kind, "file flag without a path")
	noPath[bodyMainAt] = 0x1234
	assert.Equal(t, BodyRef{Kind: BodyUnparsed, Cause: BodyNoFile}, ParseBody(bodyHead(noPath)), "file flag without a path, with a size")
}

// classRecord is like bodyHead with another item class.
func classRecord(class string, sizes map[int]uint32, fields ...[]byte) []byte {
	pre := make([]byte, testClassAt)
	for at, v := range sizes {
		binary.LittleEndian.PutUint32(pre[testClassAt+at:], v)
	}
	parts := append([][]byte{pre, encodeU16(class), {0, 0}}, fields...)
	return append(bytes.Join(append(parts, []byte{0, 0}), nil), framing(tItem, typeMessage, 40, nil)...)
}

func TestEarlyBody(t *testing.T) {
	t.Parallel()
	field := append(bytes.Repeat([]byte{0xab}, 20), make([]byte, 16)...) // binary, with zero bytes
	n := uint32(len(doc)) | 0x80000000
	early := func(class string, main, prefix uint32) map[int]uint32 {
		return map[int]uint32{
			bodyEarlyAt: bodyEarly, bodyEarlyClassAt: uint32(u16Size(class)),
			bodyEarlyMainAt: main, bodyEarlyPrefixAt: prefix,
		}
	}
	for _, class := range []string{"IPM.Note", "IPM.Schedule.Meeting.Resp.Pos"} {
		ref := ParseBody(classRecord(class, early(class, n, uint32(len(field))), field, []byte(doc), []byte("tail")))
		require.Equal(t, BodyInline, ref.Kind, class)
		assert.Equal(t, doc, string(ref.HTML), class)
		ref = ParseBody(classRecord(class, early(class, n, 0), []byte(doc)))
		assert.Equal(t, doc, string(ref.HTML), "%s: body right after the class", class)
	}

	const note = "IPM.Note"
	layout := BodyRef{Kind: BodyUnparsed, Cause: BodyLayout}
	noMarker := early(note, n, uint32(len(field)))
	delete(noMarker, bodyEarlyAt)
	assert.Equal(t, layout, ParseBody(classRecord(note, noMarker, field, []byte(doc))), "no marker")
	otherSize := early(note, n, uint32(len(field)))
	otherSize[bodyEarlyClassAt]++
	assert.Equal(t, layout, ParseBody(classRecord(note, otherSize, field, []byte(doc))), "size of another class")
	assert.Equal(t, layout, ParseBody(classRecord(note, early(note, n, uint32(len(field))-1), field, []byte(doc))), "wrong prefix size")
	assert.Equal(t, layout, ParseBody(classRecord(note, early(note, n, 0x80000000|uint32(len(field))), field, []byte(doc))), "prefix size with flags")
	assert.Equal(t, layout, ParseBody(classRecord(note, early(note, n+1, 0), []byte(doc))), "size that is not a document")
	assert.Equal(t, layout, ParseBody(classRecord(note, early(note, 0x1234, 0), []byte(doc))), "flag 0 with a size")
	assert.Equal(t, layout, ParseBody(classRecord(note, early(note, 0x5d001234, 0), []byte(doc))), "unknown flags")
	assert.Equal(t, BodyNone, ParseBody(classRecord(note, early(note, 0, 0))).Kind, "no body stored")

	path := append(encodeU16("/Users/x/Library/Files/S0/2/EFMData/17.dat"), 0, 0)
	assert.Equal(t, BodyRef{Kind: BodyExternal, Dir: "2", File: []string{"17.dat"}},
		ParseBody(classRecord(note, early(note, 0x8200003e, 0), []byte{0x05, 0}, path)))
	assert.Equal(t, BodyRef{Kind: BodyUnparsed, Cause: BodyNoFile}, ParseBody(classRecord(note, early(note, 0x8200003e, 0))), "file flag without a path")
}

func TestAfterClassBody(t *testing.T) {
	t.Parallel()
	bin := bytes.Repeat([]byte{0xab}, bodyAfterMax) // no zero byte before the body
	frag := []byte("<div>new text</div>")
	n := uint32(len(doc)) | 0x80000000
	after := func(size, prefix uint32) map[int]uint32 {
		return map[int]uint32{bodyMainAt: n, bodySecondAt: n, bodyAfterAt: size, bodyPrefixAt: prefix}
	}
	for _, class := range []string{"IPM.Note", "IPM.Schedule.Meeting.Request"} {
		ref := ParseBody(classRecord(class, after(bodyAfterMax, 0), bin, []byte(doc), []byte(doc)))
		require.Equal(t, BodyInline, ref.Kind, class)
		assert.Equal(t, doc, string(ref.HTML), class)
	}
	ref := ParseBody(bodyHead(after(bodyAfterMax, uint32(len(frag))), bin, frag, []byte(doc)))
	assert.Equal(t, doc, string(ref.HTML), "a field before the body")

	layout := BodyRef{Kind: BodyUnparsed, Cause: BodyLayout}
	assert.Equal(t, layout, ParseBody(bodyHead(after(0, 0), bin, []byte(doc))), "no size of the binary field")
	assert.Equal(t, layout, ParseBody(bodyHead(after(bodyAfterMax+1, 0), append(bin, 0xab), []byte(doc))), "binary field too long")
	assert.Equal(t, layout, ParseBody(bodyHead(after(bodyAfterMax, 1), bin, []byte(doc))), "wrong prefix size")
	assert.Equal(t, layout, ParseBody(bodyHead(after(bodyAfterMax, 0x82000000), bin, []byte(doc))), "prefix size with other flags")
	// A body that inlineBody finds is taken first.
	upper := strings.ToUpper(doc)
	first := ParseBody(bodyHead(after(bodyAfterMax, uint32(len(doc))-bodyAfterMax), []byte(doc), []byte(upper)))
	assert.Equal(t, doc, string(first.HTML), "the normal body wins")
}
