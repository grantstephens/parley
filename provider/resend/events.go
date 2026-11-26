package resend

import (
	"encoding/json"
	"errors"

	"github.com/grantstephens/parley/listcore"
)

var deliveryKinds = map[string]listcore.DeliveryKind{
	"email.sent":       listcore.EventSent,
	"email.delivered":  listcore.EventDelivered,
	"email.bounced":    listcore.EventBounced,
	"email.complained": listcore.EventComplained,
}

// ParseDelivery maps a verified webhook event to a listcore.DeliveryEvent.
// The bool is false for event types we do not act on; that is not an error.
func ParseDelivery(ev Event) (listcore.DeliveryEvent, bool, error) {
	kind, ok := deliveryKinds[ev.Type]
	if !ok {
		return listcore.DeliveryEvent{}, false, nil
	}
	var data struct {
		EmailID   string   `json:"email_id"`
		MessageID string   `json:"message_id"`
		To        []string `json:"to"`
		Bounce    *struct {
			Type string `json:"type"`
		} `json:"bounce"`
	}
	if err := json.Unmarshal(ev.Data, &data); err != nil || data.EmailID == "" || len(data.To) == 0 {
		return listcore.DeliveryEvent{}, false, errors.New("resend: malformed " + ev.Type + " event")
	}
	d := listcore.DeliveryEvent{Kind: kind, ProviderID: data.EmailID, MessageID: data.MessageID, Recipient: data.To[0]}
	d.Permanent = kind == listcore.EventBounced && data.Bounce != nil && data.Bounce.Type == "Permanent"
	return d, true, nil
}
