// Package store reads mail records from the decoded blocks of an
// HxStore.hxd file (store format version 'i'): accounts, folders and
// message items. Offsets and rules come from docs/STORAGE.md; each one was
// checked on probe messages and on a whole real store.
package store

import (
	"bytes"
	"encoding/binary"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
)

// Object types.
const (
	typeMessage    = 0xc7  // item (message) and conversation forms
	typeTo         = 0xcc  // To list of an item
	typeCc         = 0xcd  // Cc list
	typeBcc        = 0xce  // Bcc list
	typeAttachment = 0x168 // one attachment or inline image of an item
)

// Offsets outside the item layouts.
const (
	convAccountAt = 32  // account root of the conversation form of 0xc7
	attachSizeAt  = 670 // u32 in a 0x168 object (same in both layouts)
)

// itemLayout holds the item-form offsets of a 0xc7 object (the
// conversation form has the same fields 10 bytes higher and the account
// root at +32).
type itemLayout struct {
	name       string // the Outlook version it was measured on
	minLen     int
	stamp      int // 6 bytes
	received   int // .NET ticks
	sent       int // .NET ticks
	folder     int
	conv       int
	replyTo    int // item ID of the answered message (replies)
	importance int
	attach     int  // byte that holds the has-attachments bit
	attachBit  byte // has-attachments bit in that byte
	status     int  // byte that holds the read bit
	readBit    byte // read bit in that byte
	// Length table of the string run (u16 = UTF-16 bytes + 2; 0 or 2 =
	// absent).
	lenMessageID, lenSubject, lenPreview, lenSenderName, lenSenderAddr, lenTopic, lenClass int
}

// layouts are the known item layouts, tried in order. Store format version
// 'i' is used by both, so the layout is found per object (see layoutOf).
var layouts = [...]itemLayout{
	// Older builds (measured with probes on 16.115.1, docs/STORAGE.md).
	{
		name: "16.115", minLen: 1790, stamp: 360, received: 536, sent: 976, folder: 1156, conv: 436, replyTo: 1044,
		importance: 1456, attach: 1758, attachBit: 0x40, status: 1762, readBit: 0x02,
		lenMessageID: 1480, lenSubject: 1512, lenPreview: 1556, lenSenderName: 1640, lenSenderAddr: 1648, lenTopic: 1684,
		lenClass: 1488,
	},
	// Outlook for Mac 16.118: the fields above are 40 bytes higher, but the
	// flag bits moved differently (read: mark-unread probe; attachments:
	// probes and the whole store).
	{
		name: "16.118", minLen: 1830, stamp: 400, received: 576, sent: 1016, folder: 1196, conv: 476, replyTo: 1084,
		importance: 1496, attach: 1799, attachBit: 0x80, status: 1803, readBit: 0x08,
		lenMessageID: 1520, lenSubject: 1552, lenPreview: 1596, lenSenderName: 1680, lenSenderAddr: 1688, lenTopic: 1724,
		lenClass: 1528,
	},
}

