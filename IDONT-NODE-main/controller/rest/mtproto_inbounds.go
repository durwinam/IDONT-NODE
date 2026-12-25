package rest

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/pasarguard/node/controller/mtproto"
)

type inboundRequest struct {
	Name       string `json:"name"`
	ListenHost string `json:"listen_host"`
	PublicHost string `json:"public_host"`
	Port       int    `json:"port"`
	Domain     string `json:"domain"`
	Enabled    bool   `json:"enabled"`
	AdTag      *string `json:"ad_tag"`
}

type inboundClientRequest struct {
	Name       string `json:"name"`
	Secret     string `json:"secret"`
	Enabled    bool   `json:"enabled"`
	Quota      string `json:"quota"`
	QuotaReset string `json:"quota_reset"`
	Expires    string `json:"expires"`
}

func reply(w http.ResponseWriter, value any, err error) {
	if err != nil {
		writeMTProtoError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

// updateStatus reports the outcome written by update.sh.
func updateStatus(w http.ResponseWriter, _ *http.Request) {
	data, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "update-status.json"))
	if err != nil || !json.Valid(data) {
		data = []byte(`{"state":"unknown"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func registerInboundRoutes(r chi.Router, m *mtproto.InboundManager) {
	const base = "/mtproto/inbounds"
	save := func(w http.ResponseWriter, r *http.Request) {
		var b inboundRequest
		if decodeJSON(w, r, &b) {
			in := mtproto.Inbound{Name: b.Name, ListenHost: b.ListenHost, PublicHost: b.PublicHost, Port: b.Port, Domain: b.Domain, Enabled: b.Enabled}
			if b.AdTag == nil {
				in.KeepAdTag = true
			} else if in.AdTag = *b.AdTag; strings.TrimSpace(in.AdTag) != "" {
				if err := m.EnsureTelemt(); err != nil { // fail early: nothing is saved when telemt cannot be installed
					reply(w, mtproto.Inbound{}, err)
					return
				}
			}
			out, err := m.Save(chi.URLParam(r, "id"), in)
			reply(w, out, err)
		}
	}
	saveClient := func(w http.ResponseWriter, r *http.Request) {
		var b inboundClientRequest
		if decodeJSON(w, r, &b) {
			out, err := m.SaveClient(chi.URLParam(r, "id"), chi.URLParam(r, "cid"), mtproto.Client{Name: b.Name, Secret: b.Secret, Enabled: b.Enabled, Quota: b.Quota, QuotaReset: b.QuotaReset, Expires: b.Expires})
			reply(w, out, err)
		}
	}
	r.Get(base, func(w http.ResponseWriter, _ *http.Request) { reply(w, m.List(), nil) })
	r.Post(base, save)
	r.Get(base+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		out, err := m.Get(chi.URLParam(r, "id"))
		reply(w, out, err)
	})
	r.Put(base+"/{id}", save)
	r.Delete(base+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := m.Delete(chi.URLParam(r, "id")); err != nil {
			writeMTProtoError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	r.Post(base+"/{id}/clients", saveClient)
	r.Put(base+"/{id}/clients/{cid}", saveClient)
	r.Delete(base+"/{id}/clients/{cid}", func(w http.ResponseWriter, r *http.Request) {
		out, err := m.DeleteClient(chi.URLParam(r, "id"), chi.URLParam(r, "cid"))
		reply(w, out, err)
	})
	r.Put(base+"/{id}/clients/{cid}/enabled", func(w http.ResponseWriter, r *http.Request) {
		var b mtprotoEnabledRequest
		if decodeJSON(w, r, &b) {
			out, err := m.SetClientEnabled(chi.URLParam(r, "id"), chi.URLParam(r, "cid"), b.Enabled)
			reply(w, out, err)
		}
	})
	r.Post(base+"/{id}/clients/{cid}/reset-quota", func(w http.ResponseWriter, r *http.Request) {
		out, err := m.ResetQuota(chi.URLParam(r, "id"), chi.URLParam(r, "cid"))
		reply(w, out, err)
	})
	r.Get(base+"/{id}/stats", func(w http.ResponseWriter, r *http.Request) {
		total, users, err := m.Stats(chi.URLParam(r, "id"))
		reply(w, map[string]any{"total_connections": total, "users": users}, err)
	})
	r.Post(base+"/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		out, err := m.Test(chi.URLParam(r, "id"))
		reply(w, map[string]any{"success": true, "output": out}, err)
	})
}
