package store

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/stn1slv/outlookcache/internal/hxstore"
)

// Body storage kinds.
const (
	BodyInline   = "inline"   // HTML in the item's block
	BodyExternal = "efmdata"  // HTML in a Files/S0/<dir>/EFMData/<n>.dat file
	BodyNone     = "none"     // no body stored (preview only)
	BodyUnparsed = "unparsed" // the body record has a layout the reader does not know
	// BodyNotStored: no readable block of the message shows a sign of a body.
	// For messages of an online archive, a user saw that Outlook stores the
	// body after it has shown the message (issue #30).
	BodyNotStored = "not_stored"
)

// BodyMissing reports a kind of body that a message can have in Outlook but
// that the reader cannot return.
func BodyMissing(kind string) bool { return kind == BodyUnparsed || kind == BodyNotStored }

// BodyCause is a fixed word for the reason why a body is unparsed.
type BodyCause string

// Reasons why a body is unparsed.
const (
	BodyNoBlock BodyCause = "no_block"       // no readable block belongs to the item
	BodyNoClass BodyCause = "no_class"       // no item class in the head of the block
	BodyNoFile  BodyCause = "no_file_path"   // the body is in a file, but no path could be read
	BodyLayout  BodyCause = "unknown_layout" // there is a body record, but it could not be read
)

// Body record of an item: the unframed head of the item's block, before
// the first object framing. Offsets are relative to the UTF-16 item class
// in the head (at +1893 of the payload in most blocks).
const (
	bodyClassFrom  = 1893 // the class is never earlier (whole store)
	bodyPrefixAt   = -214 // u32 size of a field that can precede the body
	bodyMainAt     = -210 // u32: flags in the high byte, body size below
	bodyAltMainAt  = -265 // u32 like bodyMainAt in heads with 55 extra bytes before the class
	bodyShiftAt    = -253 // u32: 55 in heads with 55 extra bytes before the class
	bodyShiftOffAt = -269 // u32: offset of the shifted body after the class, less 16
	bodyShift      = 55
	bodyShiftSkip  = 16
	bodySecondAt   = -202 // u32: flags and size of a second HTML field
	bodyFlagInline = 0x80
	bodyFlagFile   = 0x82
	bodySizeMask   = 0xffffff
)

// More fields of the body record, measured on a store of Outlook 16.115.3.
const (
	bodyAfterAt  = -150 // u32: size of a binary field between the class and the text fields, 0 or 16
	bodyAfterMax = 16
	// Heads with bodyEarly extra bytes before the class: the fields of the
	// body record sit bodyEarly bytes earlier.
	bodyEarly         = 16
	bodyEarlyAt       = -214 // u32: bodyEarly in such heads
	bodyEarlyClassAt  = -210 // u32: byte size of the class with its terminator in such heads
	bodyEarlyMainAt   = bodyMainAt - bodyEarly
	bodyEarlyPrefixAt = bodyPrefixAt - bodyEarly
	bodyClassUnits    = 128 // longest item class that is read, in UTF-16 units
)

// BodyRef is where a message body is stored.
type BodyRef struct {
	Kind string
	HTML []byte   // BodyInline: the HTML document
	Dir  string   // BodyExternal: the account folder number under Files/S0
	File []string // BodyExternal: EFMData file names, best first
	// Cause tells why Kind is BodyUnparsed (for Doctor).
	Cause BodyCause
}

var (
	efmPathRe = regexp.MustCompile(`/Files/S0/([0-9]{1,9})/EFMData/([0-9]{1,12}\.dat)$`)
	noteClass = encodeU16("IPM.Note\x00")
	htmlEnd   = []byte("</html>")
	htmlMarks = [][]byte{[]byte("<html"), htmlEnd, encodeU16("<html"), encodeU16("</html>")}
)

