package store

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stn1slv/outlookcache/internal/hxstore"
	"github.com/stn1slv/outlookcache/internal/hxtest"
)

const (
	tRoot   = 0x18750001
	tInbox  = 0x18750010
	tSent   = 0x18750020
	tItem   = 0x18800001
	tConv   = 0x18800002
	tParent = 0x18800000 // answered item
)

func u64(v uint64) []byte { return binary.LittleEndian.AppendUint64(nil, v) }
func u32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }

// framing returns an object of the given type with body bytes after the
// 18-byte framing header, padded to at least n bytes.
func framing(id uint64, typ uint16, n int, body []byte) []byte {
	b := make([]byte, max(n, 18+len(body)))
	copy(b, hxstore.FramingMagic())
	binary.LittleEndian.PutUint64(b[4:], id)
	binary.LittleEndian.PutUint16(b[12:], typ)
	binary.LittleEndian.PutUint32(b[14:], uint32(len(b)))
	copy(b[18:], body)
	return b
}

func slotRef(id, owner uint64) []byte {
	return bytes.Join([][]byte{{0x4d, 0}, make([]byte, 8), u64(id), u32(2), u64(owner), u64(id), u64(owner)}, nil)
}

// The u16 in the tail of a folder record, by Outlook version.
const oldTail, v118Tail = 0x04d8, 0x0514

func folderRecord(tail uint16, parent, id uint64, name string) []byte {
	return bytes.Join([][]byte{
		{0x01, 0x8c, 0x05, 0, 0, 0x05, 0x00, byte(tail), byte(tail >> 8), 0x8c, 0x05, 0, 0, 0, 0, 0x4d},
		make([]byte, 9), u64(id),
		{2, 0, 0, 0},
		u64(tRoot), make([]byte, 16),
		{0xe3, 0x01, 0, 0, 0, 0, 0, 0, 0, 0},
		u64(id), make([]byte, 20), // the folder's own list head
		{0xe3, 0x01, 0, 0, 0, 0, 0, 0, 0, 0},
		u64(parent),
		{0x0e, 0x7c, 0x0e, 0x0a, 0x01, 0x01, 0x01, 0x01, 0x00},
		encodeU16(name),
		{0, 0},
	}, nil)
}

func rootPayload() []byte { return rootPayloadTail(oldTail) }

func rootPayloadTail(tail uint16) []byte {
	head := make([]byte, 2048)
	copy(head[861:], slotRef(tInbox, tRoot))
	copy(head[1549:], slotRef(tSent, tRoot))
	rest := bytes.Join([][]byte{
		folderRecord(tail, tRoot, tInbox, "Inbox"),
		encodeU16("/Users/x/Files/S0/7/EFMData/1.dat"),
		{0, 0},
		framing(tRoot, 0x02e0, 40, nil),
	}, nil)
	return bytes.Join([][]byte{head, rest}, nil)
}

func ticksOf(t time.Time) []byte {
	return u64(uint64(t.UnixNano()/100) + ticksUnixEpoch)
}

// The item layouts: older builds and Outlook 16.118.
var old, v118 = &layouts[0], &layouts[1]

