package listcore

import "context"

type DeliveryKind string

const (
	EventSent       DeliveryKind = "sent"
	EventDelivered  DeliveryKind = "delivered"
	EventBounced    DeliveryKind = "bounced"
	EventComplained DeliveryKind = "complained"
)

// DeliveryEvent is a provider's report about one sent message, normalised.
type DeliveryEvent struct {
	Kind DeliveryKind
	// ProviderID is the id Sender returned; MessageID is the Message-ID the
	// provider actually put on the mail (EventSent).
	ProviderID, MessageID string
	Recipient             string
	Permanent             bool // EventBounced only
}

// HandleDelivery applies one event. It is idempotent: providers retry.
// EventSent for a provider id with no outbox row returns ErrNotFound; the
// event can arrive before CompleteOutbox has recorded the id.
func (p *Pipeline) HandleDelivery(ctx context.Context, ev DeliveryEvent) error {
	switch ev.Kind {
	case EventSent:
		return p.Store.RecordProviderMessageID(ctx, ev.ProviderID, ev.MessageID)
	case EventBounced:
		if ev.Permanent {
			return p.Store.SuppressMember(ctx, ev.Recipient, "hard bounce")
		}
	case EventComplained:
		return p.Store.SuppressMember(ctx, ev.Recipient, "complaint")
	}
	return nil
}
