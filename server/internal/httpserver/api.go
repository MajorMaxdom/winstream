package httpserver

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"winstream/server/internal/auth"
	"winstream/server/internal/desk"
	"winstream/server/internal/record"
)

const (
	// closeEnded tells the browser not to reconnect on its own: disconnected by someone, or a view-only link has ended.
	closeEnded websocket.StatusCode = 4002

	maxShare = 24 * time.Hour
	// A guest may stay this long after the last regular user has left (the same time a virtual monitor survives).
	guestGrace = 15 * time.Second
)

// routes registers everything behind the "manage" panel. auth.Middleware keeps guests out.
func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /view", s.openShare)
	mux.HandleFunc("GET /api/status", s.apiStatus)
	mux.HandleFunc("GET /api/apps", s.apiApps)
	mux.HandleFunc("POST /api/clients/{id}/disconnect", s.apiDisconnect)
	mux.HandleFunc("POST /api/shares", s.apiShare)
	mux.HandleFunc("DELETE /api/shares/{id}", s.apiUnshare)
	mux.HandleFunc("POST /api/restart", s.apiRestart)
	mux.HandleFunc("POST /api/console", s.apiConsole)
	mux.HandleFunc("POST /api/leave", s.apiLeave)
	mux.HandleFunc("POST /api/signout", s.apiSignOut)
	mux.HandleFunc("POST /api/recording", s.apiRecord)
	mux.HandleFunc("GET /api/recordings/{name}", s.apiRecording)
	mux.HandleFunc("DELETE /api/recordings/{name}", s.apiDeleteRecording)
}

type apiState struct {
	details
	Shares     []auth.Share  `json:"shares"`
	CanShare   bool          `json:"can_share"`   // false without a password: everybody has full access then
	CanRestart bool          `json:"can_restart"` // winstream runs under its supervisor
	Recording  record.State  `json:"recording"`
	Recordings []record.File `json:"recordings"`
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(append(jsonMsg(v), '\n'))
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(v); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return false
	}
	return true
}

func (s *Server) apiStatus(w http.ResponseWriter, _ *http.Request) {
	on, _ := s.Auth.Enabled()
	reply(w, apiState{details: s.details(s.Health()), Shares: s.Auth.Shares.List(time.Now()), CanShare: on,
		CanRestart: s.Restart != nil, Recording: s.Recorder.State(), Recordings: s.Recorder.Files()})
}

// apiApps lists the programs of the start page and the open windows.
func (s *Server) apiApps(w http.ResponseWriter, _ *http.Request) {
	list, open := s.Screens.Programs()
	reply(w, map[string]any{"apps": list, "windows": open})
}

func (s *Server) apiDisconnect(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.viewers.close(func(v *viewer) bool { return v.id == id }, "Disconnected by another user") {
		http.Error(w, "no such connection", http.StatusNotFound)
		return
	}
	s.Log.Info("client disconnected by a user", "id", id, "by", r.RemoteAddr)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) apiShare(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Screen  int `json:"screen"`
		Minutes int `json:"minutes"`
	}
	if !decode(w, r, &req) {
		return
	}
	ttl := time.Duration(req.Minutes) * time.Minute
	if req.Screen < 0 || ttl < time.Minute || ttl > maxShare {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if on, _ := s.Auth.Enabled(); !on {
		http.Error(w, "view-only links need a password, otherwise everybody has full access anyway", http.StatusConflict)
		return
	}
	tok, sh := s.Auth.Shares.Create(req.Screen, ttl, time.Now())
	s.Log.Info("view-only link created", "id", sh.ID, "screen", sh.Screen, "expires", sh.Expires.Format(time.RFC3339), "by", r.RemoteAddr)
	reply(w, map[string]any{"path": "view?t=" + tok, "share": sh})
}

func (s *Server) apiUnshare(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.Auth.Shares.Revoke(id) {
		http.Error(w, "no such link", http.StatusNotFound)
		return
	}
	s.viewers.close(func(v *viewer) bool { return v.share == id }, "This link is no longer valid")
	s.Log.Info("view-only link revoked", "id", id, "by", r.RemoteAddr)
	w.WriteHeader(http.StatusNoContent)
}