// itemPayload builds an item in layout l with To and attachment objects;
// withConv adds a framing for its conversation ID.
func itemPayload(l *itemLayout, sent time.Time, withConv bool) []byte {
	obj := make([]byte, l.minLen+10)
	copy(obj[l.stamp:], []byte{9, 0, 0, 0, 0, 0})
	copy(obj[l.conv:], u64(tConv))
	copy(obj[l.received:], ticksOf(sent.Add(time.Minute)))
	copy(obj[l.sent:], ticksOf(sent))
	copy(obj[l.replyTo:], u64(tParent))
	copy(obj[l.folder:], u64(tInbox))
	obj[l.importance] = 2
	obj[l.attach] = l.attachBit
	obj[l.status] = 0x80 // unread
	put := func(off int, s string) { binary.LittleEndian.PutUint16(obj[off:], uint16(u16Size(s))) }
	put(l.lenSenderAddr, "alice@example.com")
	put(l.lenSenderName, "Alice Example")
	put(l.lenMessageID, "<m1@example.com>")
	put(l.lenSubject, "Quarterly numbers")
	put(l.lenPreview, "short preview")
	put(l.lenClass, "IPM.Note")
	run := bytes.Join([][]byte{u64(tItem), {0, 0, 0xc7, 0, 0, 0, 0, 0, 0, 0, 0, 0}, u64(tConv)}, nil)
	for _, s := range []string{"alice@example.com", "Alice Example", "IPM.Note", "<m1@example.com>", "short preview", "Quarterly numbers", "Quarterly numbers"} {
		run = bytes.Join([][]byte{run, encodeU16(s), {0, 0}}, nil)
	}
	body := bytes.Join([][]byte{obj[18:], run, make([]byte, 8)}, nil)
	to := bytes.Join([][]byte{{0x80, 0, 0x0e, 0x7c, 0x01, 0x12, 0x00}, encodeU16("bob@example.com"), {0, 0}, encodeU16("Bob Other"), {0, 0}}, nil)
	att := make([]byte, 700)
	copy(att[100:], bytes.Join([][]byte{{0x0e, 0x7c, 0x01, 0x12, 0x00}, encodeU16("report.pdf"), {0, 0}}, nil))
	binary.LittleEndian.PutUint32(att[attachSizeAt:], 1234)
	cc := bytes.Join([][]byte{{0x80, 0, 0x0e, 0x7c, 0x01, 0x12, 0x00}, encodeU16("carol@example.com"), {0, 0}, {0x05, 0, 0, 0}}, nil)
	parts := [][]byte{
		framing(tItem, typeMessage, 0, body),
		framing(tItem, typeTo, 0, to),
		framing(tItem, typeCc, 0, cc),
		framing(tItem, typeAttachment, 0, att[18:]),
		framing(tParent, 0x2ec, 40, nil),
	}
	if withConv {
		parts = append(parts, framing(tConv, 0x2ec, 40, nil))
	}
	return bytes.Join(parts, nil)
}

func TestLoadSyntheticStore(t *testing.T) {
	t.Parallel()
	for name, l := range map[string]*itemLayout{"older": old, "16.118": v118} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tail := uint16(oldTail)
			if l == v118 {
				tail = v118Tail
			}
			sent := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
			data := hxtest.FileWithIndex([][]byte{
				hxtest.Block(8, tRoot, rootPayloadTail(tail)),
				hxtest.Block(8, tInbox, framing(tInbox, 0x1e3, 40, nil)),
				hxtest.Block(8, tSent, framing(tSent, 0x1e3, 40, nil)),
				hxtest.Block(8, tItem, itemPayload(l, sent, true)),
			}, []bool{true, true, true, false})
			s, err := Load(data, "t.hxd")
			require.NoError(t, err)

			require.Len(t, s.Accounts, 1)
			a := s.Accounts[0]
			assert.Equal(t, "18750001", a.ID)
			assert.Equal(t, "7", a.Dir)
			assert.Equal(t, map[string]string{"inbox": "18750010", "sent": "18750020"}, a.Roles)

			byID := map[string]Folder{}
			for _, f := range s.Folders {
				byID[f.ID] = f
			}
			assert.Equal(t, Folder{ID: "18750010", AccountID: "18750001", Name: "Inbox", Role: "inbox"}, byID["18750010"])
			assert.Equal(t, "sent", byID["18750020"].Role)

			require.Len(t, s.Messages, 1)
			m := s.Messages[0]
			assert.Equal(t, "18800001", m.ID)
			assert.Equal(t, "18800002", m.ConversationID)
			assert.Equal(t, "18800000", m.ReplyToID)
			assert.Equal(t, "18750010", m.FolderID)
			assert.Equal(t, "18750001", m.AccountID)
			assert.Equal(t, "Quarterly numbers", m.Subject)
			assert.Equal(t, &Recipient{Name: "Alice Example", Address: "alice@example.com"}, m.From)
			assert.Equal(t, []Recipient{{Name: "Bob Other", Address: "bob@example.com"}}, m.To)
			assert.Equal(t, []Recipient{{Address: "carol@example.com"}}, m.Cc, "binary after the address is not a name")
			assert.Equal(t, "short preview", m.Preview)
			assert.Equal(t, "<m1@example.com>", m.MessageID)
			assert.Equal(t, "IPM.Note", m.ItemClass)
			require.NotNil(t, m.Sent)
			assert.True(t, m.Sent.Equal(sent))
			assert.True(t, m.Received.Equal(sent.Add(time.Minute)))
			assert.False(t, m.Read)
			assert.Equal(t, "high", m.Importance)
			assert.True(t, m.HasAttachments)
			assert.Equal(t, []Attachment{{Name: "report.pdf", Size: 1234}}, m.Attachments)
			assert.False(t, m.Confirmed, "the item block has no direct slot")
			assert.Equal(t, 1, s.Stats.Unconfirmed)
			assert.Empty(t, s.Stats.Damage)
			assert.Zero(t, s.Stats.UnknownFolder)
		})
	}
}

