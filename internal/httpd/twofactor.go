package httpd

import (
	"errors"
	"html/template"
	"net/http"
	"strconv"

	"github.com/grantstephens/parley/listcore"
)

// Two-step sign-in. After an emailed link the person has a sign-in "waiting"
// (held in memory, tied to a cookie) until they give a code from their
// authenticator app, a recovery code, or touch a security key. Only then is a
// session made. A passkey sign-in skips all of this.

func (s *site) registerTwoStep(mux *http.ServeMux) {
	mux.HandleFunc("GET /signin/2fa", s.secondStepPage)
	mux.HandleFunc("POST /signin/2fa", s.secondStepPost)
	mux.HandleFunc("POST /signin/2fa/key/begin", s.secondStepKeyBegin)
	mux.HandleFunc("POST /signin/2fa/key/finish", s.secondStepKeyFinish)

	mux.HandleFunc("GET /me/2fa", s.signedIn(s.twoStepPage))
	mux.HandleFunc("POST /me/2fa/app/start", s.signedIn(s.twoStepAppStart))
	mux.HandleFunc("POST /me/2fa/app/confirm", s.signedIn(s.twoStepAppConfirm))
	mux.HandleFunc("GET /me/2fa/app/remove/confirm", s.signedIn(s.twoStepAppRemoveConfirm))
	mux.HandleFunc("POST /me/2fa/app/remove", s.signedIn(s.twoStepAppRemove))
	mux.HandleFunc("POST /me/2fa/keys/begin", s.signedInJSON(s.keyAddBegin))
	mux.HandleFunc("POST /me/2fa/keys/finish", s.signedInJSON(s.keyAddFinish))
	mux.HandleFunc("GET /me/2fa/keys/{id}/remove/confirm", s.signedIn(s.keyRemoveConfirm))
	mux.HandleFunc("POST /me/2fa/keys/{id}/remove", s.signedIn(s.keyRemove))
	mux.HandleFunc("GET /me/2fa/recovery/confirm", s.signedIn(s.recoveryConfirm))
	mux.HandleFunc("POST /me/2fa/recovery", s.signedIn(s.recoveryNew))
}

// ---- the second page of signing in ----

func (s *site) secondStepPage(w http.ResponseWriter, r *http.Request) {
	s.renderSecondStep(w, r, http.StatusOK, "")
}

// renderSecondStep shows the second step for the sign-in waiting in this
// browser, or sends the person back to start again.
func (s *site) renderSecondStep(w http.ResponseWriter, r *http.Request, status int, problem string) {
	tf := s.App.TwoFactor
	if tf == nil {
		s.back(w, r, "/signin")
		return
	}
	memberID, ok := tf.Waiting(s.cookie(r, "parley_2fa"))
	if !ok {
		s.r.page(w, http.StatusOK, "signin", Page{Err: "That sign-in has timed out. Ask for a new link.", OwnScript: s.App.Passkeys != nil, Passkeys: s.App.Passkeys != nil})
		return
	}
	st, err := tf.Status(r.Context(), memberID)
	if err != nil {
		s.fail(w, err, "two-step status")
		return
	}
	keys := st.Keys > 0 && tf.KeysAvailable()
	s.r.page(w, status, "signin2fa", Page{Err: problem, KeyStep: keys, CodeStep: true, OwnScript: keys, NoTracking: true})
}

func (s *site) secondStepPost(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		s.expired(w)
		return
	}
	if !s.form(w, r) {
		return
	}
	tf := s.App.TwoFactor
	if tf == nil {
		s.back(w, r, "/signin")
		return
	}
	id, sess, err := tf.VerifyCode(r.Context(), s.cookie(r, "parley_2fa"), r.PostFormValue("code"))
	switch {
	case err == nil:
		s.setCookie(w, "parley_2fa", "", -1)
		s.startedSession(w, r, id, sess)
	case errors.Is(err, listcore.ErrSecondStepLocked):
		s.setCookie(w, "parley_2fa", "", -1)
		s.r.page(w, http.StatusTooManyRequests, "signin", Page{Err: "Too many wrong codes. Ask for a new sign-in link to try again.", OwnScript: s.App.Passkeys != nil, Passkeys: s.App.Passkeys != nil})
	case errors.Is(err, listcore.ErrSecondStepRefused):
		s.renderSecondStep(w, r, http.StatusBadRequest, "That code didn't work. Check the app's current code, or use a recovery code.")
	default:
		s.fail(w, err, "two-step verify")
	}
}

func (s *site) secondStepFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, listcore.ErrSecondStepLocked), errors.Is(err, listcore.ErrPasskeyBusy):
		s.jsonError(w, http.StatusTooManyRequests, "Too many tries. Ask for a new sign-in link.")
	case errors.Is(err, listcore.ErrSecondStepRefused):
		s.jsonError(w, http.StatusUnauthorized, "That didn't work. Try the key again, or use a code.")
	default:
		s.logf("two-step key", "err", err)
		s.jsonError(w, http.StatusInternalServerError, "Something went wrong on our side. Try a code instead.")
	}
}