// ParseBody reads the body record from the decoded payload of an item's
// block. It never fails: a layout it does not know gives BodyUnparsed.
func ParseBody(payload []byte) BodyRef {
	hd := headOf(payload)
	cls := classAt(hd)
	if cls < 0 {
		return BodyRef{Kind: BodyUnparsed, Cause: BodyNoClass}
	}
	main := binary.LittleEndian.Uint32(hd[cls+bodyMainAt:])
	n := int(main & bodySizeMask)
	switch main >> 24 {
	case 0:
		if n == 0 {
			// Some IPM.Note heads have the length 55 bytes earlier.
			// The first HTML document immediately follows the class.
			// Don't scan for a later copy in the same head.
			alt := binary.LittleEndian.Uint32(hd[cls+bodyAltMainAt:])
			if alt>>24 == bodyFlagInline && bytes.HasPrefix(hd[cls:], noteClass) {
				start := cls + len(noteClass)
				end := start + int(alt&bodySizeMask)
				if end <= len(hd) && isHTMLDoc(hd[start:end]) {
					return BodyRef{Kind: BodyInline, HTML: hd[start:end]}
				}
			}
		}
		ref, ok := shiftedBody(hd, cls)
		if !ok && n != 0 && ref.Kind != BodyUnparsed {
			ref, ok = earlyBody(hd, cls)
		}
		switch {
		case ok:
			return ref
		case n == 0:
			return BodyRef{Kind: BodyNone}
		case ref.Kind == BodyUnparsed:
			return ref // a file without a path
		}
	case bodyFlagFile:
		return externalBody(hd[cls:])
	case bodyFlagInline:
		if html := inlineBody(hd, cls, n); html != nil {
			return BodyRef{Kind: BodyInline, HTML: html}
		}
		if html := afterClassBody(hd, cls, n); html != nil {
			return BodyRef{Kind: BodyInline, HTML: html}
		}
	}
	return BodyRef{Kind: BodyUnparsed, Cause: BodyLayout}
}

// headOf returns the part of a payload before the first object framing.
func headOf(payload []byte) []byte {
	head := len(payload)
	hxstore.ForEachFraming(payload, func(f hxstore.Framing) { head = min(head, f.Offset) })
	return payload[:head]
}

// NoClassBodies counts the messages without an item class in the head of the
// block of the current copy, whose blocks hold the same things. Their bodies
// are BodyNotStored, or BodyUnparsed with the cause BodyNoClass.
type NoClassBodies struct {
	// EarlyClass: a block of the message has an item class, but only before
	// bodyClassFrom.
	EarlyClass bool `json:"early_class"`
	// HTML: the start or end of an HTML document is somewhere in a block of
	// the message. A subject or preview with such a tag matches too.
	HTML     bool `json:"html"`
	File     bool `json:"file"` // the path of a body file is somewhere in a block of the message
	Messages int  `json:"messages"`
	// BlocksMax is the largest number of readable blocks of one message.
	// All of them are searched.
	BlocksMax int `json:"blocks_max"`
	// OtherBlocks counts the messages with another block that has an item
	// class but no body that could be read, by what its body record says:
	// BodyNone or a BodyCause.
	OtherBlocks map[string]int `json:"other_blocks,omitempty"`
	// The smallest and largest size of the head of the block of the current
	// copy.
	HeadMin int `json:"head_min"`
	HeadMax int `json:"head_max"`
	// The smallest and largest offset of the early class.
	ClassMin int `json:"class_min,omitempty"`
	ClassMax int `json:"class_max,omitempty"`
}

// empty reports that no block of the message shows any sign of a body.
func (d *NoClassBodies) empty() bool {
	return !d.EarlyClass && !d.HTML && !d.File && len(d.OtherBlocks) == 0
}

// describeNoClass tells what the block of one body with the cause
// BodyNoClass holds.
func describeNoClass(payload []byte) NoClassBodies {
	hd := headOf(payload)
	d := NoClassBodies{
		HTML: hasHTMLMark(payload), File: bytes.Contains(payload, encodeU16("/EFMData/")),
		Messages: 1, BlocksMax: 1, HeadMin: len(hd), HeadMax: len(hd),
	}
	if at := firstClass(hd); at >= 0 {
		d.EarlyClass, d.ClassMin, d.ClassMax = true, at, at
	}
	return d
}

// hasHTMLMark reports whether b holds the start or the end of an HTML
// document as UTF-8 or UTF-16.
func hasHTMLMark(b []byte) bool {
	lower := asciiLower(b)
	return slices.ContainsFunc(htmlMarks, func(mark []byte) bool { return bytes.Contains(lower, mark) })
}

