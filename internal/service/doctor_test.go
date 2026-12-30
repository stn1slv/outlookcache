package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stn1slv/outlookcache/internal/hxtest"
	"github.com/stn1slv/outlookcache/internal/store"
)

func TestDoctorReportsCountsWithoutMailContent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, hxtest.WriteSampleTwoAccounts(dir, now))
	r, err := Doctor(context.Background(), filepath.Join(dir, "HxStore.hxd"), "1.2.3", quiet)
	require.NoError(t, err)
	assert.Equal(t, "1.2.3", r.Version)
	assert.Empty(t, r.Problems)
	assert.Equal(t, "0x69", r.Store.FormatVersion)
	assert.Equal(t, 4, r.Items.Layouts["16.118"])
	assert.Equal(t, 4, r.Messages.Total)
	assert.Equal(t, 2, r.Messages.Unread)
	assert.Equal(t, map[string]int{"inline": 1, "efmdata": 1, "none": 2}, r.Messages.BodyKinds)
	assert.Equal(t, AccountReport{Total: 2, WithoutAddress: 1}, *r.Accounts)
	assert.Equal(t, FolderReport{
		Total: 7, WithoutName: 2, Unnamed: []UnnamedFolders{{Role: "deleted", Cause: store.NoRecord, Count: 2}},
	}, *r.Folders, "the sample has no record for the Deleted folders")

	out, err := json.Marshal(r)
	require.NoError(t, err)
	for _, private := range []string{
		"example.com", "Alice", "Bob", "Quarterly", "Lunch", "report.pdf", "Projects", "Inbox", "18750", "18800", dir, "HxStore",
	} {
		assert.NotContains(t, string(out), private)
	}
}

func TestDoctorReportsAStoreItCannotRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.hxd")
	require.NoError(t, os.WriteFile(bad, make([]byte, 4096), 0o600))
	require.NoError(t, hxtest.WriteSample(dir, now))
	newer := filepath.Join(dir, "HxStore.hxd")
	data, err := os.ReadFile(newer) //nolint:gosec // a test file
	require.NoError(t, err)
	data[8] = 'j'
	require.NoError(t, os.WriteFile(newer, data, 0o600)) //nolint:gosec // a test file

	for path, word := range map[string]string{
		filepath.Join(dir, "missing.hxd"): "store_missing", bad: "not_an_hxstore_file", newer: "unsupported_format_version",
	} {
		r, err := Doctor(context.Background(), path, "test", nil)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), dir, "no path in the error")
		assert.Equal(t, word, r.Store.Error)
		assert.Equal(t, []string{"the store could not be read (" + word + ")"}, r.Problems)
		out, err := json.Marshal(r)
		require.NoError(t, err)
		assert.NotContains(t, string(out), dir, "no path in the report")
		if path == newer {
			assert.Equal(t, 3, r.Items.Layouts["16.118"], "the layouts are checked for an unsupported version too")
		}
	}
}

func TestPublicErrorHidesPathsAndProfileNames(t *testing.T) {
	t.Parallel()
	for word, err := range map[string]error{
		"several_profiles": fmt.Errorf("%w (Private Name)", ErrManyProfiles),
		"no_access":        fmt.Errorf("%w: open /Users/private/x", ErrStoreAccess),
		"other":            errors.New("read /Users/private/x"),
	} {
		got, public := publicError(err)
		assert.Equal(t, word, got)
		assert.NotContains(t, strings.ToLower(public.Error()), "private/")
		assert.NotContains(t, public.Error(), "Private Name")
	}
}

func TestFindProblems(t *testing.T) {
	t.Parallel()
	r := Report{
		Store:    StoreReport{DamagedSections: 1, IndexUnreadable: true},
		Messages: &MessageReport{Total: 100, Skipped: 5, WithoutSender: 6, UnknownFolder: 5, BodyKinds: map[string]int{store.BodyUnparsed: 7, store.BodyNotStored: 8}},
		Folders: &FolderReport{UnnamedWithMail: 9, Unknown: []store.UnknownFolders{{NamedMessages: 4}, {Messages: 1}}, Unnamed: []UnnamedFolders{
			{Role: "inbox", Cause: store.NameEmpty, WithMessages: true, Count: 4}, // expected, the role is shown
			{Role: "none", Cause: store.NameEmpty, WithMessages: true, Count: 2},
			{Role: "inbox", Cause: store.NameNotRead, WithMessages: true, Count: 3},
			{Role: "drafts", Cause: store.NoRecord, Count: 7}, // no messages
		}},
		Accounts: &AccountReport{},
	}
	r.findProblems()
	assert.Equal(t, []string{
		"6 message(s) have no sender", "7 message(s) have a body in an unknown layout",
		"8 message(s) have no stored body; Outlook may store it when you open the message",
		"4 message(s) are in folders without a known account, for example in an online archive", "1 message(s) are in unknown folders",
		"5 folder(s) with messages have no name", "no account was found", "1 damaged section(s)", "the block index could not be read",
	}, r.Problems, "5 skipped of 105 are not more than 5%")

	r = Report{Messages: &MessageReport{Skipped: 9}, Folders: &FolderReport{}, Accounts: &AccountReport{Total: 1}}
	r.findProblems()
	assert.Equal(t, []string{"no message could be read", "9 message(s) could not be decoded"}, r.Problems)
}

