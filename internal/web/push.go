package web

import (
	"encoding/json"
	"net/http"
	"strings"
)

func (s *Server) handlePushVAPIDKey(w http.ResponseWriter, r *http.Request) {
	pub, err := s.push.PublicKey(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"publicKey": pub})
}

func (s *Server) handlePushStatus(w http.ResponseWriter, r *http.Request) {
	ep := strings.TrimSpace(r.URL.Query().Get("endpoint"))
	idBoe := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("idBoe")))
	writeJSON(w, http.StatusOK, map[string]bool{
		"following": s.push.IsFollowing(r.Context(), ep, idBoe),
	})
}

func (s *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Endpoint string `json:"endpoint"`
		P256dh   string `json:"p256dh"`
		Auth     string `json:"auth"`
		IDBOE    string `json:"idBoe"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "json inválido"})
		return
	}
	body.Endpoint = strings.TrimSpace(body.Endpoint)
	body.IDBOE = strings.ToUpper(strings.TrimSpace(body.IDBOE))
	if body.Endpoint == "" || !rxBOEID.MatchString(body.IDBOE) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "endpoint o idBoe inválido"})
		return
	}
	if err := s.push.SubscribeLaw(r.Context(), body.Endpoint, body.P256dh, body.Auth, body.IDBOE); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "following": true})
}

func (s *Server) handlePushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Endpoint string `json:"endpoint"`
		IDBOE    string `json:"idBoe"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "json inválido"})
		return
	}
	body.Endpoint = strings.TrimSpace(body.Endpoint)
	body.IDBOE = strings.ToUpper(strings.TrimSpace(body.IDBOE))
	if body.Endpoint == "" || !rxBOEID.MatchString(body.IDBOE) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "endpoint o idBoe inválido"})
		return
	}
	if err := s.push.UnsubscribeLaw(r.Context(), body.Endpoint, body.IDBOE); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "following": false})
}
