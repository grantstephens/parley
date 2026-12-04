// Package listcore holds every rule of the list: authentication alignment,
// posting policy, sanitising, outbound rewrite and the pipeline. It imports no
// database driver, provider package or web framework.
package listcore

import (
	"strings"
	"time"
)

// ProductURL is Parley's own homepage: outbound mail footers and the web
// footer logo link here, never the list's pages.
const ProductURL = "https://parley.hub13.xyz"

// BrandAsset is an admin-uploaded logo or favicon. A zero Type means unset,
// which the renderer replaces with the built-in pennant.
type BrandAsset struct {
	Type string // image/svg+xml, image/png, image/webp, image/gif, image/x-icon
	Data []byte
}

// Tracking is the optional web analytics: the script URL and the website id
// an analytics host such as Umami hands out. Both empty means no tracking.
type Tracking struct {
	ScriptURL string // e.g. https://umami.example.org/script.js
	WebsiteID string
}

type Role string

const (
	RoleOwner     Role = "owner"
	RoleModerator Role = "moderator"
	RoleMember    Role = "member"
)

type PostPolicy string

const (
	PostAnyMember       PostPolicy = "any_member"
	PostApprovedPosters PostPolicy = "approved_posters"
	PostModeratorsOnly  PostPolicy = "moderators_only"
)

type NonMemberPolicy string

const (
	NonMemberReject NonMemberPolicy = "reject"
	NonMemberHold   NonMemberPolicy = "hold"
	NonMemberAccept NonMemberPolicy = "accept"
)

type JoinPolicy string

const (
	JoinOpen       JoinPolicy = "open"
	JoinApproval   JoinPolicy = "approval"
	JoinInviteOnly JoinPolicy = "invite_only"
)

type DeliveryMode string

const (
	ModeAll     DeliveryMode = "all"
	ModeDaily   DeliveryMode = "daily"
	ModeWeekly  DeliveryMode = "weekly"
	ModeWebOnly DeliveryMode = "web_only"
)

type RemoteImages string

const (
	RemoteImagesBlock RemoteImages = "block"
	RemoteImagesAllow RemoteImages = "allow"
)

type Disposition string

const (
	Accepted  Disposition = "accepted"
	Held      Disposition = "held"
	Rejected  Disposition = "rejected"
	Dropped   Disposition = "dropped"
	Duplicate Disposition = "duplicate"
)

type List struct {
	ID                       int64
	Slug, Name, Address      string
	PostPolicy               PostPolicy
	NonMemberPolicy          NonMemberPolicy
	JoinPolicy               JoinPolicy
	DefaultMode              DeliveryMode
	RemoteImages             RemoteImages
	ArchivePublic            bool
	MaxAttachmentBytes       int64
	MaxInlineBytes           int64
	MaxPostsPerSenderPerHour int
	MaxPostsPerListPerHour   int
	SubjectTag               string
	// PrivacyNotice is shown on the confirm page; NoticeVersion is bumped
	// whenever its text changes, and is what a consent record stores. A list
	// with an empty notice cannot take public sign-ups.
	PrivacyNotice string
	NoticeVersion int

	// Digests go out at DigestHour (0-23) local time in Timezone (an IANA
	// name); weekly digests on DigestWeekday (0 Sunday .. 6 Saturday).
	DigestHour, DigestWeekday int
	Timezone                  string
	// AllowedModes are the delivery modes a member may pick.
	AllowedModes []DeliveryMode
	// HeldDays is how long a held post waits for a moderator before it is deleted.
	HeldDays int
	// ModerateFirstN holds a member's first N posts for review (0 = off).
	ModerateFirstN int
	// QuoteTrimLive trims quoted replies in live email too (off by default;
	// the archive and digests always trim).
	QuoteTrimLive bool
	// LastModNotice is when moderators were last emailed about held posts.
	LastModNotice time.Time
}

// Allows reports whether members may choose mode on this list.
func (l List) Allows(mode DeliveryMode) bool {
	for _, m := range l.AllowedModes {
		if m == mode {
			return true
		}
	}
	return false
}

// Location is the list's timezone, falling back to UTC for a bad name.
func (l List) Location() *time.Location {
	if loc, err := time.LoadLocation(l.Timezone); err == nil {
		return loc
	}
	return time.UTC
}