func (s *site) secondStepKeyBegin(w http.ResponseWriter, r *http.Request) {
	if !s.passkeyRequest(w, r) || s.App.TwoFactor == nil {
		return
	}
	ref, opts, err := s.App.TwoFactor.SecurityKeyChallenge(r.Context(), s.cookie(r, "parley_2fa"))
	if err != nil {
		s.secondStepFail(w, err)
		return
	}
	s.jsonReply(w, http.StatusOK, map[string]any{"ref": ref, "options": opts})
}

func (s *site) secondStepKeyFinish(w http.ResponseWriter, r *http.Request) {
	if !s.passkeyRequest(w, r) || s.App.TwoFactor == nil {
		return
	}
	id, sess, err := s.App.TwoFactor.FinishSecurityKey(r.Context(), s.cookie(r, "parley_2fa"), r.URL.Query().Get("ref"), r.Body)
	if err != nil {
		s.secondStepFail(w, err)
		return
	}
	s.setCookie(w, "parley_2fa", "", -1)
	s.setCookie(w, "parley_session", id, int(listcore.SessionLifetime.Seconds()))
	s.jsonReply(w, http.StatusOK, map[string]string{"next": s.landing(r, sess)})
}

// ---- My account: set it up, take it down ----

type twoStepView struct {
	Status listcore.TwoStep
	Keys   []passkeyRow
	// KeysOn says security keys can be used on this site at all.
	KeysOn bool
}

type appSetupView struct {
	QR     template.HTML
	Secret string
}

type recoveryView struct {
	Heading string
	Codes   []string
}

type actionView struct {
	Heading, Detail, Button, Action, BackURL, BackLabel string
}

func (s *site) twoStepPage(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	s.renderTwoStep(w, r, p, http.StatusOK, "", "")
}

func (s *site) renderTwoStep(w http.ResponseWriter, r *http.Request, p listcore.Principal, status int, notice, problem string) {
	tf := s.App.TwoFactor
	if tf == nil {
		s.notFound(w)
		return
	}
	st, err := tf.Status(r.Context(), p.Member.ID)
	if err != nil {
		s.logf("two-step status", "err", err)
		s.serverError(w)
		return
	}
	v := twoStepView{Status: st, KeysOn: tf.KeysAvailable()}
	if v.KeysOn {
		v.Keys = s.securityKeyRows(r, p.Member.ID)
	}
	pg := s.page(p, listcore.List{}, s.meNav(r.Context(), p, "me"), v)
	pg.OwnScript = v.KeysOn
	pg.Notice, pg.Err = notice, problem
	s.r.app(w, status, "twostep", pg)
}

func (s *site) securityKeyRows(r *http.Request, memberID int64) []passkeyRow {
	ks, err := s.App.Passkeys.List(r.Context(), memberID, listcore.KindSecurityKey)
	if err != nil {
		s.logf("security keys", "err", err)
		return nil
	}
	var out []passkeyRow
	for _, k := range ks {
		row := passkeyRow{ID: k.ID, Name: k.Name, Added: k.CreatedAt.Format("2 Jan 2006"), LastUsed: "not used yet"}
		if !k.LastUsedAt.IsZero() {
			row.LastUsed = "last used " + k.LastUsedAt.Format("2 Jan 2006")
		}
		out = append(out, row)
	}
	return out
}

func (s *site) renderSetup(w http.ResponseWriter, r *http.Request, p listcore.Principal, status int, problem string) {
	secret, uri, err := s.App.TwoFactor.StartApp(r.Context(), p.Member)
	if errors.Is(err, listcore.ErrTwoStepAlreadyOn) {
		s.renderTwoStep(w, r, p, http.StatusBadRequest, "", "The authenticator app is already set up. Remove it first to start again.")
		return
	}
	if err != nil {
		s.logf("two-step start", "err", err)
		s.serverError(w)
		return
	}
	qr, err := qrSVG(uri)
	if err != nil {
		s.logf("two-step qr", "err", err)
		s.serverError(w)
		return
	}
	pg := s.page(p, listcore.List{}, s.meNav(r.Context(), p, "me"), appSetupView{QR: qr, Secret: secret})
	pg.Err = problem
	s.r.app(w, status, "twostep_setup", pg)
}

func (s *site) twoStepAppStart(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	if s.App.TwoFactor == nil {
		s.notFound(w)
		return
	}
	s.renderSetup(w, r, p, http.StatusOK, "")
}

func (s *site) twoStepAppConfirm(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	if s.App.TwoFactor == nil {
		s.notFound(w)
		return
	}
	codes, err := s.App.TwoFactor.ConfirmApp(r.Context(), p.Member, r.PostFormValue("code"))
	switch {
	case err == nil && len(codes) > 0:
		s.showRecovery(w, r, p, "Two-step sign-in is on", codes)
	case err == nil:
		s.renderTwoStep(w, r, p, http.StatusOK, "Authenticator app added.", "")
	case errors.Is(err, listcore.ErrSecondStepRefused):
		s.renderSetup(w, r, p, http.StatusBadRequest, "That code didn't match. Enter the six digits the app shows now.")
	case errors.Is(err, listcore.ErrSecondStepLocked):
		s.renderTwoStep(w, r, p, http.StatusTooManyRequests, "", "Too many wrong codes. Wait a while and try again.")
	case errors.Is(err, listcore.ErrTwoStepAlreadyOn), errors.Is(err, listcore.ErrNotFound):
		s.renderTwoStep(w, r, p, http.StatusBadRequest, "", "Start the setup again from this page.")
	default:
		s.logf("two-step confirm", "err", err)
		s.serverError(w)
	}
}

