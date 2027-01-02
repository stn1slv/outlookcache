package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/stn1slv/outlookcache/internal/hxstore"
	"github.com/stn1slv/outlookcache/internal/snapshot"
	"github.com/stn1slv/outlookcache/internal/store"
)

// Report is the result of Doctor. People paste it into public issues, so it
// holds only counts, sizes, offsets, versions and fixed words: no mail content, names,
// addresses, IDs or paths.
type Report struct {
	Version  string           `json:"outlookcache"`
	Outlook  string           `json:"outlook"`
	MacOS    string           `json:"macos"`
	Arch     string           `json:"arch"`
	Problems []string         `json:"problems"`
	Store    StoreReport      `json:"store"`
	Items    *store.Diagnosis `json:"items,omitempty"`
	Messages *MessageReport   `json:"messages,omitempty"`
	Folders  *FolderReport    `json:"folders,omitempty"`
	Accounts *AccountReport   `json:"accounts,omitempty"`
}

// StoreReport describes the store file and its blocks.
type StoreReport struct {
	// Error is a fixed word for the reason why the store could not be read.
	Error            string `json:"error,omitempty"`
	Size             int    `json:"size"`
	FormatVersion    string `json:"format_version,omitempty"`
	ValidBlocks      int    `json:"valid_blocks"`
	UndecodedBlocks  int    `json:"undecoded_blocks"`
	DamagedSections  int    `json:"damaged_sections"`
	UnindexedDamaged int    `json:"unindexed_damaged"`
	IndexUnreadable  bool   `json:"index_unreadable"`
	IndexAreasDiffer int    `json:"index_areas_differ"`
}

// MessageReport counts messages and the fields that could not be read.
type MessageReport struct {
	Total           int `json:"total"`
	Skipped         int `json:"skipped"`
	Unconfirmed     int `json:"unconfirmed"`
	Ambiguous       int `json:"ambiguous"`
	UnknownFolder   int `json:"unknown_folder"`
	Unread          int `json:"unread"`
	WithoutSubject  int `json:"without_subject"`
	WithoutSender   int `json:"without_sender"`
	WithoutReceived int `json:"without_received"`
	WithoutSent     int `json:"without_sent"`
	// SubjectIsID counts subjects that look like a Message-ID.
	SubjectIsID int `json:"subject_is_id"`
	// SharedMessageID counts messages whose Message-ID also belongs to a
	// message with another sent time. Copies of one message do not count.
	SharedMessageID int            `json:"shared_message_id"`
	BodyKinds       map[string]int `json:"body_kinds"`
	// UnparsedBodies counts the messages with an unparsed body by cause.
	UnparsedBodies map[store.BodyCause]int `json:"unparsed_bodies,omitempty"`
	// NoClassBodies tells more about the bodies of the kind not_stored and
	// the unparsed ones with the cause no_class.
	NoClassBodies []store.NoClassBodies `json:"no_class_bodies,omitempty"`
	// OtherBlockBodies counts the bodies that were read from another block
	// than the one of the current copy of the message.
	OtherBlockBodies int `json:"other_block_bodies"`
	// UnparsedRoles counts the messages of the known accounts with an
	// unparsed body by the role of their folder ("none" without a role).
	UnparsedRoles map[string]int `json:"unparsed_roles,omitempty"`
	// NotStoredRoles is the same for the body kind not_stored.
	NotStoredRoles map[string]int `json:"not_stored_roles,omitempty"`
}

// FolderReport counts folders.
type FolderReport struct {
	Total       int `json:"total"`
	WithoutName int `json:"without_name"`
	// UnnamedWithMail counts the folders without a name that hold messages.
	UnnamedWithMail int `json:"unnamed_with_messages"`
	// Unnamed groups the folders without a name.
	Unnamed []UnnamedFolders `json:"unnamed,omitempty"`
	// Unknown groups the folders of the messages in unknown folders. Only
	// those with a name and a known parent are also in Total.
	Unknown []store.UnknownFolders `json:"unknown,omitempty"`
}

// UnnamedFolders counts the folders without a name that have the same role
// and cause, with or without messages.
type UnnamedFolders struct {
	Role         string            `json:"role"` // "none" for a folder without a role
	Cause        store.NoNameCause `json:"cause"`
	WithMessages bool              `json:"with_messages"`
	Count        int               `json:"count"`
}

// AccountReport counts accounts.
type AccountReport struct {
	Total          int `json:"total"`
	WithoutAddress int `json:"without_address"`
}

const (
	unknown = "unknown"
	noRole  = "none" // the role of a folder without a role
)