func TestLoadCountsMessagesInUnknownFolders(t *testing.T) {
	t.Parallel()
	item := itemPayload(v118, time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC), true)
	copy(item[v118.folder:], u64(tParent)) // a known object without a folder record
	s, err := Load(hxtest.FileWithIndex([][]byte{
		hxtest.Block(8, tRoot, rootPayloadTail(v118Tail)),
		hxtest.Block(8, tInbox, framing(tInbox, 0x1e3, 40, nil)),
		hxtest.Block(8, tItem, item),
	}, []bool{true, true, true}), "t.hxd")
	require.NoError(t, err)
	require.Len(t, s.Messages, 1, "the message is still listed")
	assert.Empty(t, s.Messages[0].AccountID)
	assert.Equal(t, 1, s.Stats.UnknownFolder)
	assert.Zero(t, s.Stats.SkippedRecords)
}

func TestLoadTellsWhyAFolderHasNoName(t *testing.T) {
	t.Parallel()
	const unknownID = 0x18999999
	named := folderRecord(v118Tail, tRoot, tInbox, "Inbox")
	at := bytes.Index(named, []byte{0x0e, 0x7c}) // start of the sort key
	empty := bytes.Join([][]byte{named[:at], make([]byte, 12)}, nil)
	noSeparators := bytes.Clone(named)
	copy(noSeparators[at+4:], []byte{0x02, 0x02, 0x02, 0x02})
	unknownParent := folderRecord(v118Tail, unknownID, tInbox, "Inbox")
	unreadUnknownParent := bytes.Clone(unknownParent)
	copy(unreadUnknownParent[at+4:], []byte{0x02, 0x02, 0x02, 0x02})
	otherOwner := bytes.Clone(named)
	copy(otherOwner[bytes.Index(named, u64(tRoot)):], u64(tSent))

	for name, c := range map[string]struct {
		records [][]byte // one block each
		direct  []bool
		name    string
		cause   NoNameCause
	}{
		"named":                     {[][]byte{named}, []bool{true}, "Inbox", ""},
		"named copy is chosen":      {[][]byte{named, empty}, []bool{true, false}, "Inbox", ""},
		"no record":                 {[][]byte{nil}, []bool{true}, "", NoRecord},
		"unknown parent":            {[][]byte{unknownParent}, []bool{true}, "", RecordNotUsed},
		"owner is not an account":   {[][]byte{otherOwner}, []bool{true}, "", RecordNotUsed},
		"other copy, indexed empty": {[][]byte{named, empty}, []bool{false, true}, "", NameInOtherCopy},
		"other copy, later empty":   {[][]byte{named, empty}, []bool{false, false}, "", NameInOtherCopy},
		"name in an unused copy":    {[][]byte{unknownParent, empty}, []bool{true, true}, "", NameInOtherCopy},
		"unknown form, unused copy": {[][]byte{unreadUnknownParent, empty}, []bool{true, true}, "", NameNotRead},
		"name in an unknown form":   {[][]byte{noSeparators}, []bool{true}, "", NameNotRead},
		"unknown form in one copy":  {[][]byte{noSeparators, empty}, []bool{false, true}, "", NameNotRead},
		"empty":                     {[][]byte{empty, empty}, []bool{true, true}, "", NameEmpty},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			head := make([]byte, 2048)
			copy(head[861:], slotRef(tInbox, tRoot))
			blocks := make([][]byte, 0, len(c.records))
			for _, r := range c.records {
				blocks = append(blocks, hxtest.Block(8, tRoot, bytes.Join([][]byte{
					head, r, make([]byte, 32), framing(tRoot, 0x02e0, 40, nil), framing(tInbox, 0x1e3, 40, nil),
				}, nil)))
			}
			s, err := Load(hxtest.FileWithIndex(blocks, c.direct), "t.hxd")
			require.NoError(t, err)
			require.Len(t, s.Folders, 1)
			assert.Equal(t, Folder{ID: "18750010", AccountID: "18750001", Name: c.name, Role: "inbox", NoName: c.cause}, s.Folders[0])
		})
	}
}

