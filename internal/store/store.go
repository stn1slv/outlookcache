package store

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/stn1slv/outlookcache/internal/hxstore"
)

// ErrUnsupportedVersion is returned for store versions other than 'i',
// because every record offset was verified on that version only.
var ErrUnsupportedVersion = errors.New("unsupported HxStore version")

// ErrUnknownMessage is returned for a message ID that the store does not
// list.
var ErrUnknownMessage = errors.New("unknown message")

// Account is a mail account found in the store.
type Account struct {
	ID      string            `json:"id"`
	Dir     string            `json:"dir,omitempty"`     // Files/S0/<dir>
	Address string            `json:"address,omitempty"` // from the Sent folder
	Roles   map[string]string `json:"roles"`             // role -> folder ID
}

// Folder is a mail folder.
type Folder struct {
	ID        string `json:"id"`
	ParentID  string `json:"parent_id,omitempty"`
	AccountID string `json:"account_id"` // "" when the owner is not a known mail account
	Name      string `json:"name"`
	Role      string `json:"role,omitempty"`
	// NoName tells why Name is empty (for Doctor); "" for a folder with a
	// name.
	NoName NoNameCause `json:"-"`
}

// NoNameCause is a fixed word for the reason why a folder has no name.
type NoNameCause string

// Reasons why a folder has no name.
const (
	// NoRecord: no readable folder record; the folder is known only from a
	// role slot of its account.
	NoRecord NoNameCause = "no_record"
	// RecordNotUsed: there is a folder record, but its parent is not a known
	// object or its owner is not a mail account.
	RecordNotUsed NoNameCause = "record_not_used"
	// NameInOtherCopy: the chosen copy of the record has no name, but
	// another copy has one.
	NameInOtherCopy NoNameCause = "name_in_other_copy"
	// NameNotRead: a copy of the record holds data in the place of the name
	// that could not be read as a name, and no copy has a name.
	NameNotRead NoNameCause = "name_not_read"
	// NameEmpty: every copy of the record is stored without a name.
	NameEmpty NoNameCause = "name_empty"
)

// UnknownFolderCause is a fixed word for the reason why the folder of a
// message is not known.
type UnknownFolderCause string

// Reasons why the folder of a message is not known.
const (
	// UnknownNoRecord: no readable record of the folder was found.
	UnknownNoRecord UnknownFolderCause = "no_record"
	// UnknownParent: there is a folder record, but its parent is not a known
	// object.
	UnknownParent UnknownFolderCause = "parent_unknown"
	// UnknownNoInbox: the owner of the folder has other standard folders but
	// no Inbox, so it is not read as a mail account.
	UnknownNoInbox UnknownFolderCause = "account_without_inbox"
	// UnknownOwnerLost: no readable block of the owner of the folder was
	// found, so its standard folders are not known.
	UnknownOwnerLost UnknownFolderCause = "owner_not_found"
	// UnknownOwner: there is a block of the owner of the folder, but no
	// standard folders at the known offsets.
	UnknownOwner UnknownFolderCause = "owner_not_account"
)

// UnknownFolders counts the unknown folders that have the same cause.
type UnknownFolders struct {
	Cause    UnknownFolderCause `json:"cause"`
	Owners   int                `json:"owners"` // different owners in the folder records
	Folders  int                `json:"folders"`
	Named    int                `json:"named"` // folders with a stored name; only the ones in Store.Folders
	Messages int                `json:"messages"`
	// NamedMessages counts the messages in the folders with a stored name.
	NamedMessages int `json:"named_messages"`
	// BodyKinds counts the messages by Message.BodyKind.
	BodyKinds map[string]int `json:"body_kinds"`
	// RefsAt holds the offsets of the folder references in the owners'
	// blocks, in the form of the role slots. In a mail account they include
	// the offsets of the standard folders.
	RefsAt []int `json:"folder_refs_at,omitempty"`
}

