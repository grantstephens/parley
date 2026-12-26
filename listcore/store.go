package listcore

import (
	"context"
	"errors"
	"time"
)

var ErrNotFound = errors.New("listcore: not found")

// ErrLostLease means the outbox item was reclaimed (or finished) by another
// claim; the caller must not act on it.
var ErrLostLease = errors.New("listcore: outbox lease lost")

// MaxOutboxAttempts is how many claims an outbox item gets before it is
// terminally failed.
const MaxOutboxAttempts = 7

type StoredMessage struct {
	ID, ListID, ParentID, SenderMemberID int64 // SenderMemberID is 0 for a non-member
	OriginalMessageID, OurMessageID      string
	FromEmail, FromName, Subject         string
	Text, HTML                           string
	Headers                              []Header // allowlisted original headers only
	Disposition                          Disposition
	HoldReason                           string
	Aligned                              bool
	Attachments, Inline                  []Attachment
	ReceivedAt                           time.Time
	// Seq orders accepted posts by when they were accepted (0 while held), so a
	// post released from moderation after a digest went out is still ahead of
	// every digest cursor. Digest cursors count Seq, not ID.
	Seq int64
}

type OutboxItem struct {
	ID                  string
	MessageID, MemberID int64
	Attempts            int
}

// ConfirmParams is one press of the Confirm button. RequestedAt is when the
// confirmation link was issued; Policy is the list's join policy now.
type ConfirmParams struct {
	ListID        int64
	Email, Name   string
	RequestedAt   time.Time
	Policy        JoinPolicy
	Origin        string
	NoticeVersion int
}

type JoinOutcome int

const (
	JoinActivated JoinOutcome = iota + 1
	JoinPendingApproval
	JoinAlreadyActive
	// JoinRefused: the address is suppressed, or the person left after the
	// link was issued, or the list takes no public sign-ups.
	JoinRefused
)