func TestLoadTellsWhyAFolderIsUnknown(t *testing.T) {
	t.Parallel()
	const root2, folder2, folder3, lost = uint64(0x18760001), uint64(0x18760010), uint64(0x18760011), uint64(0x18999999)
	named := func(parent, id uint64, name string) []byte {
		return bytes.ReplaceAll(folderRecord(v118Tail, parent, id, name), u64(tRoot), u64(root2))
	}
	record := func(parent, id uint64) []byte { return named(parent, id, "Old mail") }
	folder := func(id, parent uint64) Folder {
		return Folder{ID: hexID(id), ParentID: hexID(parent), Name: "Old mail"}
	}
	both := bytes.Join([][]byte{record(root2, folder2), record(root2, folder3)}, nil)
	deleted, inbox := map[int]uint64{429: folder2}, map[int]uint64{429: folder3, 861: folder2}
	for name, c := range map[string]struct {
		slots   map[int]uint64 // standard folders of the second mailbox
		records []byte
		noRoot  bool // the block of the second mailbox has another key
		want    []UnknownFolders
		listed  []Folder // folders without an account
	}{
		"mail account": {inbox, both, false, nil, nil},
		"without inbox": {
			deleted, both, false,
			[]UnknownFolders{{Cause: UnknownNoInbox, Owners: 1, Folders: 2, Named: 2, Messages: 2, NamedMessages: 2, RefsAt: []int{429}}},
			[]Folder{folder(folder2, 0), folder(folder3, 0)},
		},
		"no standard folders": {
			nil, both, false,
			[]UnknownFolders{{Cause: UnknownOwner, Owners: 1, Folders: 2, Named: 2, Messages: 2, NamedMessages: 2}},
			[]Folder{folder(folder2, 0), folder(folder3, 0)},
		},
		"standard folders at other offsets": {
			map[int]uint64{437: folder3, 869: folder2},
			both, false,
			[]UnknownFolders{{Cause: UnknownOwner, Owners: 1, Folders: 2, Named: 2, Messages: 2, NamedMessages: 2, RefsAt: []int{437, 869}}},
			[]Folder{folder(folder2, 0), folder(folder3, 0)},
		},
		"owner not found": {
			inbox, both, true,
			[]UnknownFolders{{Cause: UnknownOwnerLost, Owners: 1, Folders: 2, Named: 2, Messages: 2, NamedMessages: 2}},
			[]Folder{folder(folder2, 0), folder(folder3, 0)},
		},
		"parent is listed": {
			nil, bytes.Join([][]byte{record(root2, folder2), record(folder2, folder3)}, nil), false,
			[]UnknownFolders{{Cause: UnknownOwner, Owners: 1, Folders: 2, Named: 2, Messages: 2, NamedMessages: 2}},
			[]Folder{folder(folder2, 0), folder(folder3, folder2)},
		},
		"record without a name": {
			nil, bytes.Join([][]byte{named(root2, folder2, ""), record(folder2, folder3)}, nil), false,
			[]UnknownFolders{{Cause: UnknownOwner, Owners: 1, Folders: 2, Named: 1, Messages: 2, NamedMessages: 1}},
			[]Folder{folder(folder3, 0)},
		},
		"no record": {
			deleted, record(root2, folder2), false,
			[]UnknownFolders{
				{Cause: UnknownNoInbox, Owners: 1, Folders: 1, Named: 1, Messages: 1, NamedMessages: 1, RefsAt: []int{429}},
				{Cause: UnknownNoRecord, Folders: 1, Messages: 1},
			},
			[]Folder{folder(folder2, 0)},
		},
		"unknown parent": {
			deleted, bytes.Join([][]byte{record(lost, folder2), record(lost, folder3)}, nil), false,
			[]UnknownFolders{{Cause: UnknownParent, Owners: 1, Folders: 2, Messages: 2}},
			nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			head := make([]byte, 2048)
			for at, id := range c.slots {
				copy(head[at:], slotRef(id, root2))
			}
			key := root2
			if c.noRoot {
				key = 0x18770001
			}
			blocks := append(make([][]byte, 0, 5),
				hxtest.Block(8, tRoot, rootPayloadTail(v118Tail)),
				hxtest.Block(8, tInbox, framing(tInbox, 0x1e3, 40, nil)),
				hxtest.Block(8, key, bytes.Join([][]byte{
					head, c.records, make([]byte, 32), framing(root2, 0x02e0, 40, nil), framing(folder2, 0x1e3, 40, nil), framing(folder3, 0x1e3, 40, nil),
				}, nil)),
			)
			for i, folder := range []uint64{folder2, folder3} {
				item := bytes.ReplaceAll(itemPayload(v118, time.Date(2019, 1, 2, 3, 0, 0, 0, time.UTC), true), u64(tItem), u64(tItem+0x100+uint64(i)))
				copy(item[v118.folder:], u64(folder))
				blocks = append(blocks, hxtest.Block(8, 0x18900009+uint64(i), item)) // not keyed by the item
			}
			s, err := Load(hxtest.FileWithIndex(blocks, []bool{true, true, true, true, true}), "t.hxd")
			require.NoError(t, err)
			require.Len(t, s.Messages, 2)
			for i := range s.Stats.UnknownFolders { // no body in these stores
				g := &s.Stats.UnknownFolders[i]
				assert.Equal(t, map[string]int{BodyUnparsed: g.Messages}, g.BodyKinds)
				g.BodyKinds = nil
			}
			assert.Equal(t, c.want, s.Stats.UnknownFolders)
			assert.Equal(t, map[BodyCause]int{BodyNoBlock: 2}, s.Stats.UnparsedBodies)
			assert.Empty(t, s.Stats.NoClassBodies)
			var listed []Folder
			for _, f := range s.Folders {
				if f.AccountID == "" {
					listed = append(listed, f)
				}
			}
			assert.Equal(t, c.listed, listed)
			if c.want != nil {
				assert.Equal(t, 2, s.Stats.UnknownFolder, "messages without an account are counted, also in a listed folder")
			}
		})
	}
}

