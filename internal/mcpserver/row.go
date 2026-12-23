package mcpserver

import (
	"time"

	"github.com/stn1slv/outlookcache/internal/service"
	"github.com/stn1slv/outlookcache/internal/store"
)

const (
	maxRowPreview = 120 // characters of the preview in a list row
	maxRowTo      = 3   // To recipients in a list row
)

// messageRow is a message in list_messages and search_messages. It holds
// what a client needs to choose a message; read_message returns every field.
type messageRow struct {
	ID             string   `json:"id"`
	ConversationID string   `json:"conversation_id,omitempty"`
	AccountID      string   `json:"account_id,omitempty"`
	Folder         string   `json:"folder,omitempty" jsonschema:"folder name, or its role when it has no name"`
	Date           string   `json:"date,omitempty" jsonschema:"received time, or the sent time when there is none"`
	From           string   `json:"from,omitempty"`
	To             []string `json:"to,omitempty" jsonschema:"the first 3 To recipients"`
	Recipients     int      `json:"recipients" jsonschema:"number of all To, Cc and Bcc recipients"`
	Subject        string   `json:"subject"`
	Preview        string   `json:"preview,omitempty" jsonschema:"the first 120 characters"`
	Read           bool     `json:"read"`
	Confirmed      bool     `json:"confirmed" jsonschema:"false when the message may already be deleted"`
	HasAttachments bool     `json:"has_attachments,omitempty" jsonschema:"left out when false"`
	Importance     string   `json:"importance,omitempty" jsonschema:"left out when normal"`
	ItemClass      string   `json:"item_class,omitempty" jsonschema:"left out for normal mail (IPM.Note)"`
}

func compactRow(m service.MessageRow) messageRow {
	r := messageRow{
		ID: m.ID, ConversationID: m.ConversationID, AccountID: m.AccountID, Folder: m.FolderName, Subject: m.Subject,
		Recipients: len(m.To) + len(m.Cc) + len(m.Bcc), Read: m.Read, Confirmed: m.Confirmed, HasAttachments: m.HasAttachments,
	}
	if r.Folder == "" {
		r.Folder = m.FolderRole
	}
	if at := service.When(m.Message); !at.IsZero() {
		r.Date = at.UTC().Format(time.RFC3339)
	}
	if m.From != nil {
		r.From = m.From.Address
		if m.From.Name != "" && m.From.Address != "" {
			r.From = m.From.Name + " <" + m.From.Address + ">"
		} else if m.From.Name != "" {
			r.From = m.From.Name
		}
	}
	for _, to := range m.To[:min(len(m.To), maxRowTo)] {
		r.To = append(r.To, nameOrAddress(to))
	}
	r.Preview = m.Preview
	if p := []rune(m.Preview); len(p) > maxRowPreview {
		r.Preview = string(p[:maxRowPreview]) + "…"
	}
	if m.Importance != "normal" {
		r.Importance = m.Importance
	}
	if m.ItemClass != "IPM.Note" {
		r.ItemClass = m.ItemClass
	}
	return r
}

func nameOrAddress(r store.Recipient) string {
	if r.Name != "" {
		return r.Name
	}
	return r.Address
}
