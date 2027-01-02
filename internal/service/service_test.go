package service

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stn1slv/outlookcache/internal/hxtest"
	"github.com/stn1slv/outlookcache/internal/store"
)

var (
	now     = time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	options = Options{Now: func() time.Time { return now }}
	quiet   = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func sample(t *testing.T) *Snapshot {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, hxtest.WriteSample(dir, now))
	s, err := Load(context.Background(), filepath.Join(dir, "HxStore.hxd"), quiet)
	require.NoError(t, err)
	return s
}

func ids(l List) []string {
	out := make([]string, 0, len(l.Messages))
	for _, r := range l.Messages {
		out = append(out, r.ID)
	}
	return out
}

const (
	m1 = "18800001"
	m2 = "18800002"
	m3 = "18800003"
)

func TestAccountsAndFolders(t *testing.T) {
	t.Parallel()
	s := sample(t)
	ctx := context.Background()

	accs, err := s.Accounts("BOB@example.com")
	require.NoError(t, err)
	require.Len(t, accs, 1)
	assert.Equal(t, "18750001", accs[0].ID)
	_, err = s.Accounts("nobody@example.com")
	require.ErrorIs(t, err, ErrNotFound)

	folders, err := s.Folders(ctx, "")
	require.NoError(t, err)
	byName := map[string]FolderRow{}
	for _, f := range folders {
		byName[f.Name+"/"+f.Role] = f
	}
	assert.Equal(t, 2, byName["Inbox/inbox"].Total)
	assert.Equal(t, 1, byName["Inbox/inbox"].Unread)
	assert.Equal(t, 1, byName["Inbox/inbox"].Unconfirmed, "message 2 is not in a direct slot")
	assert.Equal(t, 1, byName["Sent Items/sent"].Total)
	assert.Equal(t, "18750010", byName["Projects/"].ParentID)
	assert.Contains(t, byName, "deleted/deleted", "a role folder without a stored name shows its role")
}

func TestMessages(t *testing.T) {
	t.Parallel()
	s := sample(t)
	ctx := context.Background()
	tests := []struct {
		name string
		f    Filter
		want []string
	}{
		{"all, newest first", Filter{}, []string{m3, m1, m2}},
		{"folder by role", Filter{Folder: "INBOX"}, []string{m1, m2}},
		{"folder by name", Filter{Folder: "sent items"}, []string{m3}},
		{"folder by id", Filter{Folder: "18750020"}, []string{m3}},
		{"folder with spaces around it", Filter{Folder: " Sent Items "}, []string{m3}},
		{"folder by id in another form", Filter{Folder: " 0x0018750020"}, []string{m3}},
		{"account by id in another form", Filter{Account: " 0X0018750001", Folder: "inbox"}, []string{m1, m2}},
		{"unread", Filter{Unread: true}, []string{m1}},
		{"days", Filter{Days: 1}, []string{m3, m1}},
		{"days beyond the duration range", Filter{Days: 300000}, []string{m3, m1, m2}},
		{"confirmed only", Filter{ConfirmedOnly: true}, []string{m3, m1}},
		{"limit", Filter{Limit: 1}, []string{m3}},
		{"account by address", Filter{Account: "bob@example.com", Folder: "inbox"}, []string{m1, m2}},
		{"empty folder", Filter{Folder: "projects"}, []string{}},
		{"from a name", Filter{From: " ALICE ex"}, []string{m1}},
		{"from an address", Filter{From: "carol@"}, []string{m2}},
		{"from nobody", Filter{From: "nobody"}, []string{}},
		{"since a day", Filter{Since: "2026-11-25"}, []string{m3, m1}},
		{"until a day, included", Filter{Until: "2026-11-23"}, []string{m2}},
		{"one day", Filter{Since: "2026-11-23", Until: "2026-11-23"}, []string{m2}},
		{"since a time", Filter{Since: "2026-11-25T11:15:00Z"}, []string{m3}},
		{"until a time, not included", Filter{Until: "2026-11-25T12:30:00+01:00"}, []string{m1, m2}},
		{"days and since", Filter{Days: 1, Since: "2026-11-01"}, []string{m3, m1}},
		{"since and days", Filter{Days: 30, Since: "2026-11-25"}, []string{m3, m1}},
		{"type mail", Filter{Type: " Mail"}, []string{m3, m1, m2}},
		{"type meeting", Filter{Type: "meeting"}, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rows, err := s.Messages(ctx, tt.f, options)
			require.NoError(t, err)
			assert.Equal(t, tt.want, ids(rows))
		})
	}
	_, err := s.Messages(ctx, Filter{Folder: "nope"}, options)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = s.Messages(ctx, Filter{Folder: "  "}, options)
	require.ErrorIs(t, err, ErrNotFound, "spaces do not mean all folders")
	_, err = s.Messages(ctx, Filter{Account: "nobody@example.com"}, options)
	require.ErrorIs(t, err, ErrNotFound)
	assert.NotContains(t, err.Error(), "nobody", "the error does not repeat the address")
	_, err = s.Messages(ctx, Filter{Limit: -1}, options)
	require.ErrorIs(t, err, ErrInvalidArgument)

	l, err := s.Messages(ctx, Filter{Folder: "inbox", Limit: 1}, options)
	require.NoError(t, err)
	assert.True(t, l.More, "a second inbox message exists")
	assert.Equal(t, "Inbox", l.Messages[0].FolderName)
	assert.Equal(t, "inbox", l.Messages[0].FolderRole)
	assert.False(t, l.Messages[0].Read)
	l, err = s.Messages(ctx, Filter{Folder: "inbox", Limit: 2}, options)
	require.NoError(t, err)
	assert.False(t, l.More, "exactly two inbox messages")
	assert.Equal(t, 1, l.Unconfirmed())
}