func (s *site) showRecovery(w http.ResponseWriter, r *http.Request, p listcore.Principal, heading string, codes []string) {
	pg := s.page(p, listcore.List{}, s.meNav(r.Context(), p, "me"), recoveryView{Heading: heading, Codes: codes})
	s.r.app(w, http.StatusOK, "recovery", pg)
}

func (s *site) confirmAction(w http.ResponseWriter, r *http.Request, p listcore.Principal, v actionView) {
	s.r.app(w, http.StatusOK, "confirm_action", s.page(p, listcore.List{}, s.meNav(r.Context(), p, "me"), v))
}

func (s *site) twoStepAppRemoveConfirm(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	s.confirmAction(w, r, p, actionView{
		Heading: "Remove the authenticator app?",
		Detail:  "Signing in will stop asking for its code. If it was your only second step, your recovery codes stop working too, and your emailed link signs you in on its own.",
		Button:  "Yes, remove it", Action: "/me/2fa/app/remove", BackURL: "/me/2fa", BackLabel: "No, keep it",
	})
}

func (s *site) twoStepAppRemove(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	if s.App.TwoFactor == nil {
		s.notFound(w)
		return
	}
	if err := s.App.TwoFactor.RemoveApp(r.Context(), p.Member); err != nil {
		s.logf("two-step remove", "err", err)
		s.serverError(w)
		return
	}
	s.renderTwoStep(w, r, p, http.StatusOK, "Authenticator app removed.", "")
}

func (s *site) keyAddBegin(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	ref, opts, err := s.App.Passkeys.BeginRegistration(r.Context(), p.Member, listcore.KindSecurityKey)
	if err != nil {
		s.passkeyFail(w, err, "security key add begin")
		return
	}
	s.jsonReply(w, http.StatusOK, map[string]any{"ref": ref, "options": opts})
}

func (s *site) keyAddFinish(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	q := r.URL.Query()
	if _, err := s.App.Passkeys.FinishRegistration(r.Context(), p.Member, listcore.KindSecurityKey, q.Get("ref"), q.Get("name"), r.Body); err != nil {
		s.passkeyFail(w, err, "security key add finish")
		return
	}
	s.jsonReply(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *site) keyOf(w http.ResponseWriter, r *http.Request, p listcore.Principal) (passkeyRow, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || s.App.TwoFactor == nil || !s.App.TwoFactor.KeysAvailable() {
		s.notFound(w)
		return passkeyRow{}, false
	}
	for _, row := range s.securityKeyRows(r, p.Member.ID) {
		if row.ID == id {
			return row, true
		}
	}
	s.notFound(w)
	return passkeyRow{}, false
}

func (s *site) keyRemoveConfirm(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	row, ok := s.keyOf(w, r, p)
	if !ok {
		return
	}
	s.confirmAction(w, r, p, actionView{
		Heading: "Remove " + row.Name + "?",
		Detail:  "This security key will stop working as a second step. If it was your only one, signing in stops asking for it.",
		Button:  "Yes, remove it", Action: "/me/2fa/keys/" + strconv.FormatInt(row.ID, 10) + "/remove", BackURL: "/me/2fa", BackLabel: "No, keep it",
	})
}

func (s *site) keyRemove(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	row, ok := s.keyOf(w, r, p)
	if !ok {
		return
	}
	if err := s.App.TwoFactor.RemoveKey(r.Context(), p.Member, row.ID); err != nil {
		s.logf("security key remove", "err", err)
		s.serverError(w)
		return
	}
	s.renderTwoStep(w, r, p, http.StatusOK, "Security key removed.", "")
}

func (s *site) recoveryConfirm(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	s.confirmAction(w, r, p, actionView{
		Heading: "Make new recovery codes?",
		Detail:  "You get a fresh set of ten, shown once. Your old codes stop working the moment you do this, so only carry on if you have lost them or used most of them.",
		Button:  "Yes, make new codes", Action: "/me/2fa/recovery", BackURL: "/me/2fa", BackLabel: "No, keep the old ones",
	})
}

func (s *site) recoveryNew(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	if s.App.TwoFactor == nil {
		s.notFound(w)
		return
	}
	codes, err := s.App.TwoFactor.NewRecoveryCodes(r.Context(), p.Member, true)
	switch {
	case errors.Is(err, listcore.ErrNotFound):
		s.renderTwoStep(w, r, p, http.StatusBadRequest, "", "Turn on a second step first: recovery codes are for when it is out of reach.")
	case err != nil:
		s.logf("recovery codes", "err", err)
		s.serverError(w)
	default:
		s.showRecovery(w, r, p, "Your new recovery codes", codes)
	}
}