// textAnchor is the start of the string run of an item: [item ID]
// [00 00 c7 00 + 8 zero bytes][conversation ID, raw u64].
func textAnchor(id, conv uint64) []byte {
	a := binary.LittleEndian.AppendUint64(nil, id)
	a = append(a, 0, 0, typeMessage, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	return binary.LittleEndian.AppendUint64(a, conv)
}

// layoutOf returns the index of the layout of an item object: a layout
// whose conversation field matches the one in the text anchor. A zero
// conversation field can match in several layouts; then the first one whose
// class length entry matches the item class wins, else the first match. It
// returns -1 when none matches (a conversation form or an unknown layout).
func layoutOf(obj []byte, id uint64) int {
	var found []int
	for k := range layouts {
		l := &layouts[k]
		if len(obj) >= l.minLen && bytes.Contains(obj, textAnchor(id, binary.LittleEndian.Uint64(obj[l.conv:]))) {
			found = append(found, k)
		}
	}
	switch len(found) {
	case 0:
		return -1
	case 1:
		return found[0]
	}
	for _, k := range found {
		l := &layouts[k]
		run, classAt := textRun(obj, id, binary.LittleEndian.Uint64(obj[l.conv:]))
		if classAt >= 0 && int(binary.LittleEndian.Uint16(obj[l.lenClass:])) == u16Size(run[classAt]) {
			return k
		}
	}
	return found[0]
}

// textRun returns the strings after the text anchor of an item and the
// index of the item class in them: the first string that starts with
// "IPM." or "REPORT.", or -1. run is nil when the anchor is not found.
func textRun(obj []byte, id, conv uint64) (run []string, classAt int) {
	anchor := textAnchor(id, conv)
	p := bytes.Index(obj, anchor)
	if p < 0 {
		return nil, -1
	}
	for p += len(anchor); len(run) < 32; {
		s, next, ok := utf16At(obj, p, 32768)
		if !ok {
			break
		}
		run = append(run, s)
		p = next
	}
	for k, s := range run {
		if strings.HasPrefix(s, "IPM.") || strings.HasPrefix(s, "REPORT.") {
			return run, k
		}
	}
	return run, -1
}

// idSpace tells object IDs apart from other u64 values. It is filled from
// the IDs of all framings of the store (see Load), so no fixed range is
// assumed.
type idSpace map[uint64]bool

// has reports whether v is a known object ID. A nil set accepts any
// non-zero value (used before all IDs are known).
func (s idSpace) has(v uint64) bool { return v != 0 && (s == nil || s[v]) }

// itemCopy is the compact metadata of one copy of an item.
type itemCopy struct {
	id, conv, folder uint64
	layout           int // index in layouts
	stamp            uint64
	status           byte
	block            int64
	frame            int // framing offset in the block payload
	direct           bool
}

// pickCurrent returns the copy with the highest stamp; among copies with
// that stamp, a copy in a direct index slot wins. confirmed: the returned
// copy is in a direct slot. ambiguous: the candidates the choice was made
// from (the direct copies when there are any, else all tied copies)
// differ in status or folder.
func pickCurrent(cs []itemCopy) (c itemCopy, confirmed, ambiguous bool) {
	top := cs[0]
	for _, x := range cs {
		if x.stamp > top.stamp {
			top = x
		}
	}
	var tied, direct []itemCopy
	for _, x := range cs {
		if x.stamp == top.stamp {
			tied = append(tied, x)
			if x.direct {
				direct = append(direct, x)
			}
		}
	}
	pool := tied
	if len(direct) > 0 {
		pool, top, confirmed = direct, direct[0], true
	}
	for _, x := range pool {
		if x.status != top.status || x.folder != top.folder {
			ambiguous = true
		}
	}
	return top, confirmed, ambiguous
}

// utf16At decodes a NUL-terminated UTF-16LE string that starts at off and
// returns it with the offset after the terminator. ok is false when no
// terminator is found within max units.
func utf16At(b []byte, off, maxUnits int) (s string, next int, ok bool) {
	e := off
	for e+2 <= len(b) && (b[e] != 0 || b[e+1] != 0) {
		e += 2
		if (e-off)/2 > maxUnits {
			return "", 0, false
		}
	}
	if e+2 > len(b) {
		return "", 0, false
	}
	return decodeU16(b[off:e]), e + 2, true
}

func decodeU16(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}

func u16Size(s string) int { return 2*len(utf16.Encode([]rune(s))) + 2 }

// ItemText holds the strings of an item. Empty means absent or not found.
type ItemText struct {
	SenderAddr, SenderName, Class, MessageID, Preview, Subject string
}

// ParseItemText reads the string run of an item object (item form) that
// follows the anchor [item ID][00 00 c7 00 + 8 zero bytes][conversation
// ID], where conv is the raw u64 in the conversation field of one of the
// known layouts. It uses the length table of that layout: the
// class is the first string that starts with "IPM." or "REPORT."; every
// other field is the nearest unused string whose size matches its entry
// (sender before the class; preview after it; subject and topic after it
// first, then before it), and the Message-ID is the last fitting one of the
// IDs after the class. Without a subject, the topic is
// used.
func ParseItemText(obj []byte, id, conv uint64) (ItemText, bool) {
	k := layoutOf(obj, id)
	if k < 0 || binary.LittleEndian.Uint64(obj[layouts[k].conv:]) != conv {
		return ItemText{}, false
	}
	return parseItemText(obj, id, conv, &layouts[k])
}

// isMessageID reports the shape of an Internet Message-ID.
func isMessageID(s string) bool {
	return strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") && strings.Contains(s, "@")
}

func parseItemText(obj []byte, id, conv uint64, l *itemLayout) (ItemText, bool) {
	var t ItemText
	run, classAt := textRun(obj, id, conv)
	if classAt < 0 {
		return t, false
	}
	t.Class = run[classAt]
	u16 := func(off int) int { return int(binary.LittleEndian.Uint16(obj[off:])) }
	used := map[int]bool{classAt: true}
	find := func(from, to, length int, accept func(string) bool) string {
		if length <= 2 {
			return ""
		}
		step := 1
		if from > to {
			step = -1
		}
		for k := from; k != to; k += step {
			if k >= 0 && k < len(run) && !used[k] && u16Size(run[k]) == length && (accept == nil || accept(run[k])) {
				used[k] = true
				return run[k]
			}
		}
		return ""
	}
	either := func(length int) string {
		if s := find(classAt+1, len(run), length, nil); s != "" {
			return s
		}
		return find(classAt-1, -1, length, nil)
	}
	t.SenderAddr = find(classAt-1, -1, u16(l.lenSenderAddr), func(s string) bool { return strings.Contains(s, "@") })
	t.SenderName = find(classAt-1, -1, u16(l.lenSenderName), nil)
	// A reply holds the ID of the message it answers right before its own
	// ID, often with the same size, so the last ID in a row that fits wins.
	// The others are marked as used, so that no other field takes them.
	for k, seen := classAt+1, false; k < len(run) && (!seen || isMessageID(run[k])); k++ {
		if isMessageID(run[k]) {
			seen, used[k] = true, true
			if u16Size(run[k]) == u16(l.lenMessageID) {
				t.MessageID = run[k]
			}
		}
	}
	// The preview comes before the subject after the class (positions +1
	// to +4 against +3 and later on the whole store), so it is taken first;
	// when both have the same size the earlier string is the preview.
	t.Preview = find(classAt+1, len(run), u16(l.lenPreview), nil)
	t.Subject = either(u16(l.lenSubject))
	if topic := either(u16(l.lenTopic)); t.Subject == "" {
		t.Subject = topic
	}
	return t, true
}

// Recipient is one entry of a To, Cc or Bcc list.
type Recipient struct {
	Name    string `json:"name,omitempty"`
	Address string `json:"address"`
}

var emailRe = regexp.MustCompile(`^[A-Za-z0-9._%+'=-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*$`)

// printable reports a non-empty string made only of printable characters.
func printable(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < 0x20 || !unicode.IsPrint(r) && r != ' ' {
			return false
		}
	}
	return true
}

