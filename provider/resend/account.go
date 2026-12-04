package resend

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/grantstephens/parley/listcore"
)

var _ listcore.AccountChecker = (*Sender)(nil)

// CheckAccount asks Resend which domains the API key can see. It is one
// read-only call. A key limited to sending is reported as restricted rather
// than refused: it is a valid key, it just cannot be inspected.
func (s *Sender) CheckAccount(ctx context.Context) listcore.AccountStatus {
	var out struct {
		Data []struct {
			Name          string `json:"name"`
			Status        string `json:"status"`
			OpenTracking  *bool  `json:"open_tracking"`
			ClickTracking *bool  `json:"click_tracking"`
			Capabilities  struct {
				Sending   string `json:"sending"`
				Receiving string `json:"receiving"`
			} `json:"capabilities"`
		} `json:"data"`
	}
	err := s.cl.do(ctx, http.MethodGet, "/domains", nil, nil, &out)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) {
			switch {
			case ae.Name == "restricted_api_key" || strings.Contains(strings.ToLower(ae.Message), "restricted"):
				return listcore.AccountStatus{KeyRestricted: true}
			case ae.Status == http.StatusBadRequest || ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden:
				return listcore.AccountStatus{KeyRefused: true, Refusal: ae.Message}
			}
		}
		return listcore.AccountStatus{Err: err.Error()}
	}
	st := listcore.AccountStatus{}
	for _, d := range out.Data {
		st.Domains = append(st.Domains, listcore.DomainInfo{Name: d.Name, Status: d.Status, Sending: d.Capabilities.Sending, Receiving: d.Capabilities.Receiving,
			OpenTracking: d.OpenTracking, ClickTracking: d.ClickTracking})
	}
	return st
}
