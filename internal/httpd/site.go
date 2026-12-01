package httpd

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/grantstephens/parley/listcore"
)

const maxFormBytes = 8 << 10

// Site serves the public joining pages.
type Site struct {
	J *listcore.Joiner
	// TrustHeader names the proxy-set header holding the visitor's IP.
	TrustHeader string
	Log         *slog.Logger
	// App, when set, adds sign-in, the member area, the archive and the admin.
	App *App
}

type site struct {
	Site
	r *renderer
}

func NewSite(s Site) (http.Handler, error) {
	r, err := newRenderer()
	if err != nil {
		return nil, err
	}
	h := &site{Site: s, r: r}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /lists/{slug}/subscribe", h.subscribe)
	mux.HandleFunc("GET /lists/{slug}/check-email", h.checkEmail)
	mux.HandleFunc("GET /c/{token}", h.confirmPage)
	mux.HandleFunc("POST /c/{token}", h.confirm)
	mux.HandleFunc("GET /u/{token}", h.unsubPage)
	mux.HandleFunc("POST /u/{token}", h.unsub)
	mux.HandleFunc("GET /m/{token}", h.managePage)
	mux.HandleFunc("POST /m/{token}", h.manage)
	mux.HandleFunc("GET /static/site.css", h.css)
	if h.App != nil {
		h.registerApp(mux)
	}
	return mux, nil
}

func (s *site) logf(msg string, args ...any) {
	if s.Log != nil {
		s.Log.Error(msg, args...)
	}
}

func (s *site) css(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Write(siteCSS)
}

// fail turns an error into a page: one generic page for every bad link, a
// plain 500 for real faults.
func (s *site) fail(w http.ResponseWriter, err error, what string) {
	if errors.Is(err, listcore.ErrInvalidLink) {
		s.r.page(w, http.StatusNotFound, "invalid", Page{})
		return
	}
	s.logf(what, "err", err)
	secure(w.Header())
	http.Error(w, "Something went wrong. Please try again in a minute.", http.StatusInternalServerError)
}

// form reads a small form body, answering 413 itself when it is too big.
func (s *site) form(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		var tooBig *http.MaxBytesError
		secure(w.Header())
		if errors.As(err, &tooBig) {
			http.Error(w, "That request is too large.", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "That request could not be read.", http.StatusBadRequest)
		}
		return false
	}
	return true
}

func (s *site) subscribe(w http.ResponseWriter, r *http.Request) {
	if !s.form(w, r) {
		return
	}
	slug := r.PathValue("slug")
	res := s.J.RequestJoin(r.Context(), listcore.JoinRequest{
		Slug: slug, Email: r.PostFormValue("email"), Name: r.PostFormValue("name"),
		Consent: r.PostFormValue("consent") != "", Honeypot: r.PostFormValue("website"),
		Origin: originOf(r), ClientIP: clientIP(r, s.TrustHeader),
	})
	switch res {
	case listcore.JoinCheckEmail:
		secure(w.Header())
		http.Redirect(w, r, "/lists/"+slug+"/check-email", http.StatusSeeOther)
	case listcore.JoinInvalid:
		msg := "That doesn't look like an email address."
		if r.PostFormValue("consent") == "" {
			msg = "Please tick the box to say you agree."
		}
		s.r.page(w, http.StatusBadRequest, "formerror", Page{Err: msg})
	default:
		s.r.page(w, http.StatusOK, "closed", Page{})
	}
}

func (s *site) checkEmail(w http.ResponseWriter, r *http.Request) {
	s.r.page(w, http.StatusOK, "checkemail", Page{})
}

func paragraphs(notice string) []string {
	notice = strings.ReplaceAll(notice, "\r\n", "\n")
	var out []string
	for _, p := range strings.Split(notice, "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *site) confirmPage(w http.ResponseWriter, r *http.Request) {
	v, err := s.J.ConfirmView(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, err, "confirm view")
		return
	}
	s.r.page(w, http.StatusOK, "confirm", Page{List: v.List, Email: v.Email, Paras: paragraphs(v.List.PrivacyNotice)})
}