// openShare turns the token from the link into a cookie, so it disappears from the address bar.
func (s *Server) openShare(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("t")
	sh, ok := s.Auth.Shares.Find(tok, time.Now())
	w.Header().Set("Cache-Control", "no-store")
	if !ok {
		http.Error(w, "This link is not valid or has expired.", http.StatusGone)
		return
	}
	// Somebody who is signed in would keep full access; the page then shows the normal controls.
	http.SetCookie(w, &http.Cookie{Name: auth.ViewCookie, Value: tok, Path: "/", HttpOnly: true, Secure: true,
		SameSite: http.SameSiteLaxMode, Expires: sh.Expires})
	http.Redirect(w, r, "/?screen="+itoa(sh.Screen), http.StatusSeeOther)
}

func (s *Server) apiRestart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Target string `json:"target"` // winstream | windows
	}
	if !decode(w, r, &req) {
		return
	}
	if s.Restart == nil {
		http.Error(w, "winstream was started by hand, nothing would start it again", http.StatusConflict)
		return
	}
	s.Log.Warn("restart requested", "target", req.Target, "by", r.RemoteAddr)
	if err := s.Restart(req.Target); err != nil {
		s.Log.Error("restart", "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// apiConsole takes the desktop back from RDP.
func (s *Server) apiConsole(w http.ResponseWriter, r *http.Request) {
	s.Log.Warn("desktop brought back to the console", "by", r.RemoteAddr)
	if err := desk.TakeBack(); err != nil {
		s.Log.Error("bring the desktop back", "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Busy reports whether the desktop is being used through winstream.
func (s *Server) Busy() bool {
	mode, _ := s.Screens.Status()
	return mode != "idle" || s.viewers.regular() || s.Recorder.State().Active
}

// apiLeave disconnects everybody and shows the Windows sign-in on the monitors. The next regular user to connect gets
// the desktop back.
func (s *Server) apiLeave(w http.ResponseWriter, r *http.Request) {
	if s.Recorder.State().Active {
		http.Error(w, "a recording is running, stop it first", http.StatusConflict)
		return
	}
	s.Log.Warn("leaving the desktop", "by", r.RemoteAddr)
	w.WriteHeader(http.StatusAccepted)
	go func() {
		s.viewers.close(func(*viewer) bool { return true }, "The desktop is locked")
		for i := 0; i < 50 && !s.viewers.empty(); i++ {
			time.Sleep(50 * time.Millisecond)
		}
		// Virtual monitors cannot be removed cleanly any more once the desktop is gone.
		if err := s.Screens.End(); err != nil {
			s.Log.Warn("leave the desktop", "err", err)
			return
		}
		if err := desk.Leave(); err != nil {
			s.Log.Error("leave the desktop", "err", err)
		}
	}()
}

// apiSignOut signs out this browser, or with "all" every browser including the view-only links.
func (s *Server) apiSignOut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		All bool `json:"all"`
	}
	if !decode(w, r, &req) {
		return
	}
	if on, _ := s.Auth.Enabled(); !on {
		http.Error(w, "there is no password, so nobody is signed in", http.StatusConflict)
		return
	}
	if req.All {
		if err := s.Auth.SignOutAll(); err != nil {
			s.Log.Error("sign out everywhere", "err", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	s.Log.Info("signed out", "all", req.All, "by", r.RemoteAddr)
	s.Auth.SignOut(w)
	w.WriteHeader(http.StatusNoContent)
	own, _ := r.Cookie(auth.CookieName)
	s.viewers.close(func(v *viewer) bool { return req.All || own != nil && v.session == own.Value }, "Signed out")
}

func (s *Server) apiRecord(w http.ResponseWriter, r *http.Request) {
	var req struct {
		On     bool `json:"on"`
		Screen int  `json:"screen"`
		Sound  bool `json:"sound"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !req.On {
		s.Recorder.Stop()
	} else if err := s.Recorder.Start(req.Screen, req.Sound); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	reply(w, s.Recorder.State())
}

// RecordingChanged tells all browsers whether a recording is running.
func (s *Server) RecordingChanged() { s.viewers.broadcast(s.recMsg()) }

func (s *Server) recMsg() []byte {
	st := s.Recorder.State()
	return jsonMsg(map[string]any{"type": "rec", "on": st.Active, "screen": st.Screen - 1})
}

func (s *Server) apiRecording(w http.ResponseWriter, r *http.Request) {
	p, ok := s.Recorder.Path(r.PathValue("name"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+r.PathValue("name")+`"`) // Path allows harmless names only
	http.ServeFile(w, r, p)
}

func (s *Server) apiDeleteRecording(w http.ResponseWriter, r *http.Request) {
	p, ok := s.Recorder.Path(r.PathValue("name"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := s.Recorder.Delete(p); err != nil {
		http.Error(w, "The file is still in use.", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