// otherBody looks for the body of item id in the other blocks with its key,
// when the block of the current copy has no item class: first the blocks in
// a direct index slot, then the others, the last one in file order first.
// It returns the first body it can read and its block. ok is false when
// there is none; d then also tells what the other blocks hold. A record that
// says that no body is stored does not count as a body: it can be older than
// the body.
func otherBody(data []byte, blocks []objVersion, current int64, d *NoClassBodies) (ref BodyRef, block int64, ok bool, err error) {
	order := slices.Clone(blocks)
	slices.SortStableFunc(order, func(a, b objVersion) int {
		if a.direct != b.direct {
			if a.direct {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.block, a.block)
	})
	says := map[string]int{}
	for _, v := range order {
		if v.block == current {
			continue
		}
		b, err := hxstore.DecodeAt(data, v.block)
		if err != nil {
			return BodyRef{}, 0, false, err
		}
		ref := ParseBody(b.Payload)
		if ref.Kind == BodyInline || ref.Kind == BodyExternal {
			return ref, v.block, true, nil
		}
		o := describeNoClass(b.Payload)
		d.HTML, d.File = d.HTML || o.HTML, d.File || o.File
		switch {
		case ref.Cause != BodyNoClass:
			says[cmp.Or(string(ref.Cause), ref.Kind)] = 1
		case o.EarlyClass && !d.EarlyClass:
			d.EarlyClass, d.ClassMin, d.ClassMax = true, o.ClassMin, o.ClassMax
		case o.EarlyClass:
			d.ClassMin, d.ClassMax = min(d.ClassMin, o.ClassMin), max(d.ClassMax, o.ClassMax)
		}
	}
	if len(says) > 0 {
		d.OtherBlocks = says
	}
	d.BlocksMax = len(order)
	return BodyRef{}, 0, false, nil
}

// groupNoClass adds up the descriptions that differ only in the numbers.
func groupNoClass(ds []NoClassBodies) []NoClassBodies {
	var out []NoClassBodies
	for _, d := range ds {
		i := slices.IndexFunc(out, func(g NoClassBodies) bool {
			return g.EarlyClass == d.EarlyClass && g.HTML == d.HTML && g.File == d.File
		})
		if i < 0 {
			d.OtherBlocks = maps.Clone(d.OtherBlocks)
			out = append(out, d)
			continue
		}
		g := &out[i]
		for says, n := range d.OtherBlocks {
			if g.OtherBlocks == nil {
				g.OtherBlocks = map[string]int{}
			}
			g.OtherBlocks[says] += n
		}
		g.Messages += d.Messages
		g.BlocksMax = max(g.BlocksMax, d.BlocksMax)
		g.HeadMin, g.HeadMax = min(g.HeadMin, d.HeadMin), max(g.HeadMax, d.HeadMax)
		g.ClassMin, g.ClassMax = min(g.ClassMin, d.ClassMin), max(g.ClassMax, d.ClassMax)
	}
	flags := func(g NoClassBodies) int {
		n := 0
		for _, f := range []bool{g.EarlyClass, g.HTML, g.File} {
			n *= 2
			if f {
				n++
			}
		}
		return n
	}
	slices.SortFunc(out, func(a, b NoClassBodies) int { return cmp.Compare(flags(a), flags(b)) })
	return out
}

// shiftedBody reads a head with bodyShift extra bytes before the class,
// marked by the u32 bodyShift at bodyShiftAt. Its main field is at
// bodyAltMainAt: flag 0x82 gives the EFMData paths, and with flag 0x80 the
// body starts bodyShiftSkip bytes plus the u32 at bodyShiftOffAt after the
// class. It runs only when the flag at bodyMainAt is 0, and it does not
// scan for other candidates. ok is false when no body could be read; the
// result is then BodyUnparsed only for flag 0x82 without a path.
func shiftedBody(hd []byte, cls int) (BodyRef, bool) {
	u32 := func(at int) uint32 { return binary.LittleEndian.Uint32(hd[cls+at:]) }
	if u32(bodyShiftAt) != bodyShift {
		return BodyRef{}, false
	}
	main := u32(bodyAltMainAt)
	switch main >> 24 {
	case bodyFlagFile:
		ref := externalBody(hd[cls:])
		return ref, ref.Kind == BodyExternal
	case bodyFlagInline:
		off := u32(bodyShiftOffAt)
		if off>>24 != 0 || !bytes.HasPrefix(hd[cls:], noteClass) {
			return BodyRef{}, false
		}
		start := cls + len(noteClass) + bodyShiftSkip + int(off)
		end := start + int(main&bodySizeMask)
		if end <= len(hd) && isHTMLDoc(hd[start:end]) {
			return BodyRef{Kind: BodyInline, HTML: hd[start:end]}, true
		}
	}
	return BodyRef{}, false
}

// earlyBody reads a head with bodyEarly extra bytes before the class,
// marked by the u32 bodyEarly at bodyEarlyAt and by the byte size of the
// class at bodyEarlyClassAt. Its main field is at bodyEarlyMainAt: flag
// 0x82 gives the EFMData paths, and with flag 0x80 the body starts right
// after the class and the field sized at bodyEarlyPrefixAt. A main field of
// 0 means that no body is stored. It runs only when the flag at bodyMainAt
// is 0 with a size, and it does not scan for other candidates. ok is false
// when no body could be read; the result is then BodyUnparsed only for flag
// 0x82 without a path.
func earlyBody(hd []byte, cls int) (BodyRef, bool) {
	u32 := func(at int) uint32 { return binary.LittleEndian.Uint32(hd[cls+at:]) }
	_, next, ok := utf16At(hd, cls, bodyClassUnits)
	if !ok || u32(bodyEarlyAt) != bodyEarly || int64(u32(bodyEarlyClassAt)) != int64(next-cls) {
		return BodyRef{}, false
	}
	main := u32(bodyEarlyMainAt)
	switch main >> 24 {
	case 0:
		if main == 0 {
			return BodyRef{Kind: BodyNone}, true
		}
	case bodyFlagFile:
		ref := externalBody(hd[cls:])
		return ref, ref.Kind == BodyExternal
	case bodyFlagInline:
		pre := u32(bodyEarlyPrefixAt)
		if pre>>24 != 0 {
			return BodyRef{}, false
		}
		start := next + int(pre)
		end := start + int(main&bodySizeMask)
		if end <= len(hd) && isHTMLDoc(hd[start:end]) {
			return BodyRef{Kind: BodyInline, HTML: hd[start:end]}, true
		}
	}
	return BodyRef{}, false
}

// afterClassBody reads the n-byte HTML document at the start that the size
// fields give: the end of the class, plus the binary field sized at
// bodyAfterAt, plus the field sized at bodyPrefixAt. The binary field has
// no zero byte before the body, so inlineBody does not find this start. It
// runs only when inlineBody finds no body, and it does not scan.
func afterClassBody(hd []byte, cls, n int) []byte {
	u32 := func(at int) uint32 { return binary.LittleEndian.Uint32(hd[cls+at:]) }
	_, next, ok := utf16At(hd, cls, bodyClassUnits)
	after, pre := u32(bodyAfterAt), u32(bodyPrefixAt)
	if f := pre >> 24; !ok || n == 0 || after > bodyAfterMax || f != 0 && f != bodyFlagInline {
		return nil
	}
	p := next + int(after) + int(pre&bodySizeMask)
	if p+n <= len(hd) && isHTMLDoc(hd[p:p+n]) {
		return hd[p : p+n]
	}
	return nil
}

// classAt returns the offset of the first UTF-16 item class ("IPM." or
// "REPORT.") at or after bodyClassFrom in the head, or -1. Text before
// that offset is never taken as the class.
func classAt(hd []byte) int {
	at := firstClass(hd[min(len(hd), bodyClassFrom):])
	if at < 0 {
		return -1
	}
	return bodyClassFrom + at
}

// firstClass returns the offset of the first UTF-16 item class in b, or -1.
func firstClass(b []byte) int {
	at := -1
	for _, prefix := range []string{"IPM.", "REPORT."} {
		if k := bytes.Index(b, encodeU16(prefix)); k >= 0 && (at < 0 || k < at) {
			at = k
		}
	}
	return at
}

// inlineBody finds the n-byte HTML document that follows the class. The
// fields after the class have no terminators, and another HTML field can
// come before the body, so the candidates are: the start of the byte run,
// the start plus the sizes of the fields at bodyPrefixAt and bodySecondAt,
// and every window that ends at a "</html>". The first candidate that is a
// whole HTML document wins.
func inlineBody(hd []byte, cls, n int) []byte {
	if n == 0 {
		return nil
	}
	r := runStart(hd, cls)
	if r < 0 {
		return nil
	}
	size := func(at int) int {
		v := binary.LittleEndian.Uint32(hd[cls+at:])
		if f := v >> 24; f != 0 && f != bodyFlagInline {
			return 0
		}
		return int(v & bodySizeMask)
	}
	s0, s2 := size(bodyPrefixAt), size(bodySecondAt)
	for _, p := range []int{r, r + s0, r + s2, r + s0 + s2} {
		if p+n <= len(hd) && isHTMLDoc(hd[p:p+n]) {
			return hd[p : p+n]
		}
	}
	// Fallback: a window that ends at a "</html>" and starts a document.
	low := asciiLower(hd)
	for o := r; ; {
		k := bytes.Index(low[o:], htmlEnd)
		if k < 0 {
			return nil
		}
		e := o + k + len(htmlEnd)
		o = e
		for t := 0; t <= 4; t++ { // trailing white space inside the size
			if p := e + t - n; p >= r && p+n <= len(hd) && docStart(low[p:]) && isHTMLDoc(hd[p:p+n]) {
				return hd[p : p+n]
			}
		}
	}
}

// runStart returns the first offset after the class where a UTF-8 field
// starts: a '<' after a zero byte, followed by a byte that is not zero (so
// not UTF-16 text).
func runStart(hd []byte, cls int) int {
	for p := cls; p+1 < len(hd); p++ {
		if hd[p] == '<' && hd[p-1] == 0 && hd[p+1] != 0 {
			return p
		}
	}
	return -1
}

// isHTMLDoc reports a complete HTML document in valid UTF-8: it starts with
// '<' and, without trailing white space, ends with </html>.
func isHTMLDoc(b []byte) bool {
	t := bytes.TrimRight(b, " \t\r\n")
	return len(t) > len(htmlEnd) && t[0] == '<' && bytes.Equal(asciiLower(t[len(t)-len(htmlEnd):]), htmlEnd) && utf8.Valid(t)
}

// docStart reports lower-case bytes that start an HTML document.
func docStart(low []byte) bool {
	return bytes.HasPrefix(low, []byte("<html")) || bytes.HasPrefix(low, []byte("<!doctype"))
}

// externalBody reads the EFMData paths stored after the class. Only the
// folder number and the file name are kept; both are checked against a
// strict pattern, and paths in another folder than the first are ignored.
func externalBody(hd []byte) BodyRef {
	ref := BodyRef{Kind: BodyExternal}
	seen := map[string]bool{}
	nd := encodeU16("/EFMData/")
	for off := 0; ; {
		k := bytes.Index(hd[off:], nd)
		if k < 0 {
			break
		}
		at := off + k
		off = at + len(nd)
		s := at
		for s-2 >= 0 && binary.LittleEndian.Uint16(hd[s-2:]) >= 0x20 && at-s < 4096 {
			s -= 2
		}
		path, _, ok := utf16At(hd, s, 4096)
		if !ok {
			continue
		}
		m := efmPathRe.FindStringSubmatch(path)
		if m == nil || ref.Dir != "" && m[1] != ref.Dir || seen[m[2]] {
			continue
		}
		ref.Dir = m[1]
		seen[m[2]] = true
		ref.File = append(ref.File, m[2])
	}
	if len(ref.File) == 0 {
		return BodyRef{Kind: BodyUnparsed, Cause: BodyNoFile}
	}
	return ref
}

// asciiLower lowers ASCII letters only, so offsets stay equal to the input.
func asciiLower(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}

// Body returns where the body of message id is stored. It decodes the block
// that Load chose again (the store keeps the snapshot bytes for this) and
// returns BodyUnparsed when the message has no block keyed by its ID.
func (s *Store) Body(id string) (BodyRef, error) {
	v, err := strconv.ParseUint(id, 16, 64)
	if err != nil {
		return BodyRef{}, fmt.Errorf("%w: %q", ErrUnknownMessage, id)
	}
	if !s.listed[v] {
		return BodyRef{}, fmt.Errorf("%w: %q", ErrUnknownMessage, id)
	}
	if s.notStored[v] {
		return BodyRef{Kind: BodyNotStored}, nil
	}
	block, ok := s.bodyBlock[v]
	if !ok {
		return BodyRef{Kind: BodyUnparsed, Cause: BodyNoBlock}, nil
	}
	b, err := hxstore.DecodeAt(s.data, block)
	if err != nil {
		return BodyRef{}, err
	}
	if b.Key != v { // never return another item's body record
		return BodyRef{Kind: BodyUnparsed, Cause: BodyNoBlock}, nil
	}
	ref := ParseBody(b.Payload)
	ref.HTML = bytes.Clone(ref.HTML) // do not keep the whole block alive
	return ref, nil
}
