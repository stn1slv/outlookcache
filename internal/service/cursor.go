package service

import (
	"fmt"
	"strings"
	"time"

	"github.com/stn1slv/outlookcache/internal/store"
)

// cursorOf returns the cursor of the page that follows m: its time and ID.
// It names a place in the order of the messages and not a row number, so
// new mail does not move the next page.
func cursorOf(m store.Message) string {
	return When(m).UTC().Format(time.RFC3339Nano) + "_" + m.ID
}

// parseCursor returns a message with the time and ID of a cursor.
func parseCursor(cursor string) (store.Message, error) {
	at, id, _ := strings.Cut(cursor, "_")
	t, err := time.Parse(time.RFC3339Nano, at)
	id, ok := canonID(id)
	if err != nil || !ok {
		return store.Message{}, fmt.Errorf("%w: cursor must be the next_cursor of an earlier result", ErrInvalidArgument)
	}
	return store.Message{ID: id, Received: &t}, nil
}