// blockAt returns the file offset of the n-th valid block.
func blockAt(t *testing.T, data []byte, n int) int64 {
	t.Helper()
	var offs []int64
	_, _, err := hxstore.Scan(data, "t", func(b hxstore.Block) error {
		offs = append(offs, b.Offset)
		return nil
	})
	require.NoError(t, err)
	require.Greater(t, len(offs), n)
	return offs[n]
}

func TestLoadKeepsItemWithoutConversationAndSortsDamage(t *testing.T) {
	t.Parallel()
	sent := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	filler := []byte("a block payload that is long enough to compress")
	data := hxtest.FileWithIndex([][]byte{
		hxtest.Block(8, tRoot, rootPayload()),
		hxtest.Block(8, tInbox, framing(tInbox, 0x1e3, 40, nil)),
		hxtest.Block(8, tItem, itemPayload(old, sent, false)),
		hxtest.Block(8, 0x18900001, filler),  // damaged, in a direct slot
		hxtest.Block(8, 0x18900002, filler),  // damaged, no direct slot
		hxtest.Block(16, 0x18900003, filler), // damaged type 16
	}, []bool{true, true, true, true, false, false})
	for range 3 { // after each change the next valid block becomes block 3
		data[blockAt(t, data, 3)+0x29] ^= 0xff
	}
	s, err := Load(data, "t.hxd")
	require.NoError(t, err)
	require.Len(t, s.Messages, 1, "an unknown conversation ID must not drop the item")
	m := s.Messages[0]
	assert.Empty(t, m.ConversationID)
	assert.Equal(t, "Quarterly numbers", m.Subject)
	assert.True(t, m.Confirmed)
	assert.Zero(t, s.Stats.Unconfirmed)
	assert.Zero(t, s.Stats.SkippedRecords)
	require.Len(t, s.Stats.Damage, 1)
	assert.Equal(t, 1, s.Stats.UnindexedDamaged)
	assert.Equal(t, 1, s.Stats.UndecodedBlocks)
}