// Message is one message item with its current copy.
type Message struct {
	ID             string       `json:"id"`
	ConversationID string       `json:"conversation_id,omitempty"`
	ReplyToID      string       `json:"reply_to_id,omitempty"`
	AccountID      string       `json:"account_id,omitempty"`
	FolderID       string       `json:"folder_id"`
	Subject        string       `json:"subject"`
	From           *Recipient   `json:"from,omitempty"`
	To             []Recipient  `json:"to,omitempty"`
	Cc             []Recipient  `json:"cc,omitempty"`
	Bcc            []Recipient  `json:"bcc,omitempty"`
	Sent           *time.Time   `json:"sent,omitempty"`
	Received       *time.Time   `json:"received,omitempty"`
	Read           bool         `json:"read"`
	Importance     string       `json:"importance,omitempty"`
	HasAttachments bool         `json:"has_attachments"`
	Attachments    []Attachment `json:"attachments,omitempty"`
	Preview        string       `json:"preview,omitempty"`
	MessageID      string       `json:"message_id,omitempty"`
	ItemClass      string       `json:"item_class,omitempty"`
	// BodyKind says where the body is stored: inline, efmdata, none,
	// not_stored or unparsed (see Store.Body).
	BodyKind string `json:"body_kind"`
	// Confirmed is true when the chosen copy is in a direct slot of the
	// block index. An unconfirmed message is usually live (its index entry
	// sits in an overflow bucket) but may be deleted.
	Confirmed bool `json:"confirmed"`
	// Ambiguous is true when copies with the same stamp disagree in read
	// state or folder and the index does not decide.
	Ambiguous bool `json:"ambiguous,omitempty"`
}

// Stats reports what the reader saw and skipped.
type Stats struct {
	ValidBlocks     int              `json:"valid_blocks"`
	UndecodedBlocks int              `json:"undecoded_blocks"` // type-16 blocks (format unknown)
	Damage          []hxstore.Damage `json:"damage,omitempty"` // failing blocks in a direct index slot
	// UnindexedDamaged counts failing blocks without a direct index slot.
	// Most are old copies, but a live block whose index entry sits in an
	// overflow bucket is counted here too.
	UnindexedDamaged int `json:"unindexed_damaged"`
	// SkippedRecords counts items that have no copy with a known folder or
	// whose chosen copy has no readable string run.
	SkippedRecords int `json:"skipped_records"`
	// UnknownFolder counts messages whose folder belongs to no known mail
	// account. An account filter leaves them out. Their folder is in Folders
	// only when its record has a name.
	UnknownFolder int `json:"unknown_folder"`
	Unconfirmed   int `json:"unconfirmed"`
	Ambiguous     int `json:"ambiguous"`
	// UnknownFolders groups the folders of the messages in UnknownFolder by
	// cause (for Doctor).
	UnknownFolders []UnknownFolders `json:"-"`
	// UnparsedBodies counts the messages with an unparsed body by cause (for
	// Doctor).
	UnparsedBodies map[BodyCause]int `json:"-"`
	// NoClassBodies groups the messages without an item class in their block
	// by what their blocks hold (for Doctor).
	NoClassBodies []NoClassBodies `json:"-"`
	// OtherBlockBodies counts the bodies that were read from another block
	// than the one of the current copy, because that one has no body record
	// (for Doctor).
	OtherBlockBodies int `json:"-"`
	// IndexUnreadable is true when the block index has an unexpected
	// layout; every message is then unconfirmed.
	IndexUnreadable bool `json:"index_unreadable,omitempty"`
	// IndexAreasDiffer counts index slots where areas A and B differ; the
	// reader uses area A (which area is current is UNVERIFIED).
	IndexAreasDiffer int `json:"index_areas_differ"`
}

// Store is the decoded content of one HxStore.hxd snapshot. It keeps the
// snapshot bytes to read bodies on demand, so the caller must not change
// the slice passed to Load while the Store is in use.
type Store struct {
	Accounts []Account
	Folders  []Folder
	Messages []Message
	Stats    Stats

	data      []byte
	bodyBlock map[uint64]int64 // message ID -> block that holds its body record
	listed    map[uint64]bool  // IDs of the messages in Messages
	notStored map[uint64]bool  // messages with the body kind BodyNotStored
}

type objVersion struct {
	block  int64
	frame  int
	direct bool
}

// versionBlock chooses the block whose versions of an item's list or
// attachment objects are used: the block of the chosen item copy when it
// holds a version, else the first block in a direct index slot, else the
// last block in file order.
func versionBlock(vs []objVersion, itemBlock int64) int64 {
	for _, v := range vs {
		if v.block == itemBlock {
			return itemBlock
		}
	}
	for _, v := range vs {
		if v.direct {
			return v.block
		}
	}
	return vs[len(vs)-1].block
}

