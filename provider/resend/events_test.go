package resend

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/grantstephens/parley/listcore"
)

func webhookFixture(t *testing.T, name string) Event {
	t.Helper()
	b, err := os.ReadFile("../../testdata/resend/webhooks/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		t.Fatal(err)
	}
	return Event{Type: env.Type, Data: env.Data}
}

func parse(t *testing.T, ev Event) listcore.DeliveryEvent {
	t.Helper()
	d, ok, err := ParseDelivery(ev)
	if err != nil || !ok {
		t.Fatalf("ParseDelivery = %+v, %v, %v", d, ok, err)
	}
	return d
}

func TestParseSent(t *testing.T) {
	d := parse(t, webhookFixture(t, "email-sent-r-t1-custom-headers"))
	if d.Kind != listcore.EventSent || d.ProviderID != "01a21779-30bf-7e40-98de-aa03688dd62d" ||
		d.MessageID != "<010201a217793230-30de9476-08c0-4791-929a-9ea12c2dc337-000000@eu-west-1.amazonses.com>" ||
		d.Recipient != "member1@example.org" {
		t.Fatalf("%+v", d)
	}
}

func TestParseDelivered(t *testing.T) {
	d := parse(t, webhookFixture(t, "email-delivered-r-t1-custom-headers"))
	if d.Kind != listcore.EventDelivered || d.ProviderID == "" {
		t.Fatalf("%+v", d)
	}
}

func TestParsePermanentBounce(t *testing.T) {
	d := parse(t, webhookFixture(t, "email-bounced-r-t7-bounce"))
	if d.Kind != listcore.EventBounced || !d.Permanent || d.Recipient != "bounced@resend.dev" ||
		d.ProviderID != "01a21779-3374-7d2b-9d09-492048223a28" {
		t.Fatalf("%+v", d)
	}
}

func TestParseTransientBounceIsNotPermanent(t *testing.T) {
	ev := webhookFixture(t, "email-bounced-r-t7-bounce")
	ev.Data = json.RawMessage(strings.Replace(string(ev.Data), `"type": "Permanent"`, `"type": "Transient"`, 1))
	if !strings.Contains(string(ev.Data), "Transient") {
		t.Fatal("fixture edit did not apply")
	}
	if d := parse(t, ev); d.Kind != listcore.EventBounced || d.Permanent {
		t.Fatalf("%+v", d)
	}
}

func TestParseComplained(t *testing.T) {
	ev := webhookFixture(t, "email-bounced-r-t7-bounce")
	ev.Type = "email.complained"
	if d := parse(t, ev); d.Kind != listcore.EventComplained || d.Recipient != "bounced@resend.dev" {
		t.Fatalf("%+v", d)
	}
}

func TestParseIgnoresUnknownTypes(t *testing.T) {
	for _, typ := range []string{"email.opened", "email.clicked", "email.delivery_delayed", "email.received", "contact.created", "domain.updated", "something.new"} {
		if _, ok, err := ParseDelivery(Event{Type: typ, Data: json.RawMessage(`{}`)}); ok || err != nil {
			t.Errorf("%s: ok=%v err=%v", typ, ok, err)
		}
	}
}

func TestParseMalformedDataIsError(t *testing.T) {
	for _, data := range []string{`not json`, `{}`, `{"email_id":"x","to":[]}`} {
		if _, _, err := ParseDelivery(Event{Type: "email.sent", Data: json.RawMessage(data)}); err == nil {
			t.Errorf("data %s accepted", data)
		}
	}
}