func TestSearch(t *testing.T) {
	t.Parallel()
	s := sample(t)
	ctx := context.Background()
	for query, want := range map[string][]string{
		"QUARTERLY":           {m3, m1},
		"carol@example.com":   {m2},
		"report.pdf":          {m1},
		"noon":                {m2}, // in the preview
		"friday":              {m2},
		"older text":          {},
		"numbers alice":       {m3, m1}, // words in different fields
		"attached QUARTER":    {m1},     // any order, part of a word
		"quarterly lunch":     {},       // every word must match
		`"noon on friday"`:    {m2},
		`"friday noon"`:       {},
		`lunch "at noon"`:     {m2},
		"\u201cat noon\u201d": {m2},
	} {
		l, err := s.Search(ctx, query, false, Filter{}, options)
		require.NoError(t, err, query)
		assert.Equal(t, want, ids(l), query)
	}
	l, err := s.Search(ctx, `quarterly "older text"`, true, Filter{}, options)
	require.NoError(t, err)
	assert.Equal(t, []string{m1}, ids(l), "words in the subject and in the quoted text of the body")
	assert.Zero(t, l.UnreadableBodies)

	s.Profile = t.TempDir() // the EFMData file of message 2 is now missing
	l, err = s.Search(ctx, `"friday at"`, true, Filter{}, options)
	require.NoError(t, err)
	assert.Empty(t, l.Messages)
	assert.Equal(t, 1, l.UnreadableBodies, "an unreadable body is counted, not hidden")
	for _, empty := range []string{"  ", `""`, `" "`} {
		_, err = s.Search(ctx, empty, false, Filter{}, options)
		require.ErrorIs(t, err, ErrInvalidArgument, empty)
	}
}

func TestMessageBodies(t *testing.T) {
	t.Parallel()
	s := sample(t)
	ctx := context.Background()

	d, err := s.Message(ctx, m1, "", false, options)
	require.NoError(t, err)
	assert.Equal(t, Body{Kind: store.BodyInline, Source: "inline", Text: "The numbers are attached.", QuoteRemoved: true}, d.Body)
	assert.Equal(t, "Quarterly numbers", d.Subject)

	d, err = s.Message(ctx, m1, "", true, options)
	require.NoError(t, err)
	assert.Contains(t, d.Body.Text, "older text")
	assert.False(t, d.Body.QuoteRemoved)

	d, err = s.Message(ctx, m2, "", false, options)
	require.NoError(t, err)
	assert.Equal(t, Body{Kind: store.BodyExternal, Source: "efmdata:42.dat", Text: "Lunch at noon on Friday?"}, d.Body)

	d, err = s.Message(ctx, m3, "", false, options)
	require.NoError(t, err)
	assert.Equal(t, Body{Kind: store.BodyNone}, d.Body)
	assert.Equal(t, "Thanks, got it.", d.Preview)

	d, err = s.Message(ctx, m2, "", false, Options{MaxContent: 5})
	require.NoError(t, err)
	assert.Equal(t, "Lunch", d.Body.Text)
	assert.True(t, d.Body.Truncated)

	_, err = s.Message(ctx, "18800099", "", false, options)
	require.ErrorIs(t, err, ErrNotFound)

	d, err = s.Message(ctx, "0x0018800001", "bob@example.com", false, options)
	require.NoError(t, err, "other forms of the ID and the owning account")
	assert.Equal(t, m1, d.ID)
	_, err = s.Message(ctx, m1, "18750099", false, options)
	require.ErrorIs(t, err, ErrNotFound, "unknown account")
	_, err = s.Message(ctx, m1, "", false, Options{MaxContent: -1})
	require.ErrorIs(t, err, ErrInvalidArgument)
}