func TestDoctorGroupsUnnamedFolders(t *testing.T) {
	t.Parallel()
	r := &Report{}
	r.count(&Snapshot{Store: &store.Store{
		Folders: []store.Folder{
			{ID: "1", Name: "Private", Role: "inbox"},
			{ID: "2", Role: "outbox", NoName: store.NameEmpty},
			{ID: "3", Role: "inbox", NoName: store.NoRecord},
			{ID: "4", Role: "outbox", NoName: store.NameEmpty},
			{ID: "5", Role: "inbox", NoName: store.NameInOtherCopy},
			{ID: "6", NoName: store.NameNotRead},
		},
		Messages: []store.Message{{FolderID: "1"}, {FolderID: "5"}},
	}})
	assert.Equal(t, FolderReport{Total: 6, WithoutName: 5, UnnamedWithMail: 1, Unnamed: []UnnamedFolders{
		{Role: "inbox", Cause: store.NameInOtherCopy, WithMessages: true, Count: 1},
		{Role: "inbox", Cause: store.NoRecord, Count: 1},
		{Role: "none", Cause: store.NameNotRead, Count: 1},
		{Role: "outbox", Cause: store.NameEmpty, Count: 2},
	}}, *r.Folders)
}

func TestDoctorFindsWrongMessageIDs(t *testing.T) {
	t.Parallel()
	later := now.Add(time.Hour)
	report := func(ms ...store.Message) *Report {
		r := &Report{}
		r.count(&Snapshot{Store: &store.Store{Messages: ms, Accounts: []store.Account{{ID: "a1", Address: "x"}}}})
		r.findProblems()
		return r
	}
	msg := func(id, subject string, sent time.Time) store.Message {
		return store.Message{MessageID: id, Subject: subject, Sent: &sent, Received: &sent, From: &store.Recipient{Name: "A"}}
	}

	r := report(msg("<1@x>", "one", now), msg("<1@x>", "two", later), msg("<2@x>", "<1@x>", now))
	assert.Equal(t, 2, r.Messages.SharedMessageID)
	assert.Equal(t, 1, r.Messages.SubjectIsID)
	assert.Equal(t, []string{"1 message(s) have a message ID as the subject", "2 message(s) share a message ID with another message"}, r.Problems)

	r = report(msg("<1@x>", "one", now), msg("<1@x>", "one", now), msg("", "a", now), msg("", "b", later))
	assert.Zero(t, r.Messages.SharedMessageID, "copies of one message, and messages without an ID, are fine")
	assert.Empty(t, r.Problems)
}

func TestDoctorReportsWhyFoldersAndBodiesAreUnknown(t *testing.T) {
	t.Parallel()
	r := &Report{}
	r.count(&Snapshot{Store: &store.Store{Stats: store.Stats{
		UnknownFolder:  3,
		UnknownFolders: []store.UnknownFolders{{Cause: store.UnknownNoInbox, Owners: 1, Folders: 2, Named: 1, Messages: 3, NamedMessages: 2, BodyKinds: map[string]int{"unparsed": 3}, RefsAt: []int{429, 477}}},
		UnparsedBodies: map[store.BodyCause]int{store.BodyNoClass: 3},
		NoClassBodies:  []store.NoClassBodies{{HTML: true, Messages: 3, BlocksMax: 2, HeadMin: 300, HeadMax: 400}},
	}}})
	folders, err := json.Marshal(r.Folders)
	require.NoError(t, err)
	assert.JSONEq(t, `{"total":0,"without_name":0,"unnamed_with_messages":0,
		"unknown":[{"cause":"account_without_inbox","owners":1,"folders":2,"named":1,"messages":3,"named_messages":2,"body_kinds":{"unparsed":3},"folder_refs_at":[429,477]}]}`, string(folders))
	messages, err := json.Marshal(r.Messages)
	require.NoError(t, err)
	assert.Contains(t, string(messages), `"unparsed_bodies":{"no_class":3}`)
	assert.Contains(t, string(messages), `"no_class_bodies":[{"early_class":false,"html":true,"file":false,"messages":3,"blocks_max":2,"head_min":300,"head_max":400}]`)
}

func TestDoctorTellsWhereUnparsedBodiesAre(t *testing.T) {
	t.Parallel()
	r := &Report{}
	r.count(&Snapshot{Store: &store.Store{
		Folders: []store.Folder{{ID: "1", AccountID: "a", Role: "inbox"}, {ID: "2", AccountID: "a", Name: "Private"}, {ID: "3", Name: "Archive"}},
		Messages: []store.Message{
			{AccountID: "a", FolderID: "1", BodyKind: store.BodyUnparsed},
			{AccountID: "a", FolderID: "1", BodyKind: store.BodyInline},
			{AccountID: "a", FolderID: "2", BodyKind: store.BodyUnparsed},
			{AccountID: "a", FolderID: "1", BodyKind: store.BodyNotStored},
			{FolderID: "3", BodyKind: store.BodyUnparsed},
			{FolderID: "3", BodyKind: store.BodyNotStored},
		},
		Stats: store.Stats{OtherBlockBodies: 1},
	}})
	assert.Equal(t, map[string]int{"inbox": 1, "none": 1}, r.Messages.UnparsedRoles, "without the messages that have no account")
	assert.Equal(t, map[string]int{"inbox": 1}, r.Messages.NotStoredRoles, "without the messages that have no account")
	assert.Equal(t, 1, r.Messages.OtherBlockBodies)
}
