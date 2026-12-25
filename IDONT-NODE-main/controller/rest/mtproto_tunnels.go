package rest

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/pasarguard/node/controller/mtproto"
)

type tunnelRequest struct {
	RemoteAddr string `json:"remote_addr"`
	Token      string `json:"token"`
	PubKey     string `json:"pubkey"`
	Service    string `json:"service"`
	LocalAddr  string `json:"local_addr"`
}

func registerTunnelRoutes(r chi.Router, m *mtproto.TunnelManager) {
	const base = "/mtproto/tunnels"
	// Lets the panel know what this Node really supports instead of failing on unknown fields.
	r.Get("/mtproto/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]bool{"tunnels": true, "ad_tag": true}, nil)
	})
	r.Get(base, func(w http.ResponseWriter, _ *http.Request) { reply(w, m.List(), nil) })
	r.Get(base+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		out, err := m.Status(chi.URLParam(r, "id"))
		reply(w, out, err)
	})
	r.Put(base+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		var b tunnelRequest
		if decodeJSON(w, r, &b) {
			out, err := m.Save(chi.URLParam(r, "id"), mtproto.TunnelConfig{
				RemoteAddr: b.RemoteAddr, Token: b.Token, PubKey: b.PubKey, Service: b.Service, LocalAddr: b.LocalAddr})
			reply(w, out, err)
		}
	})
	r.Delete(base+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := m.Delete(chi.URLParam(r, "id")); err != nil {
			writeMTProtoError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