func TestBodyThatIsNotStoredIsReported(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, hxtest.WriteSampleNotStored(dir, now))
	s, err := Load(context.Background(), filepath.Join(dir, "HxStore.hxd"), quiet)
	require.NoError(t, err)
	d, err := s.Message(context.Background(), m2, "", false, options)
	require.NoError(t, err)
	assert.Equal(t, Body{Kind: store.BodyNotStored}, d.Body)
	l, err := s.Search(context.Background(), `"friday at"`, true, Filter{}, options)
	require.NoError(t, err)
	assert.Empty(t, l.Messages)
	assert.Equal(t, 1, l.UnreadableBodies, "a body that is not stored is counted, not hidden")
}

func TestMissingEFMDataFileIsReported(t *testing.T) {
	t.Parallel()
	s := sample(t)
	s.Profile = t.TempDir() // no Files/S0 here
	d, err := s.Message(context.Background(), m2, "", false, options)
	require.NoError(t, err)
	assert.Equal(t, store.BodyExternal, d.Body.Kind)
	assert.Empty(t, d.Body.Text)
	assert.Contains(t, d.Body.Error, "no readable EFMData file")
}

func TestThread(t *testing.T) {
	t.Parallel()
	s := sample(t)
	ctx := context.Background()
	th, next, err := s.Thread(ctx, "18800101", "", false, 0, "", options)
	require.NoError(t, err)
	assert.Empty(t, next)
	require.Len(t, th, 2)
	assert.Equal(t, m1, th[0].ID, "oldest first")
	assert.Equal(t, m3, th[1].ID)
	assert.Equal(t, "The numbers are attached.", th[0].Body.Text)

	th, next, err = s.Thread(ctx, "18800101", "", false, 1, "", options)
	require.NoError(t, err)
	assert.NotEmpty(t, next)
	require.Len(t, th, 1)
	assert.Equal(t, m3, th[0].ID, "the limit keeps the newest messages")

	_, _, err = s.Thread(ctx, "18800199", "", false, 0, "", options)
	require.ErrorIs(t, err, ErrNotFound)
	_, _, err = s.Thread(ctx, "18800101", "bob@example.com", false, 0, "", options)
	require.NoError(t, err)
	_, _, err = s.Thread(ctx, "zz", "", false, 0, "", options)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestLoadErrors(t *testing.T) {
	t.Parallel()
	_, err := Load(context.Background(), filepath.Join(t.TempDir(), "HxStore.hxd"), quiet)
	require.ErrorIs(t, err, ErrStoreMissing)

	locked := t.TempDir()
	require.NoError(t, hxtest.WriteSample(locked, now))
	require.NoError(t, os.Chmod(filepath.Join(locked, "HxStore.hxd"), 0))
	_, err = Load(context.Background(), filepath.Join(locked, "HxStore.hxd"), nil)
	require.ErrorIs(t, err, ErrStoreAccess, "a file that cannot be opened; a nil logger is allowed")
	assert.Contains(t, err.Error(), "Full Disk Access")

	dir := t.TempDir()
	require.NoError(t, hxtest.WriteSample(dir, now))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = Load(ctx, filepath.Join(dir, "HxStore.hxd"), quiet)
	require.ErrorIs(t, err, context.Canceled)
}

func TestCanceledQueries(t *testing.T) {
	t.Parallel()
	s := sample(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.Messages(ctx, Filter{}, options)
	require.ErrorIs(t, err, context.Canceled)
	_, err = s.Folders(ctx, "")
	require.ErrorIs(t, err, context.Canceled)
	_, err = s.Message(ctx, m1, "", false, options)
	require.ErrorIs(t, err, context.Canceled)
	_, err = s.Search(ctx, "x", true, Filter{}, options)
	require.ErrorIs(t, err, context.Canceled)
}

func TestFindStore(t *testing.T) {
	t.Parallel()
	profiles := func(t *testing.T, withStore ...string) string {
		t.Helper()
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, "Empty Profile"), 0o700))
		for _, name := range withStore {
			require.NoError(t, os.Mkdir(filepath.Join(dir, name), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(dir, name, "HxStore.hxd"), nil, 0o600))
		}
		return dir
	}

	dir := profiles(t, "Main Profile", "Other")
	p, err := FindStore(dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "Main Profile", "HxStore.hxd"), p, "the default profile wins")

	dir = profiles(t, "Main Identity")
	p, err = FindStore(dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "Main Identity", "HxStore.hxd"), p, "the only profile with a store")

	dir = profiles(t)
	p, err = FindStore(dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "Main Profile", "HxStore.hxd"), p, "no store: Load reports the default path")

	p, err = FindStore(filepath.Join(dir, "missing"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "missing", "Main Profile", "HxStore.hxd"), p)

	_, err = FindStore(profiles(t, "A", "B"))
	require.ErrorIs(t, err, ErrManyProfiles)
	require.ErrorContains(t, err, "(A, B)")

	dir = profiles(t, "Main Identity")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "Main Profile", "HxStore.hxd"), 0o700))
	p, err = FindStore(dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "Main Identity", "HxStore.hxd"), p, "a folder is not a store")

	dir = profiles(t, "Main Identity")
	require.NoError(t, os.Chmod(dir, 0o111))       //nolint:gosec // searchable, not listable
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // let TempDir clean up
	_, err = FindStore(dir)
	require.ErrorIs(t, err, ErrStoreAccess)
}