func TestLoadReadFlag(t *testing.T) {
	t.Parallel()
	for name, l := range map[string]*itemLayout{"older": old, "16.118": v118} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			obj := itemPayload(l, time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC), true)
			obj[l.status] = l.readBit
			data := hxtest.FileWithIndex([][]byte{
				hxtest.Block(8, tRoot, rootPayload()),
				hxtest.Block(8, tInbox, framing(tInbox, 0x1e3, 40, nil)),
				hxtest.Block(8, tItem, obj),
			}, []bool{true, true, true})
			s, err := Load(data, "t.hxd")
			require.NoError(t, err)
			require.Len(t, s.Messages, 1)
			assert.True(t, s.Messages[0].Read)
		})
	}
}

func TestLoadCountsItemsWithoutFolder(t *testing.T) {
	t.Parallel()
	obj := itemPayload(old, time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC), true)
	copy(obj[old.folder:], u64(0x18aaaaaa)) // not an object ID of this store
	data := hxtest.FileWithIndex([][]byte{
		hxtest.Block(8, tRoot, rootPayload()),
		hxtest.Block(8, tItem, obj),
	}, []bool{true, true})
	s, err := Load(data, "t.hxd")
	require.NoError(t, err)
	assert.Empty(t, s.Messages)
	assert.Equal(t, 1, s.Stats.SkippedRecords)
}

func TestLoadWithoutUsableIndex(t *testing.T) {
	t.Parallel()
	data := hxtest.FileWithIndex([][]byte{hxtest.Block(8, tRoot, rootPayload())}, []bool{true})
	binary.LittleEndian.PutUint64(data[0x78:], 0) // area B offset broken
	s, err := Load(data, "t.hxd")
	require.NoError(t, err)
	assert.True(t, s.Stats.IndexUnreadable)
	require.Len(t, s.Accounts, 1)
}

func TestVersionBlock(t *testing.T) {
	t.Parallel()
	vs := []objVersion{{block: 100, direct: true}, {block: 200}, {block: 300}, {block: 200, frame: 9}}
	assert.Equal(t, int64(200), versionBlock(vs, 200), "the chosen item's block wins")
	assert.Equal(t, int64(100), versionBlock(vs, 999), "then a direct block")
	assert.Equal(t, int64(200), versionBlock(vs[1:], 999), "then the last block")
	assert.Len(t, inBlock(vs, 200), 2)
}

func TestLoadRejectsOtherVersion(t *testing.T) {
	t.Parallel()
	data := hxtest.FileWithIndex(nil, nil)
	data[8] = 'j'
	_, err := Load(data, "t.hxd")
	require.ErrorIs(t, err, ErrUnsupportedVersion)
}

