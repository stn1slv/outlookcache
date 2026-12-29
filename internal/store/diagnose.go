package store

import (
	"bytes"
	"encoding/binary"

	"github.com/stn1slv/outlookcache/internal/hxstore"
)

// Diagnosis tells how well the record layouts of this package fit a store.
// It holds only counts and offsets, never IDs or text.
type Diagnosis struct {
	// Layouts counts the item copies of each known layout.
	Layouts map[string]int `json:"layouts"`
	// UnknownLayout counts item copies that match no known layout.
	UnknownLayout int `json:"unknown_layout"`
	// ConversationAt counts, for the copies in UnknownLayout, the offsets
	// where the conversation ID of the text anchor is found. It shows how
	// far the fields moved.
	ConversationAt map[int]int `json:"unknown_layout_conversation_at,omitempty"`
	// Conversations counts copies in the conversation form.
	Conversations int `json:"conversations"`
	// ConversationsLikeItems counts the objects that Load takes for a
	// conversation, although they also fit an item layout, and that have no
	// copy in the item form. Such a message would be missing in the lists.
	// It is not known if real conversations can match too, so Doctor does
	// not report it as a problem.
	ConversationsLikeItems int `json:"conversations_like_items"`
	// TooShort counts message objects shorter than every known layout.
	TooShort int `json:"too_short"`
	// FolderRecords counts the copies of readable folder records.
	FolderRecords int `json:"folder_records"`
}

// Diagnose checks the record layouts on a snapshot of HxStore.hxd. Unlike
// Load it accepts every format version, so it also works on a store that
// Load refuses.
func Diagnose(data []byte) (Diagnosis, error) {
	d := Diagnosis{Layouts: map[string]int{}, ConversationAt: map[int]int{}}
	for _, l := range layouts {
		d.Layouts[l.name] = 0
	}
	type copyInfo struct {
		id      uint64
		account uint64 // u64 at +32: an ID only in the conversation form
		folder  uint64 // only with a known layout
		layout  int
		convAt  int
	}
	ids := idSpace{}
	var copies []copyInfo
	_, _, err := hxstore.Scan(data, "", func(b hxstore.Block) error {
		d.FolderRecords += len(ReadFolderRecords(b.Payload))
		hxstore.ForEachFraming(b.Payload, func(f hxstore.Framing) {
			ids[f.ID] = true
			switch {
			case f.Type != typeMessage:
				return
			case len(f.Data) < layouts[0].minLen:
				d.TooShort++
				return
			}
			c := copyInfo{id: f.ID, account: binary.LittleEndian.Uint64(f.Data[convAccountAt:]), layout: layoutOf(f.Data, f.ID), convAt: -1}
			if c.layout < 0 {
				c.convAt = conversationAt(f.Data, f.ID)
			} else {
				c.folder = binary.LittleEndian.Uint64(f.Data[layouts[c.layout].folder:])
			}
			copies = append(copies, c)
		})
		return nil
	})
	if err != nil {
		return Diagnosis{}, err
	}
	items, likeItems := map[uint64]bool{}, map[uint64]bool{}
	for _, c := range copies {
		if !ids.has(c.account) {
			items[c.id] = true
		}
		switch {
		case ids.has(c.account):
			d.Conversations++
			if c.layout >= 0 && ids.has(c.folder) {
				likeItems[c.id] = true
			}
		case c.layout >= 0:
			d.Layouts[layouts[c.layout].name]++
		default:
			d.UnknownLayout++
			if c.convAt >= 0 {
				d.ConversationAt[c.convAt]++
			}
		}
	}
	for id := range likeItems {
		if !items[id] {
			d.ConversationsLikeItems++
		}
	}
	return d, nil
}

// conversationAt returns the first offset before the text anchor of an item
// that holds the conversation ID of the anchor, or -1.
func conversationAt(obj []byte, id uint64) int {
	head := textAnchor(id, 0)
	head = head[:len(head)-8] // the anchor without the conversation ID
	p := bytes.Index(obj, head)
	if p < 0 || p+len(head)+8 > len(obj) {
		return -1
	}
	conv := obj[p+len(head) : p+len(head)+8]
	if binary.LittleEndian.Uint64(conv) == 0 {
		return -1
	}
	return bytes.Index(obj[:p], conv)
}
