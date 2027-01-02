package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Everything printed by hxdiscover goes into a terminal transcript, and the
// store holds real mail. Text is therefore printed only as a redacted shape,
// unless it is a probe label (see showMarker) or a schema word. Hex output
// masks every span that decodes as text or as a time (see payloadMask).
//
// Known limits: scripts above U+2000 (CJK, Hangul) are not detected as text,
// because 8-byte object IDs often decode to CJK code points. Single
// characters and times that are not .NET ticks are not detected either.

// markerPrefix is the start of every synthetic probe text. Markers that do
// not start with it are refused, so an ordinary word cannot turn the tool
// into a content printer.
const markerPrefix = "oc-probe"

var (
	emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[A-Za-z]{2,}$`)
	guidRe  = regexp.MustCompile(`^[{<]?[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}[}>]?$`)
	hexRe   = regexp.MustCompile(`^[0-9A-Fa-f]{16,}$`)
	b64Re   = regexp.MustCompile(`^[A-Za-z0-9+/=_-]{24,}$`)
	msgIDRe = regexp.MustCompile(`^<[^<>\s]+@[^<>\s]+>$`)
)

var schemaWords = map[string]bool{
	"Anonymous": true, "SMTP": true, "EX": true, "Inbox": true, "Drafts": true,
	"Sent Items": true, "Deleted Items": true, "Junk Email": true, "Archive": true,
	"Outbox": true, "Conversation History": true, "Notes": true, "Calendar": true,
	"Contacts": true, "Tasks": true, "Sent": true, "Deleted": true, "Junk": true, "Sync Issues": true,
	"RSS Feeds": true, "Scheduled": true, "Snoozed": true, "Conflicts": true, "Local Failures": true,
	"Server Failures": true, "Clutter": true, "Files": true, "Journal": true, "Yammer Root": true,
	"Social Activity Notifications": true, "Recoverable Items": true, "Junk E-mail": true, "Sent Mail": true,
	"Trash": true, "Spam": true, "Outbox ": true, "Templates": true, "Quick Step Settings": true,
	"Conversation Action Settings": true, "ExternalContacts": true, "PersonMetadata": true,
}

type redactor struct {
	marker    string // lower case; empty disables the exception
	now       time.Time
	showTicks bool // print exact recent tick times (they can belong to real mail)
}

// checkMarker validates and lower-cases a marker.
func checkMarker(m string) (string, error) {
	m = strings.ToLower(m)
	if !strings.HasPrefix(m, markerPrefix) {
		return "", fmt.Errorf("marker must start with %q", markerPrefix)
	}
	return m, nil
}

// show returns s when it is safe to print, otherwise its shape.
func (r redactor) show(s string) string {
	if r.marker != "" {
		if i := bytes.Index(asciiLower([]byte(s)), []byte(r.marker)); i >= 0 {
			return showMarker(s, i, r.marker)
		}
	}
	if safeItemClass(s) || schemaWords[s] {
		return fmt.Sprintf("%q", s)
	}
	return shape(s)
}

// classSegments are the only words allowed in a printed item class. The
// store often writes the next field directly after the class with no
// separator, so a class match can carry a person's name; only classes made
// entirely of these segments are printed.
var classSegments = map[string]bool{
	"IPM": true, "IPF": true, "Note": true, "Schedule": true, "Meeting": true, "Request": true,
	"Resp": true, "Pos": true, "Neg": true, "Tent": true, "Canceled": true, "Notification": true,
	"Forward": true, "Rules": true, "OofTemplate": true, "Microsoft": true, "NDR": true,
	"Voicemail": true, "UM": true, "CA": true, "Appointment": true, "Contact": true, "Task": true,
	"StickyNote": true, "Post": true, "DistList": true, "Activity": true, "Sharing": true,
	"Outlook": true, "Recall": true, "Configuration": true, "Imap": true, "Document": true,
	"SMIME": true, "MultipartSigned": true, "Recurrence": true, "Exception": true,
}

func safeItemClass(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) < 2 || (parts[0] != "IPM" && parts[0] != "IPF") {
		return false
	}
	for _, p := range parts {
		if !classSegments[p] {
			return false
		}
	}
	return true
}

// probeText returns a text that holds a probe marker as showMarker does,
// else only its shape.
func probeText(s string) string {
	if i := bytes.Index(asciiLower([]byte(s)), []byte(markerPrefix)); i >= 0 {
		return showMarker(s, i, markerPrefix)
	}
	return shape(s)
}

// showMarker prints the marker that starts at s[i], with the probe number
// when one follows ("oc-probe-12"), and only the shape of the text around
// it. A real name can be glued to a probe text and can be in lower case, so
// no other text is safe to print. The caller typed the marker itself.
func showMarker(s string, i int, marker string) string {
	end := i + len(marker)
	label := marker
	if marker == markerPrefix {
		n := probeNumber(s[end:])
		label += s[end : end+n]
		end += n
	}
	out := fmt.Sprintf("%q", label)
	if i > 0 {
		out = shape(s[:i]) + "+" + out
	}
	if end < len(s) {
		out += "+" + shape(s[end:])
	}
	return out
}

// probeNumber returns the length of the probe number at the start of s: "-"
// and one to three digits. A longer number, such as a phone number, is not
// a probe number.
func probeNumber(s string) int {
	if s == "" || s[0] != '-' {
		return 0
	}
	n := 1
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	if n < 2 || n > 4 {
		return 0
	}
	return n
}

func shape(s string) string {
	kind := "text"
	t := strings.TrimSpace(s)
	switch {
	case msgIDRe.MatchString(t):
		kind = "message_id"
	case emailRe.MatchString(t):
		kind = "email"
	case guidRe.MatchString(t):
		kind = "guid"
	case hexRe.MatchString(t):
		kind = "hex"
	case strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://"):
		kind = "url"
	case strings.Contains(strings.ToLower(t), "<html") || strings.Contains(strings.ToLower(t), "<div"):
		kind = "html"
	case b64Re.MatchString(t):
		kind = "base64"
	case isDigits(t):
		kind = "number"
	}
	return fmt.Sprintf("<len=%d words=%d at=%t kind=%s>", utf8.RuneCountInString(s), len(strings.Fields(s)), strings.Contains(s, "@"), kind)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// Bounds of the .NET tick values that are treated as times. They are wide,
// because a birthday or a far meeting is private too; about 1 of 400 random
// u64 values falls between them. The upper bound keeps the top byte at 08,
// because the bytes 00 09 are common in items (see docs/STORAGE.md).
const (
	ticksUnixEpoch = 621355968000000000
	ticksMin       = 599266080000000000 // 1900-01-01
	ticksMax       = 0x0900000000000000 // in January 2056
	ticksPerSecond = 10_000_000
)

// ticksToTime converts .NET ticks (100 ns since 0001-01-01 UTC) to time.
func ticksToTime(t uint64) time.Time {
	d := int64(t) - ticksUnixEpoch
	return time.Unix(d/ticksPerSecond, (d%ticksPerSecond)*100).UTC()
}

// tickAt reads a plausible .NET tick at b[0:8].
func tickAt(b []byte) (time.Time, bool) {
	if len(b) < 8 {
		return time.Time{}, false
	}
	v := binary.LittleEndian.Uint64(b)
	if v < ticksMin || v >= ticksMax {
		return time.Time{}, false
	}
	return ticksToTime(v), true
}

// tickNote describes a plausible .NET tick at b[0:8]. Exact times are
// printed only with showTicks and only for the last three days, because a
// window around a probe can include real mail. The bytes of the tick are
// masked in every case (see payloadMask).
func (r redactor) tickNote(b []byte) (string, bool) {
	t, ok := tickAt(b)
	switch {
	case !ok:
		return "", false
	case r.now.Sub(t) >= 72*time.Hour:
		return "tick(old)", true
	case t.After(r.now): // for example the time of a real meeting
		return "tick(future)", true
	case r.showTicks:
		return "tick=" + t.Format(time.RFC3339), true
	}
	return "tick(recent)", true
}

// tickNotes describes every tick that starts in p[from:to], with its
// offset from start. It reads past to, so that a window edge cuts no tick.
func (r redactor) tickNotes(p []byte, start, from, to int) string {
	var sb strings.Builder
	for i := from; i < to; i++ {
		if n, ok := r.tickNote(p[i:]); ok {
			_, _ = fmt.Fprintf(&sb, " +%d:%s", i-start, n)
		}
	}
	return sb.String()
}

// Token kinds.
const (
	tokU16 = "u16"
	tokU8  = "u8"
)

// token is one piece of a tokenized byte span.
type token struct {
	off  int
	kind string // u16, u8, bin
	text string
	raw  []byte
}

// tokenize splits b into UTF-16LE text runs (>= 3 chars), UTF-8 text runs
// (>= 4 bytes) and binary gaps.
func tokenize(b []byte) []token {
	var out []token
	binStart := 0
	flush := func(end int) {
		if end > binStart {
			out = append(out, token{off: binStart, kind: "bin", raw: b[binStart:end]})
		}
	}
	for i := 0; i < len(b); {
		if n, s := u16Run(b[i:]); n > 0 {
			flush(i)
			out = append(out, token{off: i, kind: tokU16, text: s})
			i += n
			binStart = i
			continue
		}
		if n := u8Run(b[i:]); n > 0 {
			flush(i)
			out = append(out, token{off: i, kind: tokU8, text: string(b[i : i+n])})
			i += n
			binStart = i
			continue
		}
		i++
	}
	flush(len(b))
	return out
}

// textRune reports characters that can be part of human text in any script
// below U+2000, plus typographic punctuation (U+2010 to U+206F).
func textRune(r rune) bool {
	if r >= 0x20 && r < 0x7f || r == '\n' || r == '\r' || r == '\t' {
		return true
	}
	if r >= 0x2010 && r <= 0x206f {
		return true
	}
	return r >= 0xa0 && r < 0x2000 && (unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsPunct(r) ||
		unicode.IsSpace(r) || unicode.IsDigit(r) || unicode.IsSymbol(r))
}

func letterRune(r rune) bool { return r < 0x2000 && unicode.IsLetter(r) }

// u16Run returns the byte length and text of a UTF-16LE run at the start
// of b, or 0. A run needs 3 text characters, 2 of them letters.
func u16Run(b []byte) (int, string) {
	var units []uint16
	letters := 0
	for i := 0; i+1 < len(b); i += 2 {
		u := binary.LittleEndian.Uint16(b[i:])
		if !textRune(rune(u)) {
			break
		}
		if letterRune(rune(u)) {
			letters++
		}
		units = append(units, u)
	}
	if len(units) < 3 || letters < 2 {
		return 0, ""
	}
	return len(units) * 2, string(utf16.Decode(units))
}

// u8Run returns the length of a UTF-8 text run at the start of b, or 0. A
// run needs 4 bytes and 2 letters.
func u8Run(b []byte) int {
	n, letters := 0, 0
	for n < len(b) {
		r, size := utf8.DecodeRune(b[n:])
		if r == utf8.RuneError || !textRune(r) {
			break
		}
		if letterRune(r) {
			letters++
		}
		n += size
	}
	if n < 4 || letters < 2 {
		return 0
	}
	return n
}

// textMask marks every byte that belongs to a span that decodes as text:
// UTF-16LE (both alignments) with at least 2 characters, or UTF-8 with at
// least 3 bytes, 2 of them letters or digits (a date or a phone number has
// no letters). It errs toward hiding binary.
func textMask(b []byte) []bool {
	mask := make([]bool, len(b))
	for align := 0; align < 2; align++ {
		start, count, letters := align, 0, 0
		flush := func(end int) {
			if count >= 2 && letters >= 2 {
				for k := start; k < end; k++ {
					mask[k] = true
				}
			}
		}
		for i := align; i+1 < len(b); i += 2 {
			r := rune(binary.LittleEndian.Uint16(b[i:]))
			if textRune(r) {
				if count == 0 {
					start = i
				}
				count++
				if letterRune(r) || unicode.IsDigit(r) {
					letters++
				}
				continue
			}
			flush(i)
			count, letters = 0, 0
		}
		flush(len(b) - (len(b)-align)%2)
	}
	for i := 0; i < len(b); {
		j, letters := i, 0
		for j < len(b) {
			r, size := utf8.DecodeRune(b[j:])
			if r == utf8.RuneError || !textRune(r) {
				break
			}
			if letterRune(r) || unicode.IsDigit(r) {
				letters++
			}
			j += size
		}
		if j-i >= 3 && letters >= 2 {
			for k := i; k < j; k++ {
				mask[k] = true
			}
		}
		if j == i {
			j++
		}
		i = j
	}
	return mask
}

// hidden tells why a byte must not be printed.
type hidden byte

const (
	hiddenText hidden = iota + 1
	hiddenTick
)

// payloadMask marks the bytes of a payload that must not be printed: text
// (see textMask) and .NET ticks. It needs the whole payload of the block. In
// a part of it, text and ticks that the edge cuts are too short to be found.
func payloadMask(p []byte) []hidden {
	mask := make([]hidden, len(p))
	for i := range p {
		if _, ok := tickAt(p[i:]); ok {
			for k := i; k < i+8; k++ {
				mask[k] = hiddenTick
			}
		}
	}
	for i, text := range textMask(p) {
		if text {
			mask[i] = hiddenText
		}
	}
	return mask
}

// renderHex prints b as hex. mask is the part of the payload mask for b;
// every masked span is replaced by [txt:N] or [tick:N].
func renderHex(b []byte, mask []hidden) string {
	var sb strings.Builder
	for i := 0; i < len(b); {
		if mask[i] == 0 {
			_, _ = fmt.Fprintf(&sb, "%02x", b[i])
			i++
			continue
		}
		j := i
		for j < len(b) && mask[j] == mask[i] {
			j++
		}
		kind := "txt"
		if mask[i] == hiddenTick {
			kind = "tick"
		}
		_, _ = fmt.Fprintf(&sb, "[%s:%d]", kind, j-i)
		i = j
	}
	return sb.String()
}