func TestPickCurrent(t *testing.T) {
	t.Parallel()
	older := itemCopy{stamp: 1, status: 0x82, direct: true}
	newer := itemCopy{stamp: 2, status: 0x80}
	c, confirmed, ambiguous := pickCurrent([]itemCopy{older, newer})
	assert.Equal(t, newer, c, "the stamp decides; the index lags")
	assert.False(t, confirmed)
	assert.False(t, ambiguous)

	tieDirect := itemCopy{stamp: 3, status: 0x82, direct: true}
	tieOther := itemCopy{stamp: 3, status: 0x80}
	c, confirmed, _ = pickCurrent([]itemCopy{tieOther, tieDirect})
	assert.Equal(t, tieDirect, c)
	assert.True(t, confirmed)

	_, _, ambiguous = pickCurrent([]itemCopy{{stamp: 4, status: 0x80}, {stamp: 4, status: 0x82}})
	assert.True(t, ambiguous)

	// Several tied direct copies: a direct copy is returned, and only the
	// direct copies decide ambiguity.
	other := itemCopy{stamp: 5, status: 0x80, block: 1}
	d1 := itemCopy{stamp: 5, status: 0x82, block: 2, direct: true}
	d2 := itemCopy{stamp: 5, status: 0x82, block: 3, direct: true}
	c, confirmed, ambiguous = pickCurrent([]itemCopy{other, d1, d2})
	assert.Equal(t, d1, c)
	assert.True(t, confirmed)
	assert.False(t, ambiguous)
}

func TestReadRecipientsDedupes(t *testing.T) {
	t.Parallel()
	obj := bytes.Join([][]byte{
		{0x0e, 0x7c, 0x01, 0x12, 0x00},
		encodeU16("alice@example.com"),
		{0, 0},
		encodeU16("Alice"),
		{0, 0},
		{0x02, 0, 0, 0},
		encodeU16("alice@example.com"),
		{0, 0},
		{0x03, 0, 0, 0},
		encodeU16("carol@example.com"),
		{0, 0},
		{0, 0},
	}, nil)
	assert.Equal(t, []Recipient{{"Alice", "alice@example.com"}, {"", "carol@example.com"}}, ParseRecipients(obj))
}

func TestTicksRejectsImplausible(t *testing.T) {
	t.Parallel()
	assert.Nil(t, ticks(make([]byte, 8), 0))
	assert.Nil(t, ticks(ticksOf(time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)), 0))
	got := ticks(ticksOf(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)), 0)
	require.NotNil(t, got)
	assert.Equal(t, 2026, got.Year())
}

// loadItems loads a store with the root, the Inbox and the given item
// blocks; direct says which item blocks have a direct index slot.
func loadItems(t *testing.T, items [][]byte, direct []bool) *Store {
	t.Helper()
	blocks := make([][]byte, 0, 2+len(items))
	blocks = append(blocks, hxtest.Block(8, tRoot, rootPayload()), hxtest.Block(8, tInbox, framing(tInbox, 0x1e3, 40, nil)))
	for _, p := range items {
		blocks = append(blocks, hxtest.Block(8, tItem, p))
	}
	s, err := Load(hxtest.FileWithIndex(blocks, append([]bool{true, true}, direct...)), "t.hxd")
	require.NoError(t, err)
	return s
}

func TestLoadNewerCopyInUnknownLayout(t *testing.T) {
	t.Parallel()
	sent := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	newer := itemPayload(old, sent, false)
	newer[old.stamp] = 10
	anchor := bytes.Join([][]byte{u64(tItem), {0, 0, 0xc7}}, nil)
	newer = bytes.Replace(newer, anchor, bytes.Join([][]byte{u64(tItem), {0, 0, 0xc8}}, nil), 1) // no text anchor
	s := loadItems(t, [][]byte{itemPayload(old, sent, false), newer}, []bool{true, false})
	require.Len(t, s.Messages, 1, "the readable copy is listed")
	assert.False(t, s.Messages[0].Confirmed, "a newer copy may exist")
}

// zeroConvItem returns an item in layout l whose conversation ID is 0 in
// the field and in the text anchor, so it matches the anchor in both
// layouts. Its stamp is 0 too.
func zeroConvItem(l *itemLayout) []byte {
	obj := itemPayload(l, time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC), false)
	copy(obj[l.conv:], make([]byte, 8))
	copy(obj[l.stamp:], make([]byte, 6))
	anchor := bytes.Join([][]byte{u64(tItem), {0, 0, 0xc7, 0, 0, 0, 0, 0, 0, 0, 0, 0}}, nil)
	return bytes.Replace(obj, append(bytes.Clone(anchor), u64(tConv)...), append(bytes.Clone(anchor), u64(0)...), 1)
}

