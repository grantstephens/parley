package listcore

import (
	"context"
	"net/http"
	"net/mail"
)

type Header struct{ Name, Value string }

// Attachment.ContentID has no angle brackets.
type Attachment struct {
	Filename, ContentType string
	Data                  []byte
	ContentID             string
	// ID and Size are set only when read back from the store.
	ID, Size int64
}

type InboundMessage struct {
	Recipient, EnvelopeFrom string
	From                    mail.Address
	AmbiguousFrom           bool
	Subject, MessageID      string
	InReplyTo, ContentType  string
	References              []string
	Headers                 []Header
	Text, HTML              string
	// AuthResults is the already-selected trusted Authentication-Results
	// value, "" if none.
	AuthResults string
	// AuthVerified means the provider itself established DMARC-aligned
	// authentication for the From domain; Ingest then trusts it and ignores
	// AuthResults. Providers that report no verdict leave it false.
	AuthVerified        bool
	Attachments, Inline []Attachment
}

type OutboundMessage struct {
	ID                  string
	To, From, ReplyTo   mail.Address
	Subject, MessageID  string
	InReplyTo           string
	References          []string
	Headers             []Header
	Text, HTML          string
	Attachments, Inline []Attachment
}

type SendResult struct {
	ID, ProviderID string
	Err            error
	// Permanent marks an Err that retrying cannot fix (the provider rejected
	// the message itself); Deliver then fails the outbox item for good.
	Permanent bool
}

type Capabilities struct{ AuthVerdicts, BatchAttachments bool }

type InboundDecoder interface {
	DecodeInbound(r *http.Request) (InboundMessage, error)
}

type Sender interface {
	SendBatch(ctx context.Context, msgs []OutboundMessage) []SendResult
	Capabilities() Capabilities
}
