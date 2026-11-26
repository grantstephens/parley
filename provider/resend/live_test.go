//go:build live

package resend

import (
	"context"
	"fmt"
	"net/mail"
	"os"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
)

//	Run with: set -a; . ./.env; set +a; LIVE_FROM=list@yourdomain \
//	  go test -tags live ./provider/resend -run Live -v
//
// It sends two real messages to Resend's delivered@resend.dev sink, which
// still count against the daily quota.
func TestLiveIdempotentSendAndAttachmentShape(t *testing.T) {
	key, from := os.Getenv("RESEND_API_KEY"), os.Getenv("LIVE_FROM")
	if key == "" || from == "" {
		t.Skip("RESEND_API_KEY and LIVE_FROM are required")
	}
	s := NewSender(Config{APIKey: key})
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	m := listcore.OutboundMessage{
		ID:         fmt.Sprintf("live-%d-1", time.Now().Unix()),
		To:         mail.Address{Address: "delivered@resend.dev"},
		From:       mail.Address{Name: "Parley live test", Address: from},
		ReplyTo:    mail.Address{Address: from},
		Subject:    "parley live smoke test",
		InReplyTo:  "<parent@example.org>",
		References: []string{"<root@example.org>", "<parent@example.org>"},
		Headers:    []listcore.Header{{Name: "List-Id", Value: "Live <live.example.org>"}},
		Text:       "live test", HTML: `<p>live test <img src="cid:logo"></p>`,
		Attachments: []listcore.Attachment{{Filename: "note.txt", ContentType: "text/plain", Data: []byte("hello")}},
		Inline:      []listcore.Attachment{{Filename: "logo.png", ContentType: "image/png", ContentID: "logo", Data: png}},
	}
	first := s.SendBatch(context.Background(), []listcore.OutboundMessage{m})[0]
	if first.Err != nil {
		t.Fatalf("first send: %v (an attachments-shape error would show here)", first.Err)
	}
	second := s.SendBatch(context.Background(), []listcore.OutboundMessage{m})[0]
	if second.Err != nil || second.ProviderID != first.ProviderID {
		t.Fatalf("same Idempotency-Key must return the same id: %+v vs %+v", first, second)
	}
	// message_id is empty until the mail has actually gone out; that is why the
	// outbox records it from the email.sent event, not from the send response.
	var got struct {
		MessageID string `json:"message_id"`
	}
	for i := 0; i < 20 && got.MessageID == ""; i++ {
		time.Sleep(time.Second)
		if err := s.cl.do(context.Background(), "GET", "/emails/"+first.ProviderID, nil, nil, &got); err != nil {
			t.Fatal(err)
		}
	}
	if got.MessageID == "" {
		t.Fatal("the sent email never got a message_id to record")
	}
	t.Logf("provider id %s, provider message-id %s", first.ProviderID, got.MessageID)
}