func TestLoadZeroConversationInBothLayouts(t *testing.T) {
	t.Parallel()
	for name, l := range map[string]*itemLayout{"older": old, "16.118": v118} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			obj := zeroConvItem(l)
			assert.Equal(t, l, &layouts[layoutOf(obj, tItem)], "the class length entry decides")
			s := loadItems(t, [][]byte{obj}, []bool{true})
			require.Len(t, s.Messages, 1)
			assert.Equal(t, "18750010", s.Messages[0].FolderID)
			assert.Equal(t, "Quarterly numbers", s.Messages[0].Subject)

			text, ok := ParseItemText(obj, tItem, 0)
			require.True(t, ok)
			assert.Equal(t, "Quarterly numbers", text.Subject, "ParseItemText uses the same layout")
		})
	}
}

func TestDiagnoseCountsLayouts(t *testing.T) {
	t.Parallel()
	sent := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	moved := itemPayload(v118, sent, true) // a layout with the conversation ID 8 bytes higher
	copy(moved[v118.conv:], make([]byte, 8))
	copy(moved[v118.conv+8:], u64(tConv))
	data := hxtest.FileWithIndex([][]byte{
		hxtest.Block(8, tRoot, rootPayloadTail(v118Tail)),
		hxtest.Block(8, tItem, itemPayload(old, sent, true)),
		hxtest.Block(8, tItem, itemPayload(v118, sent, true)),
		hxtest.Block(8, tItem, moved),
		hxtest.Block(8, tItem, framing(tItem, typeMessage, 100, nil)),
	}, []bool{true, true, true, true, true})
	data[8] = 'j' // Load refuses this format version
	_, err := Load(data, "t.hxd")
	require.ErrorIs(t, err, ErrUnsupportedVersion)

	d, err := Diagnose(data)
	require.NoError(t, err)
	assert.Equal(t, Diagnosis{
		Layouts: map[string]int{"16.115": 1, "16.118": 1}, UnknownLayout: 1,
		ConversationAt: map[int]int{v118.conv + 8: 1}, TooShort: 1, FolderRecords: 1,
	}, d)
}

func TestDiagnoseCountsConversationsLikeItems(t *testing.T) {
	t.Parallel()
	sent := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	like := itemPayload(v118, sent, true)
	copy(like[convAccountAt:], u64(tRoot)) // Load takes it for a conversation
	conversation := make([]byte, 2000)
	copy(conversation[convAccountAt-18:], u64(tRoot))
	root := hxtest.Block(8, tRoot, rootPayloadTail(v118Tail))
	inbox := hxtest.Block(8, tInbox, framing(tInbox, 0x1e3, 40, nil))
	for name, c := range map[string]struct {
		blocks                   [][]byte
		conversations, likeItems int
		messages                 int
	}{
		"only the conversation form": {[][]byte{hxtest.Block(8, tItem, like), hxtest.Block(8, tItem, like)}, 2, 1, 0},
		"also the item form":         {[][]byte{hxtest.Block(8, tItem, like), hxtest.Block(8, tItem, itemPayload(v118, sent, true))}, 1, 0, 1},
		"a conversation":             {[][]byte{hxtest.Block(8, tConv, framing(tConv, typeMessage, 0, conversation))}, 1, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			blocks := append([][]byte{root, inbox}, c.blocks...)
			data := hxtest.FileWithIndex(blocks, make([]bool, len(blocks)))
			d, err := Diagnose(data)
			require.NoError(t, err)
			assert.Equal(t, c.conversations, d.Conversations)
			assert.Equal(t, c.likeItems, d.ConversationsLikeItems)
			s, err := Load(data, "t.hxd")
			require.NoError(t, err)
			assert.Len(t, s.Messages, c.messages)
			assert.Zero(t, s.Stats.SkippedRecords)
		})
	}
}
