// Package listcore holds every rule of the list: authentication alignment,
// posting policy, sanitising, outbound rewrite and the pipeline. It imports no
// database driver, provider package or web framework.
package listcore

import (
	"strings"
	"time"
)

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
}

// Domain is the part of the list address after the "@".
func (l List) Domain() string {
	if i := strings.LastIndexByte(l.Address, '@'); i >= 0 {
		return l.Address[i+1:]
	}
	return ""
}

// NewList returns a list with privacy-first defaults.
func NewList(slug, name, address string) List {
	return List{
		Slug:            slug,
		Name:            name,
		Address:         address,
		PostPolicy:      PostAnyMember,
		NonMemberPolicy: NonMemberReject,
		JoinPolicy:      JoinInviteOnly,
		// The spec's default for new members is a daily digest, but digests are
		// not built until M3 and only ModeAll members are sent posts today. A
		// digest default now would mean a person who joins receives nothing.
		// Switch this back to ModeDaily when M3 delivers digests.
		DefaultMode:              ModeAll,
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
)

// JoinMethod records how a membership began (the consent record).
type JoinMethod string

const (
	MethodWebForm    JoinMethod = "web_form"
	MethodAdminAdded JoinMethod = "admin_added"
)

// UnsubReason records who ended a membership.
type UnsubReason string

const (
	ReasonMember   UnsubReason = "member"
	ReasonOneClick UnsubReason = "one_click"
	ReasonAdmin    UnsubReason = "admin"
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
}

type Subscriber struct {
	Member Member
	Sub    Subscription
}
