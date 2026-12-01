package listcore

import "testing"

func TestNewListIsPrivacyFirst(t *testing.T) {
	l := NewList("council", "Council", "council@lists.example.org")
	if l.RemoteImages != RemoteImagesBlock {
		t.Errorf("RemoteImages = %q", l.RemoteImages)
	}
	if l.ArchivePublic {
		t.Error("ArchivePublic should be false")
	}
	if l.NonMemberPolicy != NonMemberReject {
		t.Errorf("NonMemberPolicy = %q", l.NonMemberPolicy)
	}
	if l.JoinPolicy != JoinInviteOnly {
		t.Errorf("JoinPolicy = %q", l.JoinPolicy)
	}
	if l.PostPolicy != PostAnyMember {
		t.Errorf("PostPolicy = %q", l.PostPolicy)
	}
	if l.DefaultMode != ModeDaily {
		t.Errorf("DefaultMode = %q", l.DefaultMode)
	}
	if l.MaxAttachmentBytes != 5<<20 || l.MaxInlineBytes != 2<<20 {
		t.Errorf("caps = %d, %d", l.MaxAttachmentBytes, l.MaxInlineBytes)
	}
	if l.MaxPostsPerSenderPerHour != 10 || l.MaxPostsPerListPerHour != 30 {
		t.Errorf("rate limits = %d, %d", l.MaxPostsPerSenderPerHour, l.MaxPostsPerListPerHour)
	}
	if got := l.Domain(); got != "lists.example.org" {
		t.Errorf("Domain() = %q", got)
	}
}