// Domain is the part of the list address after the "@".
func (l List) Domain() string {
	if i := strings.LastIndexByte(l.Address, '@'); i >= 0 {
		return l.Address[i+1:]
	}
	return ""
}

// NewList returns a list with privacy-first defaults.
// DefaultListName is what a list is called when nobody has named it: a fresh
// installation's first list, until its owner renames it (the admin nudges them
// to).
const DefaultListName = "Parley"

// Slugify turns a name into a slug: the short lowercase form used in a list's
// web addresses ("Larkfield Allotment Society" becomes
// "larkfield-allotment-society"). Anything that is not a letter or digit
// separates words, and a name with none gives "list".
func Slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		} else {
			dash = true
		}
	}
	out := b.String()
	if len(out) > 40 {
		out = strings.TrimRight(out[:40], "-")
	}
	if out == "" {
		return "list"
	}
	return out
}

// NewList makes a list with the privacy-first defaults. An empty name becomes
// DefaultListName, and an empty slug is made from the name, so a list can be
// created with nothing but an address.
func NewList(slug, name, address string) List {
	if strings.TrimSpace(name) == "" {
		name = DefaultListName
	}
	if strings.TrimSpace(slug) == "" {
		slug = Slugify(name)
	}
	return List{
		Slug:                     slug,
		Name:                     name,
		Address:                  address,
		PostPolicy:               PostAnyMember,
		NonMemberPolicy:          NonMemberReject,
		JoinPolicy:               JoinInviteOnly,
		DefaultMode:              ModeDaily,
		DigestHour:               7,
		DigestWeekday:            1,
		Timezone:                 "Europe/London",
		AllowedModes:             []DeliveryMode{ModeAll, ModeDaily, ModeWeekly, ModeWebOnly},
		HeldDays:                 30,
		RemoteImages:             RemoteImagesBlock,
		ArchivePublic:            false,
		MaxAttachmentBytes:       5 << 20,
		MaxInlineBytes:           2 << 20,
		MaxPostsPerSenderPerHour: 10,
		MaxPostsPerListPerHour:   30,
		SubjectTag:               name,
	}
}

type Member struct {
	ID                 int64
	Email, DisplayName string
	ShowAddress        bool
}

// SubStatus is where a membership stands. Active is the delivery switch and
// is true only for StatusActive.
type SubStatus string

const (
	StatusActive          SubStatus = "active"
	StatusPendingApproval SubStatus = "pending_approval"
	StatusUnsubscribed    SubStatus = "unsubscribed"
	// StatusPendingConfirmation is an imported member who has been asked to
	// confirm and has not yet pressed the button. No mail is sent to them.
	StatusPendingConfirmation SubStatus = "pending_confirmation"
)

// JoinMethod records how a membership began (the consent record).
type JoinMethod string

const (
	MethodWebForm    JoinMethod = "web_form"
	MethodAdminAdded JoinMethod = "admin_added"
	MethodImport     JoinMethod = "import"
)

// UnsubReason records who ended a membership.
type UnsubReason string

const (
	ReasonMember   UnsubReason = "member"
	ReasonOneClick UnsubReason = "one_click"
	ReasonAdmin    UnsubReason = "admin"
	ReasonErased   UnsubReason = "erased"
)

type Subscription struct {
	ListID, MemberID int64
	Role             Role
	CanPost          *bool
	Mode             DeliveryMode
	Active           bool
	Status           SubStatus
	// Consent record. ConfirmedAt is zero for members an admin added: nobody
	// confirmed those on the person's behalf.
	RequestedAt, ConfirmedAt, UnsubscribedAt, ApprovedAt time.Time
	Method                                               JoinMethod
	SourceOrigin                                         string
	NoticeVersion                                        int
	UnsubscribeReason                                    UnsubReason
	// Suppressed means delivery to this address has stopped (hard bounce or
	// complaint). The member keeps their membership and their right to post.
	Suppressed bool
	// DigestCursor is the id of the last message included in a digest.
	DigestCursor int64
	// ConsentUnverified marks consent supplied by an importer, not by the person.
	ConsentUnverified bool
}

type Subscriber struct {
	Member Member
	Sub    Subscription
}

// Home is the editable text of the public homepage. An empty field means the
// built-in wording, so the page never shows a blank.
type Home struct {
	Title       string // <title> of the page
	Description string // meta description, for search engines
	Heading     string // the one big line
	Intro       string // a short paragraph under the heading
}