func TestPagesFollowEachOther(t *testing.T) {
	t.Parallel()
	s := sample(t)
	ctx := context.Background()
	got := make([]string, 0, 3)
	f := Filter{Limit: 1}
	for range 3 {
		l, err := s.Messages(ctx, f, options)
		require.NoError(t, err)
		require.Len(t, l.Messages, 1)
		assert.Equal(t, l.More, l.Next != "")
		got = append(got, l.Messages[0].ID)
		f.Cursor = l.Next
		if len(got) == 1 { // new mail between two pages
			at := now.Add(time.Hour)
			s.Store.Messages = append(s.Store.Messages, store.Message{ID: "18800009", Received: &at})
		}
	}
	assert.Equal(t, []string{m3, m1, m2}, got, "new mail neither repeats nor hides a message")
	assert.Empty(t, f.Cursor, "the last page has no cursor")

	// Messages with equal or missing times are ordered by ID.
	at := now.Add(-time.Hour)
	s = &Snapshot{Store: &store.Store{Messages: []store.Message{
		{ID: "a1", Received: &at}, {ID: "a2", Received: &at}, {ID: "a3"}, {ID: "a4"},
	}}}
	got, f = nil, Filter{Limit: 1}
	for {
		l, err := s.Messages(ctx, f, options)
		require.NoError(t, err)
		got = append(got, ids(l)...)
		if f.Cursor = l.Next; f.Cursor == "" {
			break
		}
	}
	assert.Equal(t, []string{"a2", "a1", "a4", "a3"}, got)

	for _, bad := range []string{"x", "18800001", "2026-11-25T12:00:00Z", "2026-11-25T12:00:00Z_zz"} {
		_, err := s.Messages(ctx, Filter{Cursor: bad}, options)
		require.ErrorIs(t, err, ErrInvalidArgument, bad)
	}
}

func TestFilterErrors(t *testing.T) {
	t.Parallel()
	s := sample(t)
	for name, f := range map[string]Filter{
		"type": {Type: "note"}, "since": {Since: "yesterday"}, "until": {Until: "23.12.2026"},
		"since must be before until": {Since: "2026-11-25", Until: "2026-11-24"},
	} {
		_, err := s.Messages(context.Background(), f, options)
		require.ErrorIs(t, err, ErrInvalidArgument, name)
		require.ErrorContains(t, err, name)
	}
}

