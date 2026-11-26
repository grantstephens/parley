// Package fake is an in-memory listcore.Sender that records sends and dedupes
// by send ID, as a real provider is expected to.
package fake

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/grantstephens/parley/listcore"
)

type Sender struct {
	mu     sync.Mutex
	sent   []listcore.OutboundMessage
	byID   map[string]string
	failN  int
	permN  int
	nextPK int
}

var _ listcore.Sender = (*Sender)(nil)

func New() *Sender { return &Sender{byID: map[string]string{}} }

// FailNext makes the next n sends return an error.
func (s *Sender) FailNext(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failN = n
}

// FailNextPermanent makes the next n sends fail with a permanent error.
func (s *Sender) FailNextPermanent(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.permN = n
}

func (s *Sender) Sent() []listcore.OutboundMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]listcore.OutboundMessage(nil), s.sent...)
}

func (s *Sender) Capabilities() listcore.Capabilities {
	return listcore.Capabilities{AuthVerdicts: true}
}

func (s *Sender) SendBatch(_ context.Context, msgs []listcore.OutboundMessage) []listcore.SendResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]listcore.SendResult, 0, len(msgs))
	for _, m := range msgs {
		if pid, ok := s.byID[m.ID]; ok {
			out = append(out, listcore.SendResult{ID: m.ID, ProviderID: pid})
			continue
		}
		if s.permN > 0 {
			s.permN--
			out = append(out, listcore.SendResult{ID: m.ID, Err: errors.New("fake: simulated permanent failure"), Permanent: true})
			continue
		}
		if s.failN > 0 {
			s.failN--
			out = append(out, listcore.SendResult{ID: m.ID, Err: errors.New("fake: simulated send failure")})
			continue
		}
		s.nextPK++
		pid := fmt.Sprintf("fake-%d", s.nextPK)
		s.byID[m.ID] = pid
		s.sent = append(s.sent, m)
		out = append(out, listcore.SendResult{ID: m.ID, ProviderID: pid})
	}
	return out
}