type Store interface {
	ListByAddress(ctx context.Context, address string) (List, error)
	ListByID(ctx context.Context, id int64) (List, error)
	ListBySlug(ctx context.Context, slug string) (List, error)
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
	// Ancestors are oldest first, excluding the message itself. Attachment
	// data is not loaded.
	Ancestors(ctx context.Context, messageID int64) ([]StoredMessage, error)
	// CountAccepted with senderMemberID 0 counts the whole list.
	CountAccepted(ctx context.Context, listID, senderMemberID int64, since time.Time) (int, error)
	// CountAcceptedFrom counts accepted posts by sender address (case-insensitive),
	// for non-members who have no member id.
	CountAcceptedFrom(ctx context.Context, listID int64, email string, since time.Time) (int, error)
	// ClaimOutbox returns pending items plus items stuck "sending" past a
	// 5-minute lease, incrementing Attempts.
	ClaimOutbox(ctx context.Context, limit int) ([]OutboxItem, error)
	// DeliveryReport summarises the outbox for one list; failures are those
	// that finished at or after since. RetryFailed puts one post's failed
	// copies back in the queue and returns how many. CountFailedSince counts
	// copies that failed for good after since.
	DeliveryReport(ctx context.Context, listID int64, since time.Time) (DeliveryReport, error)
	RetryFailed(ctx context.Context, listID, messageID int64) (int, error)
	CountFailedSince(ctx context.Context, listID int64, since time.Time) (int, error)
	// CountAwaitingApproval counts people waiting to be approved (total) and
	// how many of them asked after since (fresh).
	CountAwaitingApproval(ctx context.Context, listID int64, since time.Time) (total, fresh int, err error)
	// InstanceTime and SetInstanceTime keep a named moment (when an alert last
	// went out, say); an unset one reads as the zero time.
	InstanceTime(ctx context.Context, key string) (time.Time, error)
	SetInstanceTime(ctx context.Context, key string, t time.Time) error
	// CompleteOutbox and FailOutbox act only on the claim the item came from
	// (state sending, same Attempts); otherwise they return ErrLostLease.
	CompleteOutbox(ctx context.Context, it OutboxItem, providerID string) error
	// FailOutbox returns the item to pending after an exponential backoff, or
	// terminal failed once Attempts >= MaxOutboxAttempts.
	FailOutbox(ctx context.Context, it OutboxItem, reason string) error
	// AbandonOutbox marks the claimed item terminally failed at once (a
	// permanent provider error); same lease check as FailOutbox.
	AbandonOutbox(ctx context.Context, it OutboxItem, reason string) error
	// RecordProviderMessageID stores the Message-ID the provider gave a sent
	// mail, found by the provider id CompleteOutbox saved. ErrNotFound if no
	// outbox row has that provider id (the event can beat CompleteOutbox).
	RecordProviderMessageID(ctx context.Context, providerID, messageID string) error
	// MailboxMessageIDs returns, for each stored message, the Message-ID that
	// member's mailbox holds: the original ID if they sent it, else the
	// provider ID of their copy. Messages with neither are absent.
	MailboxMessageIDs(ctx context.Context, memberID int64, messageIDs []int64) (map[int64]string, error)
	// ConfirmJoin completes a double opt-in in one transaction: creates the
	// member if new (a name is set only when none exists, never overwritten),
	// writes the consent record and returns the resulting subscriber.
	ConfirmJoin(ctx context.Context, c ConfirmParams) (JoinOutcome, Subscriber, error)
	// Unsubscribe ends a membership but keeps the row as history. Idempotent:
	// the first time and reason are kept. ErrNotFound if there is no membership.
	Unsubscribe(ctx context.Context, listID, memberID int64, reason UnsubReason) error
	ApproveMember(ctx context.Context, listID, memberID int64) error
	// RemoveMember deletes the subscription row only.
	RemoveMember(ctx context.Context, listID, memberID int64) error
	// Members returns every membership of the list, pending approvals first,
	// then by address.
	Members(ctx context.Context, listID int64) ([]Subscriber, error)
	// SetProfile changes the member-level name and address-visibility choice.
	SetProfile(ctx context.Context, memberID int64, name string, showAddress bool) error
	IsSuppressed(ctx context.Context, email string) (bool, error)
	UpdateList(ctx context.Context, l List) error
	// SuppressMember stops delivery to an address (hard bounce, complaint).
	// Idempotent and case-insensitive; the subscriber methods then report the
	// member as inactive.
	SuppressMember(ctx context.Context, email, reason string) error

	// Theme is the instance-wide look (brand colour and presets) as saved from
	// the Setup page; fields left empty mean their defaults. SetTheme saves it.
	Theme(ctx context.Context) (Theme, error)
	SetTheme(ctx context.Context, t Theme) error

	// RecordWebhook notes the last time the provider called the webhook with a
	// valid signature; LastWebhook returns it (the zero time if never). The
	// Email setup page uses it to show whether the webhook is wired up.
	RecordWebhook(ctx context.Context, at time.Time) error
	LastWebhook(ctx context.Context) (time.Time, error)

	// Home is the editable text of the public homepage (empty fields mean the
	// built-in wording); SetHome saves it.
	Home(ctx context.Context) (Home, error)
	SetHome(ctx context.Context, h Home) error

	// Logo is the admin-uploaded brand image shown at the top of every page
	// (zero Type when unset, and then pages show none); Favicon is the browser
	// tab icon (unset: the built-in monogram). The setters save them, empty
	// Data clears. HasLogo is the cheap check pages make on every render.
	Logo(ctx context.Context) (BrandAsset, error)
	HasLogo(ctx context.Context) (bool, error)
	SetLogo(ctx context.Context, a BrandAsset) error
	Favicon(ctx context.Context) (BrandAsset, error)
	SetFavicon(ctx context.Context, a BrandAsset) error

	// Tracking is the optional web analytics (unset ScriptURL means none);
	// SetTracking saves it.
	Tracking(ctx context.Context) (Tracking, error)
	SetTracking(ctx context.Context, t Tracking) error

	// AddMember adds a member an organiser vouches for (consent recorded as admin-added).
	AddMember(ctx context.Context, listID int64, m Member, role Role, mode DeliveryMode) (Subscriber, error)
	Lists(ctx context.Context) ([]List, error)
	SetMode(ctx context.Context, listID, memberID int64, mode DeliveryMode) error
	SetRole(ctx context.Context, listID, memberID int64, role Role) error
	SetCanPost(ctx context.Context, listID, memberID int64, canPost *bool) error
	// MemberByEmail matches the primary or a confirmed alternate address.
	MemberByEmail(ctx context.Context, email string) (Member, error)
	// Memberships lists every list the member has a row on, by list name.
	Memberships(ctx context.Context, memberID int64) ([]Membership, error)
	// ImportMember adds or updates one imported member; see ImportParams.
	ImportMember(ctx context.Context, p ImportParams) (ImportOutcome, Subscriber, error)
	// ConfirmImported activates an imported member who pressed Confirm.
	ConfirmImported(ctx context.Context, listID, memberID int64, noticeVersion int) error

	// Passkeys. The store keeps Credential opaque. AddPasskey returns
	// ErrPasskeyExists for a credential id already held; PasskeyByCredentialID
	// and DeletePasskey return ErrNotFound (DeletePasskey only for the member's
	// own). UpdatePasskey saves the credential record after a sign-in.
	AddPasskey(ctx context.Context, p Passkey) (Passkey, error)
	Passkeys(ctx context.Context, memberID int64) ([]Passkey, error)
	PasskeyByCredentialID(ctx context.Context, credentialID []byte) (Passkey, error)
	UpdatePasskey(ctx context.Context, id int64, credential []byte, usedAt time.Time) error
	DeletePasskey(ctx context.Context, memberID, id int64) error

	// Two-step sign-in: an authenticator app (TOTP), recovery codes, and
	// security keys (Passkey rows of KindSecurityKey). SetTOTP never replaces a
	// confirmed app; UseTOTPStep and UseRecoveryCode say whether the value was
	// good and unspent; TwoStepMembers is who on a list has a second step on;
	// ResetTwoStep removes the app, the codes and the security keys.
	SetTOTP(ctx context.Context, memberID int64, secret []byte) error
	TOTP(ctx context.Context, memberID int64) (TOTPRecord, error)
	ConfirmTOTP(ctx context.Context, memberID, step int64) error
	UseTOTPStep(ctx context.Context, memberID, step int64) (bool, error)
	DeleteTOTP(ctx context.Context, memberID int64) error
	ReplaceRecoveryCodes(ctx context.Context, memberID int64, hashes []string) error
	UseRecoveryCode(ctx context.Context, memberID int64, hash string) (bool, error)
	RecoveryCodesLeft(ctx context.Context, memberID int64) (int, error)
	TwoStepMembers(ctx context.Context, listID int64) (map[int64]bool, error)
	ResetTwoStep(ctx context.Context, memberID int64) error

	CreateSession(ctx context.Context, s Session) error
	// SessionByHash returns the session and its member; ErrNotFound if absent or expired.
	SessionByHash(ctx context.Context, hash string) (Session, Member, error)
	DeleteSession(ctx context.Context, hash string) error
	// UseToken records a single-use token id; fresh is false if it was used before.
	UseToken(ctx context.Context, id string, expires time.Time) (fresh bool, err error)
	// PurgeExpired deletes expired sessions and used-token records.
	PurgeExpired(ctx context.Context) error

	// HeldMessages are the list's held posts, newest first (attachment data not loaded).
	HeldMessages(ctx context.Context, listID int64) ([]StoredMessage, error)
	// ReleaseHeld accepts a held post and queues it for recipients in one
	// transaction. ErrNotFound if the message is not (or no longer) held.
	ReleaseHeld(ctx context.Context, messageID int64, recipients []int64) error
	// DeleteHeld deletes a held post. ErrNotFound if it is not held.
	DeleteHeld(ctx context.Context, messageID int64) error
	DenySender(ctx context.Context, listID int64, email string) error
	IsDenied(ctx context.Context, listID int64, email string) (bool, error)
	// DeniedSenders are the blocked addresses; AllowSender unblocks one.
	DeniedSenders(ctx context.Context, listID int64) ([]string, error)
	AllowSender(ctx context.Context, listID int64, email string) error
	// PurgeHeld deletes held posts received before the cutoff.
	PurgeHeld(ctx context.Context, listID int64, before time.Time) (int, error)
	CountHeldSince(ctx context.Context, listID int64, since time.Time) (int, error)
	SetModNotice(ctx context.Context, listID int64, at time.Time) error

	// MessagesAfter returns accepted posts with seq > afterSeq in seq order,
	// stopping at the first one received after upTo. Attachments carry names and
	// sizes, not data.
	MessagesAfter(ctx context.Context, listID, afterSeq int64, upTo time.Time) ([]StoredMessage, error)
	AdvanceDigest(ctx context.Context, listID, memberID, cursor int64) error

	// ArchiveIndex returns accepted posts newest first without bodies; a
	// non-zero before limits it to posts with a lower id.
	ArchiveIndex(ctx context.Context, listID, before int64, limit int) ([]StoredMessage, error)
	SearchArchive(ctx context.Context, listID int64, query string, limit int) ([]StoredMessage, error)
	// Thread returns every accepted post in the thread containing messageID,
	// oldest first, with bodies and attachment metadata.
	Thread(ctx context.Context, listID, messageID int64) ([]StoredMessage, error)
	// AttachmentData returns one non-inline attachment of an accepted post.
	AttachmentData(ctx context.Context, listID, messageID, attachmentID int64) (Attachment, error)

	// EraseMember anonymises a person everywhere the store keeps them.
	EraseMember(ctx context.Context, memberID int64) error
	MemberData(ctx context.Context, memberID int64) (MemberData, error)
	// AddAlt records a confirmed alternate address; it fails if another
	// member already uses the address.
	AddAlt(ctx context.Context, memberID int64, email string) error
	Alts(ctx context.Context, memberID int64) ([]string, error)
	RemoveAlt(ctx context.Context, memberID int64, email string) error

	Suppressions(ctx context.Context) ([]Suppression, error)
	Unsuppress(ctx context.Context, email string) error
}

type Membership struct {
	List List
	Sub  Subscriber
}

type Session struct {
	IDHash, CSRF         string
	MemberID             int64
	CreatedAt, ExpiresAt time.Time
}

type Suppression struct {
	Email, Reason string
	At            time.Time
}

type ImportOutcome string

const (
	ImportAdded   ImportOutcome = "added"
	ImportUpdated ImportOutcome = "updated"
	ImportSkipped ImportOutcome = "skipped"
)

// ImportParams is one CSV row. Reconfirm leaves the member pending until they
// press Confirm; otherwise they are active at once with unverified consent.
type ImportParams struct {
	ListID        int64
	Email, Name   string
	Role          Role
	Mode          DeliveryMode
	Reconfirm     bool
	RequestedAt   time.Time
	ConfirmedAt   time.Time
	Origin        string
	NoticeVersion int
}

// MemberData is everything held about one person, for a data-access request.
type MemberData struct {
	Member      Member
	Alternates  []string
	Memberships []Membership
	Passkeys    []Passkey
	Posts       []StoredMessage
}