// inBlock returns the versions stored in block.
func inBlock(vs []objVersion, block int64) []objVersion {
	var out []objVersion
	for _, v := range vs {
		if v.block == block {
			out = append(out, v)
		}
	}
	return out
}

type rawItem struct {
	itemCopy
	account uint64 // u64 at +32; must not be an ID for items
}

// Load decodes a snapshot of HxStore.hxd. file names the file in damage
// reports.
func Load(data []byte, file string) (*Store, error) {
	h, err := hxstore.ParseHeader(data)
	if err != nil {
		return nil, err
	}
	if !h.Supported() {
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedVersion, h.Version)
	}
	s := &Store{data: data, bodyBlock: map[uint64]int64{}, listed: map[uint64]bool{}, notStored: map[uint64]bool{}}
	ix, err := hxstore.ReadIndex(data)
	switch {
	case errors.Is(err, hxstore.ErrIndexLayout):
		s.Stats.IndexUnreadable = true
	case err != nil:
		return nil, err
	}
	s.Stats.IndexAreasDiffer = ix.AreasDiffer

	// Pass 1: IDs, compact metadata and small records.
	ids := idSpace{}
	var raws []rawItem
	lists := map[uint16]map[uint64][]objVersion{typeTo: {}, typeCc: {}, typeBcc: {}, typeAttachment: {}}
	var recs []FolderRecord
	roots := map[uint64]rootSeen{}
	noInbox := map[uint64]bool{}            // objects with standard folders but no Inbox
	dirVotes := map[uint64]map[string]int{} // block key -> dir -> votes
	blockKey := map[int64]uint64{}
	ownBlock := map[uint64]objVersion{}    // block key -> its block (direct slot, else last)
	keyBlocks := map[uint64][]objVersion{} // block key -> all its blocks
	st, damage, err := hxstore.Scan(data, file, func(b hxstore.Block) error {
		direct := ix.Direct(b.Offset)
		blockKey[b.Offset] = b.Key
		keyBlocks[b.Key] = append(keyBlocks[b.Key], objVersion{block: b.Offset, direct: direct})
		if old, ok := ownBlock[b.Key]; !ok || direct || !old.direct {
			ownBlock[b.Key] = objVersion{block: b.Offset, direct: direct}
		}
		if roles, ok := readRootSlots(b.Payload, b.Key); ok {
			if old, seen := roots[b.Key]; !seen || direct || !old.direct {
				roots[b.Key] = rootSeen{roles, direct}
			}
		} else if len(roles) > 0 {
			noInbox[b.Key] = true
		}
		for _, d := range filesDirs(b.Payload) {
			if dirVotes[b.Key] == nil {
				dirVotes[b.Key] = map[string]int{}
			}
			dirVotes[b.Key][d]++
		}
		for _, r := range ReadFolderRecords(b.Payload) {
			r.direct = direct
			recs = append(recs, r)
		}
		hxstore.ForEachFraming(b.Payload, func(f hxstore.Framing) {
			ids[f.ID] = true
			if m, ok := lists[f.Type]; ok {
				m[f.ID] = append(m[f.ID], objVersion{b.Offset, f.Offset, direct})
				return
			}
			if f.Type != typeMessage || len(f.Data) < layouts[0].minLen { // the shortest layout
				return
			}
			r := rawItem{account: binary.LittleEndian.Uint64(f.Data[convAccountAt:]), itemCopy: itemCopy{id: f.ID, layout: -1}}
			if k := layoutOf(f.Data, f.ID); k >= 0 {
				l := &layouts[k]
				var sb [8]byte
				copy(sb[:6], f.Data[l.stamp:])
				r.itemCopy = itemCopy{
					id: f.ID, layout: k, conv: binary.LittleEndian.Uint64(f.Data[l.conv:]), folder: binary.LittleEndian.Uint64(f.Data[l.folder:]),
					stamp: binary.LittleEndian.Uint64(sb[:]), status: f.Data[l.status], block: b.Offset, frame: f.Offset, direct: direct,
				}
			}
			raws = append(raws, r)
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Stats.ValidBlocks = st.Valid
	for _, d := range damage {
		switch {
		case d.BlockType == 16:
			s.Stats.UndecodedBlocks++
		case ix.Direct(d.Offset):
			s.Stats.Damage = append(s.Stats.Damage, d)
		default:
			s.Stats.UnindexedDamaged++
		}
	}

	roles := roots2roles(roots)
	folderAccount, folderRecs := s.buildFolders(recs, ids, roles)

	// The folder records by ID, also those with an unknown parent: the one in
	// folderRecs, else one in a direct index slot, else the last one.
	allRecs := map[uint64]FolderRecord{}
	for _, r := range recs {
		if old, ok := allRecs[r.ID]; !ok || r.direct || !old.direct {
			allRecs[r.ID] = r
		}
	}
	maps.Copy(allRecs, folderRecs)

	// Choose the current copy of every item.
	copies := map[uint64][]itemCopy{}
	noFolder := map[uint64]bool{}
	unknown := map[uint64]bool{} // items with a copy in no known layout
	for _, r := range raws {
		switch {
		case ids.has(r.account):
			continue // conversation form
		case r.layout < 0:
			noFolder[r.id], unknown[r.id] = true, true
			continue
		case !ids.has(r.folder):
			noFolder[r.id] = true
			continue
		}
		copies[r.id] = append(copies[r.id], r.itemCopy)
	}
	for id := range noFolder {
		if _, ok := copies[id]; !ok {
			s.Stats.SkippedRecords++
		}
	}
	type chosen struct {
		itemCopy
		confirmed, ambiguous bool
	}
	picks := make(map[uint64]chosen, len(copies))
	// chosenVers holds, per item, the list and attachment versions to read.
	chosenVers := make(map[uint64]map[uint16][]objVersion, len(copies))
	need := map[int64]map[int]bool{} // block -> framing offsets to keep
	want := func(block int64, frame int) {
		if need[block] == nil {
			need[block] = map[int]bool{}
		}
		need[block][frame] = true
	}
	for id, cs := range copies {
		c, conf, amb := pickCurrent(cs)
		// A copy in no known layout may be newer than the chosen one, so the
		// choice is not confirmed.
		picks[id] = chosen{c, conf && !unknown[id], amb}
		want(c.block, c.frame)
		// The body record is in the item's own block: the chosen copy's
		// block when its key is the item ID, else the item's block that the
		// index points at (or the last one).
		if blockKey[c.block] == id {
			s.bodyBlock[id] = c.block
		} else if v, ok := ownBlock[id]; ok {
			s.bodyBlock[id] = v.block
			if need[v.block] == nil {
				need[v.block] = map[int]bool{}
			}
		}
		for _, t := range []uint16{typeTo, typeCc, typeBcc, typeAttachment} {
			vs := lists[t][id]
			if len(vs) == 0 {
				continue
			}
			sel := inBlock(vs, versionBlock(vs, c.block))
			if chosenVers[id] == nil {
				chosenVers[id] = map[uint16][]objVersion{}
			}
			chosenVers[id][t] = sel
			for _, v := range sel {
				want(v.block, v.frame)
			}
		}
	}

	// Pass 2: decode only the blocks that hold chosen objects and keep only
	// those objects.
	bodyOf := map[int64][]uint64{} // block -> items whose body record it holds
	for id, block := range s.bodyBlock {
		bodyOf[block] = append(bodyOf[block], id)
	}
	bodyRef := make(map[uint64]BodyRef, len(picks)) // without the HTML
	noClass := map[uint64]NoClassBodies{}
	frames := map[int64]map[int][]byte{}
	for block, offs := range need {
		b, err := hxstore.DecodeAt(data, block)
		if err != nil {
			return nil, err
		}
		for _, id := range bodyOf[block] {
			ref := ParseBody(b.Payload)
			bodyRef[id] = BodyRef{Kind: ref.Kind, Cause: ref.Cause}
			if ref.Cause == BodyNoClass {
				noClass[id] = describeNoClass(b.Payload)
			}
		}
		m := map[int][]byte{}
		hxstore.ForEachFraming(b.Payload, func(f hxstore.Framing) {
			if offs[f.Offset] {
				m[f.Offset] = f.Data
			}
		})
		frames[block] = m
	}
	obj := func(block int64, frame int) []byte { return frames[block][frame] }

	s.Stats.UnparsedBodies = map[BodyCause]int{}
	var classless []NoClassBodies
	lost := map[uint64]map[string]int{} // unknown folder -> body kind -> messages
	for id, p := range picks {
		o := obj(p.block, p.frame)
		if o == nil {
			s.Stats.SkippedRecords++
			continue
		}
		l := &layouts[p.layout]
		text, ok := parseItemText(o, id, p.conv, l) // the anchor holds the raw value
		if !ok {
			s.Stats.SkippedRecords++
			continue
		}
		if d, ok := noClass[id]; ok {
			ref, block, found, err := otherBody(data, keyBlocks[id], s.bodyBlock[id], &d)
			switch {
			case err != nil:
				return nil, err
			case found:
				s.bodyBlock[id], bodyRef[id] = block, BodyRef{Kind: ref.Kind}
				s.Stats.OtherBlockBodies++
			default:
				classless = append(classless, d)
				if d.empty() {
					s.notStored[id], bodyRef[id] = true, BodyRef{Kind: BodyNotStored}
				}
			}
		}
		conv := p.conv
		if !ids.has(conv) {
			conv = 0
		}
		m := Message{
			ID: hexID(id), ConversationID: hexID(conv), FolderID: hexID(p.folder), AccountID: hexID(folderAccount[p.folder]),
			Subject: text.Subject, Preview: text.Preview, MessageID: text.MessageID, ItemClass: text.Class,
			Read: p.status&l.readBit != 0, HasAttachments: o[l.attach]&l.attachBit != 0,
			Confirmed: p.confirmed, Ambiguous: p.ambiguous, BodyKind: bodyRef[id].Kind,
		}
		if m.BodyKind == "" {
			m.BodyKind = BodyUnparsed // no block keyed by the item ID
		}
		if m.BodyKind == BodyUnparsed {
			s.Stats.UnparsedBodies[cmp.Or(bodyRef[id].Cause, BodyNoBlock)]++
		}
		s.listed[id] = true
		if v := binary.LittleEndian.Uint64(o[l.replyTo:]); ids.has(v) && v != id {
			m.ReplyToID = hexID(v)
		}
		if text.SenderAddr != "" || text.SenderName != "" {
			m.From = &Recipient{Name: text.SenderName, Address: text.SenderAddr}
		}
		m.Sent, m.Received = ticks(o, l.sent), ticks(o, l.received)
		switch o[l.importance] {
		case 0:
			m.Importance = "low"
		case 1:
			m.Importance = "normal"
		case 2:
			m.Importance = "high"
		}
		vers := chosenVers[id]
		for t, dst := range map[uint16]*[]Recipient{typeTo: &m.To, typeCc: &m.Cc, typeBcc: &m.Bcc} {
			for _, v := range vers[t] {
				if ro := obj(v.block, v.frame); ro != nil {
					*dst = ParseRecipients(ro)
					break
				}
			}
		}
		seenAtt := map[Attachment]bool{}
		for _, v := range vers[typeAttachment] {
			if ao := obj(v.block, v.frame); ao != nil {
				if a, ok := ParseAttachment(ao); ok && !seenAtt[a] {
					seenAtt[a] = true
					m.Attachments = append(m.Attachments, a)
				}
			}
		}
		if m.AccountID == "" {
			s.Stats.UnknownFolder++
			if lost[p.folder] == nil {
				lost[p.folder] = map[string]int{}
			}
			lost[p.folder][m.BodyKind]++
		}
		if !m.Confirmed {
			s.Stats.Unconfirmed++
		}
		if m.Ambiguous {
			s.Stats.Ambiguous++
		}
		s.Messages = append(s.Messages, m)
	}
	s.Stats.NoClassBodies = groupNoClass(classless)
	refs, err := s.ownerRefs(lost, folderRecs, ownBlock)
	if err != nil {
		return nil, err
	}
	s.Stats.UnknownFolders = groupUnknown(lost, folderRecs, allRecs, noInbox, refs)
	s.addNamedFolders(lost, folderRecs)
	sort.Slice(s.Messages, func(i, j int) bool { return byNumber(s.Messages[i].ID, s.Messages[j].ID) })
	// Blocks keyed by an item vote for the item's account, like blocks of
	// its folders and of the root.
	owner := make(map[uint64]uint64, len(folderAccount)+len(picks))
	for f, a := range folderAccount {
		owner[f] = a
	}
	for id, p := range picks {
		if a, ok := folderAccount[p.folder]; ok {
			owner[id] = a
		}
	}
	s.buildAccounts(roles, dirVotes, owner)
	s.fillAddresses()
	return s, nil
}

// ownerRefs returns, for each owner of the folders in lost that has a
// readable block, the offsets of the folder references in that block.
func (s *Store) ownerRefs(lost map[uint64]map[string]int, used map[uint64]FolderRecord, ownBlock map[uint64]objVersion) (map[uint64][]int, error) {
	refs := map[uint64][]int{}
	for id := range lost {
		owner := used[id].Owner
		v, ok := ownBlock[owner]
		if _, done := refs[owner]; done || !ok {
			continue
		}
		b, err := hxstore.DecodeAt(s.data, v.block)
		if err != nil {
			return nil, err
		}
		refs[owner] = folderRefs(b.Payload, owner)
	}
	return refs, nil
}

// addNamedFolders adds the folders in lost that have a usable record with a
// name. Their owner is not a known mail account, so AccountID stays empty,
// and ParentID is set only when the parent is in Folders too.
func (s *Store) addNamedFolders(lost map[uint64]map[string]int, used map[uint64]FolderRecord) {
	listed := map[string]bool{}
	for _, f := range s.Folders {
		listed[f.ID] = true
	}
	first := len(s.Folders)
	for id := range lost {
		if r := used[id]; r.Name != "" {
			s.Folders = append(s.Folders, Folder{ID: hexID(id), ParentID: hexID(r.Parent), Name: r.Name})
			listed[hexID(id)] = true
		}
	}
	for i := first; i < len(s.Folders); i++ {
		if !listed[s.Folders[i].ParentID] {
			s.Folders[i].ParentID = ""
		}
	}
	sort.Slice(s.Folders, func(i, j int) bool { return byNumber(s.Folders[i].ID, s.Folders[j].ID) })
}

// groupUnknown groups the unknown folders in lost (folder -> body kind -> messages) by
// the reason why they are unknown. used holds the folder records with a
// known parent, and every also those with an unknown parent. refs holds the
// owners that have a readable block (see ownerRefs).
func groupUnknown(lost map[uint64]map[string]int, used, every map[uint64]FolderRecord, noInbox map[uint64]bool, refs map[uint64][]int) []UnknownFolders {
	groups := map[UnknownFolderCause]*UnknownFolders{}
	owners := map[UnknownFolderCause]map[uint64]bool{}
	for id, kinds := range lost {
		messages := 0
		for _, n := range kinds {
			messages += n
		}
		r, found := every[id]
		_, usable := used[id]
		at, ownerFound := refs[r.Owner]
		cause := UnknownOwner
		switch {
		case !found:
			cause = UnknownNoRecord
		case !usable:
			cause = UnknownParent
		case noInbox[r.Owner]:
			cause = UnknownNoInbox
		case !ownerFound:
			cause = UnknownOwnerLost
		}
		g := groups[cause]
		if g == nil {
			g = &UnknownFolders{Cause: cause, BodyKinds: map[string]int{}}
			groups[cause], owners[cause] = g, map[uint64]bool{}
		}
		g.Folders++
		g.Messages += messages
		for kind, n := range kinds {
			g.BodyKinds[kind] += n
		}
		if usable {
			g.RefsAt = append(g.RefsAt, at...)
			if used[id].Name != "" {
				g.Named++
				g.NamedMessages += messages
			}
		}
		if found {
			owners[cause][r.Owner] = true
			g.Owners = len(owners[cause])
		}
	}
	if len(groups) == 0 {
		return nil
	}
	out := make([]UnknownFolders, 0, len(groups))
	for _, g := range groups {
		slices.Sort(g.RefsAt)
		g.RefsAt = slices.Compact(g.RefsAt)
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Cause < out[j].Cause })
	return out
}

type rootSeen struct {
	roles  map[string]uint64
	direct bool
}

func roots2roles(roots map[uint64]rootSeen) map[uint64]map[string]uint64 {
	out := make(map[uint64]map[string]uint64, len(roots))
	for id, r := range roots {
		out[id] = r.roles
	}
	return out
}
