package service

import (
	"fmt"
	"strings"
	"time"

	"github.com/stn1slv/outlookcache/internal/store"
)

// Message types of Filter.Type.
const (
	TypeMail    = "mail"    // IPM.Note and its subclasses
	TypeMeeting = "meeting" // meeting requests, responses and cancellations
	TypeOther   = "other"   // everything else, such as delivery reports
)

// typeOf returns the message type of an item class.
func typeOf(class string) string {
	c := strings.ToLower(class) + "."
	switch {
	case strings.HasPrefix(c, "ipm.note."):
		return TypeMail
	case strings.HasPrefix(c, "ipm.schedule.meeting."):
		return TypeMeeting
	}
	return TypeOther
}

// messageType returns Type in the form of the Type constants.
func (f Filter) messageType() string { return strings.ToLower(strings.TrimSpace(f.Type)) }

// dateRange returns the times that the date fields of the filter allow:
// from since on and before until. nil means no limit: the zero time is a
// limit that a caller can ask for.
func (f Filter) dateRange(now time.Time) (since, until *time.Time, err error) {
	if since, _, err = parseDate("since", f.Since, now.Location()); err != nil {
		return since, until, err
	}
	until, day, err := parseDate("until", f.Until, now.Location())
	if err != nil {
		return since, until, err
	}
	if day {
		next := until.AddDate(0, 0, 1) // the whole day is included
		until = &next
	}
	if since != nil && until != nil && !since.Before(*until) {
		return since, until, fmt.Errorf("%w: since must be before until", ErrInvalidArgument)
	}
	if f.Days > 0 {
		if t := now.AddDate(0, 0, -f.Days); since == nil || t.After(*since) {
			since = &t
		}
	}
	return since, until, nil
}

// parseDate reads a day (2026-12-23, in the zone loc) or an RFC 3339 time.
// day is true for a day. An empty text gives nil.
func parseDate(name, s string, loc *time.Location) (t *time.Time, day bool, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false, nil
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, loc); err == nil {
		return &t, true, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return &t, false, nil
	}
	return nil, false, fmt.Errorf("%w: %s must be a day such as 2026-12-23 or a time such as 2026-12-23T09:00:00Z", ErrInvalidArgument, name)
}

// sentBy reports whether the sender's name or address contains text, which
// must be in lower case.
func sentBy(m store.Message, text string) bool {
	return m.From != nil && (strings.Contains(strings.ToLower(m.From.Name), text) || strings.Contains(strings.ToLower(m.From.Address), text))
}

// plainQuotes replaces the typographic quotes that macOS can insert.
var plainQuotes = strings.NewReplacer("\u201c", `"`, "\u201d", `"`)

// queryTerms splits a query into lower-case words. Text in double quotes is
// one term.
func queryTerms(query string) []string {
	var out []string
	for i, part := range strings.Split(plainQuotes.Replace(strings.ToLower(query)), `"`) {
		if i%2 == 0 {
			out = append(out, strings.Fields(part)...)
		} else if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// missingTerms returns the terms that text, in lower case, does not contain.
func missingTerms(text string, terms []string) []string {
	var out []string
	for _, t := range terms {
		if !strings.Contains(text, t) {
			out = append(out, t)
		}
	}
	return out
}
