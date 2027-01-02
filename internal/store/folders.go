package store

import (
	"bytes"
	"encoding/binary"
	"unicode/utf16"
)

var (
	recHead = []byte{0xe3, 0x01, 0, 0, 0, 0, 0, 0, 0, 0}
	recRef  = []byte{0x4d, 0, 0, 0, 0, 0, 0, 0, 0, 0} // before the folder ID
	nineZ   = make([]byte, 9)
)

// maxFolderRecord is the largest distance from the folder ID to the name in
// a folder record (about 1,300 bytes on a real store).
const maxFolderRecord = 4096

// FolderRecord is one copy of a folder record.
type FolderRecord struct {
	ID, Parent, Owner uint64
	Name              string // empty for folders that Outlook stores without a name
	unread            bool   // data that is not a name in a known form is stored in its place
	direct            bool
}

// ReadFolderRecords finds the child folder records in one payload. A folder
// list holds, for each folder: a flag byte, 4 bytes, `05 00`, a u16, 4
// bytes, `00 00 4d`, 9 zero bytes, folder ID, u32 2, owner (account root),
// more fields, then `e3 01` + 8 zero bytes, parent ID, a Windows sort key
// and the name as UTF-16LE ending with 0x0000. The next folder follows at
// once, so a name belongs to the ID before it, not to the ID after it. The
// u16 changes with the Outlook version and is not checked. The fields can
// hold another `e3 01` head with the folder's own ID, which is skipped.
func ReadFolderRecords(p []byte) []FolderRecord {
	var out []FolderRecord
	for at := nextFolderRef(p, 0); at >= 0; {
		next := nextFolderRef(p, at+1)
		end := min(len(p), at+maxFolderRecord)
		if next >= 0 {
			end = min(end, next)
		}
		r := FolderRecord{ID: binary.LittleEndian.Uint64(p[at:]), Owner: binary.LittleEndian.Uint64(p[at+12:])}
		for off := at; ; {
			k := bytes.Index(p[off:end], recHead)
			if k < 0 || off+k+len(recHead)+8 > end {
				break
			}
			off += k + len(recHead)
			if r.Parent = binary.LittleEndian.Uint64(p[off:]); r.Parent != 0 && r.Parent != r.ID {
				rest := p[off+8 : end]
				r.Name = nameAfterSortKey(rest)
				r.unread = r.Name == "" && len(rest) > 0 && rest[0] != 0
				out = append(out, r)
				break
			}
		}
		at = next
	}
	return out
}

// nextFolderRef returns the offset of the next folder ID that starts a
// folder record at or after from, or -1.
func nextFolderRef(p []byte, from int) int {
	for off := from; off < len(p); {
		k := bytes.Index(p[off:], recRef)
		if k < 0 {
			return -1
		}
		at := off + k + len(recRef)
		off += k + 1
		if at >= max(from, 25) && at+20 <= len(p) && p[at-25] <= 1 && p[at-20] == 0x05 && p[at-19] == 0 && p[at-12] == 0 && p[at-11] == 0 &&
			binary.LittleEndian.Uint64(p[at:]) != 0 && binary.LittleEndian.Uint32(p[at+8:]) == 2 {
			return at
		}
	}
	return -1
}

// nameAfterSortKey returns the name that follows a Windows sort key. The key
// ends with four separators `01`, optional weights and one zero byte; other
// fields, or a zero byte in the key, can come before the separators. A record without a name starts with
// a zero byte.
func nameAfterSortKey(b []byte) string {
	if len(b) == 0 || b[0] == 0 {
		return ""
	}
	for start := 0; ; {
		n := bytes.IndexByte(b[start:], 0)
		if n < 0 {
			return ""
		}
		key := b[start : start+n]
		start += n + 1
		if bytes.Count(key, []byte{0x01}) < 4 {
			continue
		}
		if name, _, ok := utf16At(b, start, 512); ok && printable(name) {
			return name
		}
	}
}

// Folder roles by slot offset in the unframed head of an account root
// block (verified: inbox, drafts, sent, deleted, junk, archive; likely:
// outbox).
var roleSlots = map[int]string{
	285: "archive", 429: "deleted", 477: "drafts", 861: "inbox", 909: "junk", 1205: "outbox", 1549: "sent",
}

// readRootSlots reads the role slots of a block whose payload starts with
// an account root record: at each role offset a reference
// [type u16 = 0x4d][8 zero bytes][folder ID][u32 2][owner][folder ID][owner].
// ok is false unless the Inbox slot holds a folder owned by key; the other
// roles are then still returned.
func readRootSlots(p []byte, key uint64) (map[string]uint64, bool) {
	roles := map[string]uint64{}
	for at, role := range roleSlots {
		if id, ok := folderRefAt(p, at, key); ok {
			roles[role] = id
		}
	}
	_, ok := roles["inbox"]
	return roles, ok
}

// folderRefAt reads the reference at offset at (see readRootSlots) to a
// folder owned by key.
func folderRefAt(p []byte, at int, key uint64) (uint64, bool) {
	if at+46 > len(p) || binary.LittleEndian.Uint16(p[at:]) != 0x4d || !bytes.Equal(p[at+2:at+10], nineZ[:8]) ||
		binary.LittleEndian.Uint32(p[at+18:]) != 2 {
		return 0, false
	}
	id := binary.LittleEndian.Uint64(p[at+10:])
	owner := binary.LittleEndian.Uint64(p[at+22:])
	return id, owner == key && binary.LittleEndian.Uint64(p[at+30:]) == id &&
		binary.LittleEndian.Uint64(p[at+38:]) == key
}

// folderRefs returns the offsets of all references to folders owned by key
// in the unframed head of a block. It is never nil.
func folderRefs(p []byte, key uint64) []int {
	hd := headOf(p)
	at := []int{}
	for off := 0; ; off++ {
		k := bytes.Index(hd[off:], recRef)
		if k < 0 {
			return at
		}
		off += k
		if _, ok := folderRefAt(hd, off, key); ok {
			at = append(at, off)
		}
	}
}

var filesS0 = encodeU16("/Files/S0/")

// filesDirs returns the account folder numbers found in UTF-16 paths
// ".../Files/S0/<n>/..." in a payload. A number has at most 9 digits.
func filesDirs(p []byte) []string {
	var out []string
	for off := 0; ; {
		k := bytes.Index(p[off:], filesS0)
		if k < 0 {
			return out
		}
		i := off + k + len(filesS0)
		off = i
		var digits []byte
		for i+1 < len(p) && p[i+1] == 0 && p[i] >= '0' && p[i] <= '9' && len(digits) < 9 {
			digits = append(digits, p[i])
			i += 2
		}
		if len(digits) > 0 && i+1 < len(p) && p[i] == '/' && p[i+1] == 0 {
			out = append(out, string(digits))
		}
	}
}

func encodeU16(s string) []byte {
	var b []byte
	for _, u := range utf16.Encode([]rune(s)) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return b
}