// ParseRecipients reads a To/Cc/Bcc object. An entry is a sort key, then
// the address and the display name as adjacent NUL-terminated UTF-16LE
// strings. An address starts after a UTF-16 unit below 0x20 and must look
// like an e-mail address; the name is the string right after its
// terminator when it is printable. Repeated addresses count once.
func ParseRecipients(obj []byte) []Recipient {
	var out []Recipient
	seen := map[string]int{}
	for i := 0; i+4 <= len(obj); i++ {
		if obj[i] != '@' || obj[i+1] != 0 {
			continue
		}
		s := i
		for s-2 >= 0 && binary.LittleEndian.Uint16(obj[s-2:]) >= 0x20 && i-s < 512 {
			s -= 2
		}
		addr, next, ok := utf16At(obj, s, 512)
		if !ok || !emailRe.MatchString(addr) {
			continue
		}
		i = next - 1
		name, after, ok := utf16At(obj, next, 512)
		if ok && printable(name) {
			i = after - 1 // a name that is itself an address is not another entry
		} else {
			name = ""
		}
		key := strings.ToLower(addr)
		if k, dup := seen[key]; dup {
			if out[k].Name == "" {
				out[k].Name = name
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, Recipient{Name: name, Address: addr})
	}
	return out
}

// Attachment is one named attachment or inline image of an item.
type Attachment struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// fileNameRe is the shape of an attachment file name: no control
// characters, no path separators and an extension. macOS allows ':' and
// other characters that Windows does not, so they are accepted.
var fileNameRe = regexp.MustCompile(`^[^\x00-\x1f/\\]{1,255}\.[A-Za-z0-9]{1,10}$`)

// ParseAttachment reads a 0x168 object: the file name is the first string
// that starts right after a UTF-16 unit from 0x01 to 0x1f (the end of a
// sort key) and has the shape of a file name; the size is the u32 at +670.
// A string that only ends in a file name, such as a cache path, is not
// taken. A file name without an extension is not found (UNVERIFIED whether
// Outlook stores such names differently).
func ParseAttachment(obj []byte) (Attachment, bool) {
	for i := 2; i+2 <= len(obj); i++ {
		if obj[i-1] != 0 || obj[i-2] == 0 || obj[i-2] >= 0x20 || obj[i] == 0 && obj[i+1] == 0 {
			continue
		}
		s, _, ok := utf16At(obj, i, 260)
		if !ok || !printable(s) || !fileNameRe.MatchString(s) {
			continue
		}
		a := Attachment{Name: s}
		if len(obj) >= attachSizeAt+4 {
			a.Size = int64(binary.LittleEndian.Uint32(obj[attachSizeAt:]))
		}
		return a, true
	}
	return Attachment{}, false
}
