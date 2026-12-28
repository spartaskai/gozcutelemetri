package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
	"github.com/spartaskai/gozcutelemetri/internal/core/services"
)

const (
	sessionCookie = "gozcutelemetri_session"
	maxSignInBody = 4 << 10
	indexFile     = "index.html"
	// contentPolicy allows nothing from elsewhere and no inline scripts: a part of what the panel
	// shows was written by the clients of the monitored servers.
	contentPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; " +
		"connect-src 'self'; font-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
)

// PanelAccess signs people in and out.
type PanelAccess interface {
	SignIn(ctx context.Context, password string) (token string, err error)
	SignedIn(ctx context.Context, token string) (bool, error)
	SignOut(ctx context.Context, token string) error
}

// PanelReports answers the questions of the panel.
type PanelReports interface {
	Overview(ctx context.Context) ([]services.ServerStatus, error)
	RefusedAlerts(ctx context.Context) (ports.RefusedAlerts, error)
	History(ctx context.Context, agentID int64, rangeName, source string) (*services.History, error)
	Errors(ctx context.Context, agentID int64, rangeName string, f ports.ErrorFilter) (*services.Errors, error)
}

// errorClasses are the values of the parameter "class".
var errorClasses = map[string]domain.StatusClass{"": 0, "4": domain.ClassClientError, "5": domain.ClassServerError}

// Panel is the handler for people.
type Panel struct {
	access  PanelAccess
	reports PanelReports
	files   fs.FS
	options PanelOptions
	limiter *limiter
	log     *slog.Logger
}

// PanelOptions say how browsers reach the panel.
type PanelOptions struct {
	// SecureCookie marks the session cookie for HTTPS only.
	SecureCookie bool
	// BehindProxy takes the client address from the last entry of X-Forwarded-For, which the proxy
	// in front of the panel wrote. Without a proxy the header is the client's own claim.
	BehindProxy bool
}

// NewPanel serves the API and the built web files.
func NewPanel(access PanelAccess, reports PanelReports, files fs.FS, options PanelOptions, log *slog.Logger) http.Handler {
	h := &Panel{access: access, reports: reports, files: files, options: options, limiter: newLimiter(), log: log}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/session", h.signIn)
	mux.HandleFunc("GET /api/session", h.signedIn(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	mux.HandleFunc("DELETE /api/session", h.signedIn(h.signOut))
	mux.HandleFunc("GET /api/servers", h.signedIn(h.servers))
	mux.HandleFunc("GET /api/servers/{id}/metrics", h.signedIn(h.metrics))
	mux.HandleFunc("GET /api/servers/{id}/errors", h.signedIn(h.errors))
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, _ *http.Request) { writeError(w, http.StatusNotFound, "not_found") })
	mux.HandleFunc("GET /", h.page)
	return headers(http.NewCrossOriginProtection().Handler(mux))
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", contentPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (h *Panel) signIn(w http.ResponseWriter, r *http.Request) {
	client := clientAddress(r, h.options.BehindProxy)
	if !h.limiter.allow(client) {
		writeError(w, http.StatusTooManyRequests, "too_many_attempts")
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSignInBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	token, err := h.access.SignIn(r.Context(), body.Password)
	if errors.Is(err, domain.ErrUnauthorized) {
		h.limiter.failed(client)
		h.log.Warn("panel sign-in failed", "client", client)
		writeError(w, http.StatusUnauthorized, "wrong_password")
		return
	}
	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusConflict, "no_password_set")
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.setCookie(w, token, int(services.SessionLength.Seconds()))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Panel) setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: h.options.SecureCookie, SameSite: http.SameSiteStrictMode,
	})
}

func sessionToken(r *http.Request) string {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (h *Panel) signedIn(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ok, err := h.access.SignedIn(r.Context(), sessionToken(r))
		if err != nil {
			h.fail(w, r, err)
			return
		}
		if !ok {
			writeError(w, http.StatusUnauthorized, "signed_out")
			return
		}
		next(w, r)
	}
}

func (h *Panel) signOut(w http.ResponseWriter, r *http.Request) {
	if err := h.access.SignOut(r.Context(), sessionToken(r)); err != nil {
		h.fail(w, r, err)
		return
	}
	h.setCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Panel) servers(w http.ResponseWriter, r *http.Request) {
	servers, err := h.reports.Overview(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	refused, err := h.reports.RefusedAlerts(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writeJSON(w, serverList(servers, refused, time.Now().UTC()))
}

func (h *Panel) metrics(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found")
		return
	}
	history, err := h.reports.History(r.Context(), id, r.URL.Query().Get("range"), r.URL.Query().Get("source"))
	if err != nil {
		h.refuse(w, r, err)
		return
	}
	h.writeJSON(w, historyView(history))
}

func (h *Panel) errors(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found")
		return
	}
	q := r.URL.Query()
	class, ok := errorClasses[q.Get("class")]
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	found, err := h.reports.Errors(r.Context(), id, q.Get("range"), ports.ErrorFilter{Source: q.Get("source"), Class: class,
		Client: q.Get("client"), URL: ports.URL{Method: q.Get("method"), Host: q.Get("host"), Path: q.Get("path")}})
	if err != nil {
		h.refuse(w, r, err)
		return
	}
	h.writeJSON(w, errorsView(found))
}

// refuse answers a question that could not be answered.
func (h *Panel) refuse(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, domain.ErrInvalid) {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	h.fail(w, r, err)
}

// page serves the built files. Every other path is a page of the single-page app.
func (h *Panel) page(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	if info, err := fs.Stat(h.files, name); err == nil && !info.IsDir() && name != indexFile {
		if strings.HasPrefix(name, "assets/") { // these names contain a hash of the content
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.ServeFileFS(w, r, h.files, name)
		return
	}
	index, err := fs.ReadFile(h.files, indexFile)
	if err != nil {
		http.Error(w, "This build does not contain the panel. Run \"npm ci\" and \"npm run build\" in web/, then build again.",
			http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, err := w.Write(index); err != nil {
		h.log.Debug("page not sent", "error", err)
	}
}

func (h *Panel) writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		h.log.Debug("answer not sent", "error", err)
	}
}

// writeError sends a code; the panel holds the text for it.
func writeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// Codes are constants without characters that JSON would escape.
	if _, err := w.Write([]byte(`{"code":"` + code + `"}`)); err != nil {
		slog.Debug("answer not sent", "error", err)
	}
}

func (h *Panel) fail(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return // the browser is gone
	}
	h.log.Error("panel request failed", "path", r.URL.Path, "error", err)
	writeError(w, http.StatusInternalServerError, "internal")
}
