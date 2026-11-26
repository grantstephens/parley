package listcore

import (
	"context"
	"errors"
	"time"
)

var ErrNotFound = errors.New("listcore: not found")

// MaxOutboxAttempts is how many claims an outbox item gets before it is
// terminally failed.
const MaxOutboxAttempts = 5

type StoredMessage struct {
	ID, ListID, ParentID, SenderMemberID int64 // SenderMemberID is 0 for a non-member
	OriginalMessageID, OurMessageID      string
	FromEmail, FromName, Subject         string
	Text, HTML                           string
	Disposition                          Disposition
	HoldReason                           string
	Aligned                              bool
	Attachments, Inline                  []Attachment
	ReceivedAt                           time.Time
}

type OutboxItem struct {
	ID                  string
	MessageID, MemberID int64
	Attempts            int
}

type Store interface {
	ListByAddress(ctx context.Context, address string) (List, error)
	ListByID(ctx context.Context, id int64) (List, error)
	// Subscriber is case-insensitive on email; ErrNotFound if absent.
	Subscriber(ctx context.Context, listID int64, email string) (Subscriber, error)
	SubscriberByMemberID(ctx context.Context, listID, memberID int64) (Subscriber, error)
	MemberByID(ctx context.Context, id int64) (Member, error)
	ActiveSubscribers(ctx context.Context, listID int64) ([]Subscriber, error)
	// SaveMessage writes the message, its attachments and outbox rows
	// "{id}-{memberID}" for recipients in one transaction. Idempotent on
	// ListID+OriginalMessageID; if the message already exists and is Accepted
	// it still inserts any missing outbox rows and returns created=false.
	SaveMessage(ctx context.Context, m StoredMessage, recipients []int64) (id int64, created bool, err error)
	// FindByMessageID matches the original or our Message-ID.
	FindByMessageID(ctx context.Context, listID int64, id string) (StoredMessage, error)
	MessageByID(ctx context.Context, id int64) (StoredMessage, error)
	// Ancestors are oldest first, excluding the message itself.
	Ancestors(ctx context.Context, messageID int64) ([]StoredMessage, error)
	// CountAccepted with senderMemberID 0 counts the whole list.
	CountAccepted(ctx context.Context, listID, senderMemberID int64, since time.Time) (int, error)
	// ClaimOutbox returns pending items plus items stuck "sending" past a
	// 5-minute lease, incrementing Attempts.
	ClaimOutbox(ctx context.Context, limit int) ([]OutboxItem, error)
	CompleteOutbox(ctx context.Context, id, providerID string) error
	// FailOutbox returns the item to pending, or terminal failed once
	// Attempts >= MaxOutboxAttempts.
	FailOutbox(ctx context.Context, id, reason string) error
}
