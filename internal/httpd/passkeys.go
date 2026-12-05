package httpd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/grantstephens/parley/listcore"
)

// The passkey endpoints speak JSON to the small script in static/passkeys.js.
// They are as strict as the form posts: same origin only, JSON content type
// (which a cross-site form cannot send), and for a signed-in person the
// session's CSRF token in a header.

const maxPasskeyBody = 64 << 10

func (s *site) passkeysScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(passkeysJS)
}

// jsonReply writes a JSON answer under the base policy.
func (s *site) jsonReply(w http.ResponseWriter, status int, v any) {
	secure(w.Header(), csp)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (s *site) jsonError(w http.ResponseWriter, status int, msg string) {
	s.jsonReply(w, status, map[string]string{"error": msg})
}

// passkeyRequest vets a JSON post and caps its body. It writes the refusal
// itself and returns false.
func (s *site) passkeyRequest(w http.ResponseWriter, r *http.Request) bool {
	if s.App.Passkeys == nil {
		s.notFound(w)
		return false
	}
	if !sameOrigin(r) || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		s.jsonError(w, http.StatusForbidden, "This page has expired. Reload it and try again.")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPasskeyBody)
	return true
}

func (s *site) passkeyFail(w http.ResponseWriter, err error, what string) {
	switch {
	case errors.Is(err, listcore.ErrPasskeyBusy):
		s.jsonError(w, http.StatusTooManyRequests, "Too many attempts. Wait a little and try again.")
	case errors.Is(err, listcore.ErrTooManyPasskeys):
		s.jsonError(w, http.StatusBadRequest, "You already have the most passkeys allowed. Remove one first.")
	case errors.Is(err, listcore.ErrPasskeyExists):
		s.jsonError(w, http.StatusConflict, "This device already has a passkey for your account.")
	case errors.Is(err, listcore.ErrPasskeyRefused):
		s.jsonError(w, http.StatusUnauthorized, "That didn't work. Try again, or use the emailed link.")
	default:
		s.logf(what, "err", err)
		s.jsonError(w, http.StatusInternalServerError, "Something went wrong on our side. Try the emailed link instead.")
	}
}

func (s *site) passkeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	if !s.passkeyRequest(w, r) {
		return
	}
	ref, opts, err := s.App.Passkeys.BeginLogin(clientIP(r, s.TrustHeader))
	if err != nil {
		s.passkeyFail(w, err, "passkey login begin")
		return
	}
	s.jsonReply(w, http.StatusOK, map[string]any{"ref": ref, "options": opts})
}

func (s *site) passkeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	if !s.passkeyRequest(w, r) {
		return
	}
	id, sess, err := s.App.Passkeys.FinishLogin(r.Context(), r.URL.Query().Get("ref"), r.Body)
	if err != nil {
		s.passkeyFail(w, err, "passkey login finish")
		return
	}
	s.setCookie(w, "parley_session", id, int(listcore.SessionLifetime.Seconds()))
	next := "/me"
	if staff, err := s.App.Auth.StaffLists(r.Context(), listcore.Principal{Member: listcore.Member{ID: sess.MemberID}}); err == nil && len(staff) > 0 {
		next = "/admin"
	}
	s.jsonReply(w, http.StatusOK, map[string]string{"next": next})
}

// signedInJSON is signedIn for the script's JSON posts: the same session and
// the same CSRF check, with the token in a header because there is no form.
func (s *site) signedInJSON(next signedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.passkeyRequest(w, r) {
			return
		}
		p, err := s.App.Auth.Principal(r.Context(), s.cookie(r, "parley_session"))
		if errors.Is(err, listcore.ErrNotSignedIn) {
			s.jsonError(w, http.StatusUnauthorized, "You have been signed out. Sign in again.")
			return
		}
		if err != nil {
			s.logf("session", "err", err)
			s.jsonError(w, http.StatusInternalServerError, "Something went wrong on our side.")
			return
		}
		if !p.CSRFOK(r.Header.Get("X-CSRF-Token")) {
			s.jsonError(w, http.StatusForbidden, "This page has expired. Reload it and try again.")
			return
		}
		next(w, r, p)
	}
}

func (s *site) passkeyAddBegin(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	ref, opts, err := s.App.Passkeys.BeginRegistration(r.Context(), p.Member)
	if err != nil {
		s.passkeyFail(w, err, "passkey add begin")
		return
	}
	s.jsonReply(w, http.StatusOK, map[string]any{"ref": ref, "options": opts})
}

func (s *site) passkeyAddFinish(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	q := r.URL.Query()
	if _, err := s.App.Passkeys.FinishRegistration(r.Context(), p.Member, q.Get("ref"), q.Get("name"), r.Body); err != nil {
		s.passkeyFail(w, err, "passkey add finish")
		return
	}
	s.jsonReply(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- the list on My account, and removing one ----

type passkeyRow struct {
	ID              int64
	Name            string
	Added, LastUsed string
}

func (s *site) passkeyRows(ctx context.Context, memberID int64) []passkeyRow {
	ps, err := s.App.Passkeys.List(ctx, memberID)
	if err != nil {
		s.logf("passkeys", "err", err)
		return nil
	}
	var out []passkeyRow
	for _, p := range ps {
		row := passkeyRow{ID: p.ID, Name: p.Name, Added: p.CreatedAt.Format("2 Jan 2006"), LastUsed: "not used yet"}
		if !p.LastUsedAt.IsZero() {
			row.LastUsed = "last used " + p.LastUsedAt.Format("2 Jan 2006")
		}
		out = append(out, row)
	}
	return out
}

func (s *site) passkeyRemoveConfirm(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	if s.App.Passkeys == nil {
		s.notFound(w)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.notFound(w)
		return
	}
	for _, row := range s.passkeyRows(r.Context(), p.Member.ID) {
		if row.ID == id {
			s.r.app(w, http.StatusOK, "passkey_remove", s.page(p, listcore.List{}, s.meNav(r.Context(), p, "me"), row))
			return
		}
	}
	s.notFound(w)
}

func (s *site) passkeyRemove(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	if s.App.Passkeys == nil {
		s.notFound(w)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.notFound(w)
		return
	}
	switch err := s.App.Passkeys.Remove(r.Context(), p.Member.ID, id); {
	case errors.Is(err, listcore.ErrNotFound):
		s.renderMe(w, r, p, http.StatusNotFound, "", "That passkey is already gone.")
	case err != nil:
		s.logf("passkey remove", "err", err)
		s.serverError(w)
	default:
		s.renderMe(w, r, p, http.StatusOK, "Passkey removed.", "")
	}
}