// Doctor checks how well this version reads the store at path (the default
// profile when path is ""). The report is always filled as far as the store
// could be read. err says why it is not complete; like the report, it holds
// no path.
func Doctor(ctx context.Context, path, version string, logger *slog.Logger) (Report, error) {
	r := Report{
		Version:  version,
		Outlook:  plistValue(ctx, "/Applications/Microsoft Outlook.app/Contents/Info.plist", "CFBundleVersion"),
		MacOS:    plistValue(ctx, "/System/Library/CoreServices/SystemVersion.plist", "ProductVersion"),
		Arch:     runtime.GOARCH,
		Problems: []string{},
	}
	err := r.examine(ctx, path, logger)
	if err != nil {
		r.Store.Error, err = publicError(err)
		r.problem("the store could not be read (%s)", r.Store.Error)
	}
	return r, err
}

func (r *Report) problem(format string, args ...any) {
	r.Problems = append(r.Problems, fmt.Sprintf(format, args...))
}

func (r *Report) examine(ctx context.Context, path string, logger *slog.Logger) error {
	path, data, _, err := readStore(ctx, path)
	if err != nil {
		return err
	}
	r.Store.Size = len(data)
	h, err := hxstore.ParseHeader(data)
	if err != nil {
		return err
	}
	r.Store.FormatVersion = fmt.Sprintf("0x%02x", h.Version)
	d, err := store.Diagnose(data)
	if err != nil {
		return err
	}
	r.Items = &d
	snap, err := decode(data, path, logger)
	if err != nil {
		return err
	}
	r.count(snap)
	r.findProblems()
	return nil
}

// count fills the report from a decoded store.
func (r *Report) count(snap *Snapshot) {
	st := snap.Store.Stats
	r.Store.ValidBlocks, r.Store.UndecodedBlocks = st.ValidBlocks, st.UndecodedBlocks
	r.Store.DamagedSections, r.Store.UnindexedDamaged = len(st.Damage), st.UnindexedDamaged
	r.Store.IndexUnreadable, r.Store.IndexAreasDiffer = st.IndexUnreadable, st.IndexAreasDiffer

	m := &MessageReport{
		Total: len(snap.Store.Messages), Skipped: st.SkippedRecords, Unconfirmed: st.Unconfirmed,
		Ambiguous: st.Ambiguous, UnknownFolder: st.UnknownFolder, BodyKinds: map[string]int{}, UnparsedBodies: st.UnparsedBodies,
		NoClassBodies: st.NoClassBodies, OtherBlockBodies: st.OtherBlockBodies, UnparsedRoles: map[string]int{}, NotStoredRoles: map[string]int{},
	}
	roles := map[string]string{} // folder -> role
	for _, folder := range snap.Store.Folders {
		roles[folder.ID] = folder.Role
	}
	hasMail := map[string]bool{}
	sent := map[string]map[time.Time]int{} // Message-ID -> sent time -> messages
	for _, msg := range snap.Store.Messages {
		hasMail[msg.FolderID] = true
		m.BodyKinds[msg.BodyKind]++
		if byRole := map[string]map[string]int{
			store.BodyUnparsed: m.UnparsedRoles, store.BodyNotStored: m.NotStoredRoles,
		}[msg.BodyKind]; byRole != nil && msg.AccountID != "" {
			byRole[cmp.Or(roles[msg.FolderID], noRole)]++
		}
		if msg.MessageID != "" && msg.Sent != nil {
			if sent[msg.MessageID] == nil {
				sent[msg.MessageID] = map[time.Time]int{}
			}
			sent[msg.MessageID][*msg.Sent]++
		}
		for n, missing := range map[*int]bool{
			&m.Unread: !msg.Read, &m.WithoutSubject: msg.Subject == "", &m.WithoutSender: msg.From == nil,
			&m.WithoutReceived: msg.Received == nil, &m.WithoutSent: msg.Sent == nil,
			&m.SubjectIsID: store.IsMessageID(msg.Subject),
		} {
			if missing {
				*n++
			}
		}
	}
	for _, times := range sent {
		if len(times) > 1 {
			for _, n := range times {
				m.SharedMessageID += n
			}
		}
	}
	f := &FolderReport{Total: len(snap.Store.Folders), Unknown: st.UnknownFolders}
	unnamed := map[UnnamedFolders]int{} // group with Count 0 -> folders
	for _, folder := range snap.Store.Folders {
		if folder.Name != "" {
			continue
		}
		f.WithoutName++
		if hasMail[folder.ID] {
			f.UnnamedWithMail++
		}
		unnamed[UnnamedFolders{Role: cmp.Or(folder.Role, noRole), Cause: folder.NoName, WithMessages: hasMail[folder.ID]}]++
	}
	for group, n := range unnamed {
		group.Count = n
		f.Unnamed = append(f.Unnamed, group)
	}
	slices.SortFunc(f.Unnamed, func(a, b UnnamedFolders) int {
		if a.WithMessages != b.WithMessages { // folders with messages first
			if a.WithMessages {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.Role, b.Role), cmp.Compare(a.Cause, b.Cause))
	})
	a := &AccountReport{Total: len(snap.Store.Accounts)}
	for _, account := range snap.Store.Accounts {
		if account.Address == "" {
			a.WithoutAddress++
		}
	}
	r.Messages, r.Folders, r.Accounts = m, f, a
}