func TestFilterDaysUseTheLocalZone(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone("test", 2*3600)
	since, until, err := Filter{Since: "2026-11-25", Until: "2026-11-25"}.dateRange(now.In(zone))
	require.NoError(t, err)
	assert.True(t, since.Equal(time.Date(2026, 11, 24, 22, 0, 0, 0, time.UTC)))
	assert.True(t, until.Equal(time.Date(2026, 11, 25, 22, 0, 0, 0, time.UTC)))

	s := &Snapshot{Store: &store.Store{Messages: []store.Message{{ID: "a1"}}}}
	for _, f := range []Filter{{Since: "2026-11-25"}, {Until: "2026-11-25"}, {Since: "0001-01-01T00:00:00Z"}, {Days: 1_000_000}} {
		l, err := s.Messages(context.Background(), f, options)
		require.NoError(t, err)
		assert.Empty(t, l.Messages, "a message without a time is in no date range")
	}
}

func TestFilterUntilTheZeroTime(t *testing.T) {
	t.Parallel()
	l, err := sample(t).Messages(context.Background(), Filter{Until: "0001-01-01T00:00:00Z"}, options)
	require.NoError(t, err)
	assert.Empty(t, l.Messages, "the zero time is a limit too")
}

func TestListsCheckTheOptions(t *testing.T) {
	t.Parallel()
	s, bad := sample(t), Options{MaxContent: -1}
	_, err := s.Messages(context.Background(), Filter{}, bad)
	require.ErrorIs(t, err, ErrInvalidArgument)
	_, err = s.Search(context.Background(), "lunch", false, Filter{}, bad)
	require.ErrorIs(t, err, ErrInvalidArgument)
}

func TestTypeOf(t *testing.T) {
	t.Parallel()
	for class, want := range map[string]string{
		"IPM.Note": TypeMail, "ipm.note.Rules.OofTemplate.Microsoft": TypeMail, "IPM.Notebook": TypeOther,
		"IPM.Schedule.Meeting.Request": TypeMeeting, "IPM.Schedule.Meeting.Resp.Pos": TypeMeeting,
		"REPORT.IPM.Note.NDR": TypeOther, "": TypeOther,
	} {
		assert.Equal(t, want, typeOf(class), class)
	}
}

func TestSelectMessagesKeepsTheOrderOfParallelMatches(t *testing.T) {
	t.Parallel()
	batch := runtime.GOMAXPROCS(0) * batchPerWorker
	total := 3*batch + 1
	s := &Snapshot{Store: &store.Store{}}
	for i := range total {
		at := now.Add(-time.Duration(i) * time.Minute)
		s.Store.Messages = append(s.Store.Messages, store.Message{ID: strconv.FormatInt(int64(0x1000+i), 16), Received: &at})
	}
	index := func(m store.Message) int { return int(now.Sub(*m.Received) / time.Minute) }
	var calls atomic.Int64
	match := func(m store.Message) (ok, unreadable bool) {
		calls.Add(1)
		return index(m)%3 == 0, index(m)%3 == 1
	}

	for _, limit := range []int{0, total} { // one batch, several batches
		calls.Store(0)
		l, err := s.selectMessages(context.Background(), Filter{Limit: limit}, options, match)
		require.NoError(t, err)
		require.Len(t, l.Messages, batch+1)
		for i, m := range l.Messages {
			require.Equal(t, i*3, index(m.Message))
		}
		assert.Equal(t, batch, l.UnreadableBodies)
		assert.EqualValues(t, total, calls.Load())
	}

	calls.Store(0)
	l, err := s.selectMessages(context.Background(), Filter{Limit: 2}, options, match)
	require.NoError(t, err)
	assert.Len(t, l.Messages, 2)
	assert.True(t, l.More)
	assert.Equal(t, 2, l.UnreadableBodies, "only messages before the end of the page count")
	assert.EqualValues(t, batch, calls.Load(), "one batch is enough")

	ctx, cancel := context.WithCancel(context.Background())
	_, err = s.selectMessages(ctx, Filter{}, options, func(store.Message) (bool, bool) {
		cancel()
		return true, false
	})
	require.ErrorIs(t, err, context.Canceled, "a cancelled search returns no partial list")
}