func (s *site) confirm(w http.ResponseWriter, r *http.Request) {
	res, l, err := s.J.Confirm(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, err, "confirm")
		return
	}
	state := map[listcore.ConfirmResult]string{
		listcore.ConfirmJoined: "joined", listcore.ConfirmPending: "pending", listcore.ConfirmAlready: "already",
	}[res]
	s.r.page(w, http.StatusOK, "confirmed", Page{List: l, State: state})
}

func (s *site) unsubPage(w http.ResponseWriter, r *http.Request) {
	v, err := s.J.UnsubView(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, err, "unsubscribe view")
		return
	}
	s.r.page(w, http.StatusOK, "unsub", Page{List: v.List, Email: v.Email})
}

// unsub is both the button on the page and the mail client's one-click POST
// (RFC 8058), which sends exactly "List-Unsubscribe=One-Click" and wants no page.
func (s *site) unsub(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFormBytes))
	if err != nil {
		secure(w.Header())
		http.Error(w, "That request is too large.", http.StatusRequestEntityTooLarge)
		return
	}
	oneClick := strings.TrimSpace(string(body)) == "List-Unsubscribe=One-Click"
	reason := listcore.ReasonMember
	if oneClick {
		reason = listcore.ReasonOneClick
	}
	l, err := s.J.Unsubscribe(r.Context(), r.PathValue("token"), reason)
	if errors.Is(err, listcore.ErrLastOwner) {
		if oneClick {
			secure(w.Header())
			http.Error(w, "The only owner can't leave.", http.StatusConflict)
			return
		}
		s.r.page(w, http.StatusConflict, "formerror", Page{Err: "You're the only owner of this list. Make someone else an owner first, then you can unsubscribe."})
		return
	}
	if err != nil {
		s.fail(w, err, "unsubscribe")
		return
	}
	if oneClick {
		secure(w.Header())
		w.WriteHeader(http.StatusOK)
		return
	}
	s.r.page(w, http.StatusOK, "unsubscribed", Page{List: l})
}

func (s *site) manageData(v listcore.ManageView, saved bool) Page {
	unsub := s.J.Signer.Sign(listcore.Claims{Purpose: listcore.PurposeUnsub, ListID: v.List.ID, MemberID: v.Member.ID})
	pg := Page{List: v.List, Email: v.Member.Email, Name: v.Member.DisplayName,
		ShowAddress: v.Member.ShowAddress, Unsub: "/u/" + unsub, Saved: saved, Mode: string(v.Mode)}
	for _, m := range []listcore.DeliveryMode{listcore.ModeAll, listcore.ModeDaily, listcore.ModeWeekly, listcore.ModeWebOnly} {
		if v.List.Allows(m) || m == v.Mode {
			pg.Modes = append(pg.Modes, modeOption{string(m), modeLabel(m)})
		}
	}
	return pg
}

func (s *site) managePage(w http.ResponseWriter, r *http.Request) {
	v, err := s.J.ManageView(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, err, "manage view")
		return
	}
	s.r.page(w, http.StatusOK, "manage", s.manageData(v, false))
}

func (s *site) manage(w http.ResponseWriter, r *http.Request) {
	if !s.form(w, r) {
		return
	}
	tok := r.PathValue("token")
	if err := s.J.SaveProfile(r.Context(), tok, r.PostFormValue("name"), r.PostFormValue("show_address") != ""); err != nil {
		s.fail(w, err, "manage save")
		return
	}
	if mode := r.PostFormValue("mode"); mode != "" {
		if err := s.J.SaveMode(r.Context(), tok, listcore.DeliveryMode(mode)); errors.Is(err, listcore.ErrModeNotAllowed) {
			if v, verr := s.J.ManageView(r.Context(), tok); verr == nil {
				pg := s.manageData(v, false)
				pg.Err = "That choice isn't available on this list."
				s.r.page(w, http.StatusBadRequest, "manage", pg)
				return
			}
		} else if err != nil {
			s.fail(w, err, "manage mode")
			return
		}
	}
	v, err := s.J.ManageView(r.Context(), tok)
	if err != nil {
		s.fail(w, err, "manage view")
		return
	}
	s.r.page(w, http.StatusOK, "manage", s.manageData(v, true))
}