// findProblems lists the counts that point at a layout this version does
// not know, or at data that is not in the store. A few such messages are
// normal, so most counts matter only when they are more than 5% of the
// messages.
func (r *Report) findProblems() {
	m := r.Messages
	many := func(n int) bool { return n*20 > m.Total+m.Skipped }
	if m.Total == 0 {
		r.problem("no message could be read")
	}
	for _, c := range []struct {
		n    int
		what string
	}{
		{m.Skipped, "message(s) could not be decoded"},
		{m.WithoutSubject, "message(s) have no subject"},
		{m.WithoutSender, "message(s) have no sender"},
		{m.WithoutReceived, "message(s) have no received time"},
		{m.WithoutSent, "message(s) have no sent time"},
		{m.BodyKinds[store.BodyUnparsed], "message(s) have a body in an unknown layout"},
		{m.BodyKinds[store.BodyNotStored], "message(s) have no stored body; Outlook may store it when you open the message"},
	} {
		if many(c.n) {
			r.problem("%d %s", c.n, c.what)
		}
	}
	if m.SubjectIsID > 0 {
		r.problem("%d message(s) have a message ID as the subject", m.SubjectIsID)
	}
	if m.SharedMessageID*100 > m.Total { // a few can be real
		r.problem("%d message(s) share a message ID with another message", m.SharedMessageID)
	}
	named := 0
	for _, g := range r.Folders.Unknown {
		named += g.NamedMessages
	}
	// These folders are listed, but an account whose standard folders moved
	// would look the same, so they stay a problem.
	if named > 0 {
		r.problem("%d message(s) are in folders without a known account, for example in an online archive", named)
	}
	if n := m.UnknownFolder - named; n > 0 {
		r.problem("%d message(s) are in unknown folders", n)
	}
	noName := 0
	for _, g := range r.Folders.Unnamed {
		// Outlook stores some standard folders without a name. The role is
		// shown for them, so nothing is lost.
		if expected := g.Cause == store.NameEmpty && g.Role != noRole; g.WithMessages && !expected {
			noName += g.Count
		}
	}
	if noName > 0 {
		r.problem("%d folder(s) with messages have no name", noName)
	}
	if r.Accounts.Total == 0 {
		r.problem("no account was found")
	}
	if n := r.Store.DamagedSections; n > 0 {
		r.problem("%d damaged section(s)", n)
	}
	if r.Store.IndexUnreadable {
		r.problem("the block index could not be read")
	}
}

// errDoctor stands for every error without a fixed word.
var errDoctor = errors.New("the store could not be read")

// publicError maps an error to a fixed word and an error with a fixed text,
// because the texts of other errors can hold paths and profile names.
func publicError(err error) (string, error) {
	for _, e := range []struct {
		err  error
		word string
	}{
		{ErrStoreMissing, "store_missing"},
		{ErrManyProfiles, "several_profiles"},
		{ErrStoreAccess, "no_access"},
		{snapshot.ErrUnstable, "store_kept_changing"},
		{hxstore.ErrNotHxStore, "not_an_hxstore_file"},
		{store.ErrUnsupportedVersion, "unsupported_format_version"},
		{context.Canceled, "cancelled"},
	} {
		if errors.Is(err, e.err) {
			if e.err == ErrStoreAccess { //nolint:errorlint // compares the table entry
				return e.word, fmt.Errorf("%w: %s", e.err, accessHint)
			}
			return e.word, e.err
		}
	}
	return "other", errDoctor
}

// plistValue reads one value of a property list with plutil, which is part
// of macOS, because Outlook ships a binary list. It returns "unknown" when
// the file or the value cannot be read.
func plistValue(ctx context.Context, path, key string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", key, "raw", "-o", "-", path).Output() //nolint:gosec // fixed program and paths
	if v := strings.TrimSpace(string(out)); err == nil && v != "" {
		return v
	}
	return unknown
}