func TestOlderFormatGivesTheSameResults(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	results := func(write func(string, time.Time) error) (List, []FolderRow, []MessageDetail) {
		dir := t.TempDir()
		require.NoError(t, write(dir, now))
		s, err := Load(ctx, filepath.Join(dir, "HxStore.hxd"), quiet)
		require.NoError(t, err)
		l, err := s.Messages(ctx, Filter{}, options)
		require.NoError(t, err)
		folders, err := s.Folders(ctx, "")
		require.NoError(t, err)
		thread, _, err := s.Thread(ctx, "18800101", "", true, 0, "", options)
		require.NoError(t, err)
		return l, folders, thread
	}
	list, folders, thread := results(hxtest.WriteSample)
	oldList, oldFolders, oldThread := results(hxtest.WriteSampleOlder)
	require.Len(t, list.Messages, 3)
	assert.Equal(t, list, oldList)
	assert.Equal(t, folders, oldFolders)
	assert.Equal(t, thread, oldThread)
	assert.Equal(t, "<18800003@example.com>", list.Messages[0].MessageID, "the reply has its own ID, not the one it answers")
}

func TestFolderWithoutNameShowsItsRole(t *testing.T) {
	t.Parallel()
	unnamed := []store.Folder{{ID: "1", Role: "inbox", NoName: store.NameEmpty}, {ID: "2", NoName: store.NameEmpty}}
	s := &Snapshot{
		Store:   &store.Store{Folders: unnamed, Messages: []store.Message{{ID: "a", FolderID: "1"}, {ID: "b", FolderID: "2"}}},
		folders: map[string]store.Folder{"1": unnamed[0], "2": unnamed[1]},
	}
	folders, err := s.Folders(context.Background(), "")
	require.NoError(t, err)
	require.Len(t, folders, 2)
	assert.Equal(t, "inbox", folders[0].Name)
	assert.Empty(t, folders[1].Name, "no role to show")
	assert.Empty(t, s.Store.Folders[0].Name, "the store data is not changed")
	assert.Equal(t, "inbox", s.row(s.Store.Messages[0]).FolderName)
	assert.Empty(t, s.row(s.Store.Messages[1]).FolderName)
}

func TestFolderNameWinsOverOtherIDForm(t *testing.T) {
	t.Parallel()
	folders := []store.Folder{{ID: "2024"}, {ID: "3", Name: "02024"}, {ID: "4", Name: " Old "}, {ID: "5", Name: "Old"}}
	s := &Snapshot{Store: &store.Store{Folders: folders}, folders: map[string]store.Folder{}}
	for _, f := range folders {
		s.folders[f.ID] = f
	}
	for folder, want := range map[string]string{"2024": "2024", "02024": "3", "0x2024": "2024", " old ": "4", "old": "5", "old ": "5"} {
		got, err := s.folderIDs(folder, "")
		require.NoError(t, err, folder)
		assert.Equal(t, map[string]bool{want: true}, got, "%q", folder)
	}
}

func TestFolderWithoutAccount(t *testing.T) {
	t.Parallel()
	folders := []store.Folder{{ID: "1", AccountID: "a1", Name: "Old mail"}, {ID: "2", Name: "Old mail"}}
	s := &Snapshot{
		Store: &store.Store{
			Accounts: []store.Account{{ID: "a1"}}, Folders: folders,
			Messages: []store.Message{{ID: "a", AccountID: "a1", FolderID: "1"}, {ID: "b", FolderID: "2"}},
		},
		folders: map[string]store.Folder{"1": folders[0], "2": folders[1]},
	}
	for account, want := range map[string]int{"": 2, "a1": 1} {
		rows, err := s.Folders(context.Background(), account)
		require.NoError(t, err)
		assert.Len(t, rows, want, "folders with account %q", account)
		list, err := s.Messages(context.Background(), Filter{Account: account, Folder: "old mail"}, Options{})
		require.NoError(t, err)
		assert.Len(t, list.Messages, want, "messages with account %q", account)
	}
	_, err := s.Messages(context.Background(), Filter{Account: "a1", Folder: "2"}, Options{})
	require.ErrorIs(t, err, ErrNotFound, "the folder does not belong to the account")
	_, err = s.Messages(context.Background(), Filter{Account: "a1", Folder: "0x2"}, Options{})
	require.ErrorIs(t, err, ErrNotFound, "also with the ID in another form")
	assert.Equal(t, "Old mail", s.row(s.Store.Messages[1]).FolderName)
}
