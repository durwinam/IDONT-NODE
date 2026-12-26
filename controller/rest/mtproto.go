package rest

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/pasarguard/node/controller/mtproto"
)

type mtprotoCreateRequest struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name"`
	ListenHost string `json:"listen_host"`
	PublicHost string `json:"public_host"`
	Port       int    `json:"port"`
	Secret     string `json:"secret,omitempty"`
	Domain     string `json:"domain"`
	Enabled    bool   `json:"enabled"`
}

type mtprotoSecretRequest struct {
	Domain string `json:"domain"`
}
type mtprotoEnabledRequest struct {
	Enabled bool `json:"enabled"`
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		http.Error(w, "invalid JSON request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		http.Error(w, "request must contain one JSON object", http.StatusBadRequest)
		return false
	}
	return true
}

func writeMTProtoError(w http.ResponseWriter, err error) {
	var execErr *exec.Error
	switch {
	case errors.Is(err, os.ErrNotExist):
		http.Error(w, "MTProto proxy not found", http.StatusNotFound)
	case errors.As(err, &execErr):
		http.Error(w, "a required executable (mtg or rathole) is unavailable on this Node", http.StatusServiceUnavailable)
	case strings.Contains(err.Error(), "cannot bind"):
		http.Error(w, err.Error(), http.StatusConflict)
	case strings.Contains(err.Error(), "already exists"):
		http.Error(w, err.Error(), http.StatusConflict)
	case strings.Contains(err.Error(), "invalid") || strings.Contains(err.Error(), "required"):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Service) ListMTProto(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.MTProto.List())
}

func (s *Service) GenerateMTProtoSecret(w http.ResponseWriter, r *http.Request) {
	var body mtprotoSecretRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	secret, err := s.MTProto.GenerateSecret(body.Domain)
	if err != nil {
		writeMTProtoError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"secret": secret})
}

func (s *Service) CreateMTProto(w http.ResponseWriter, r *http.Request) {
	var body mtprotoCreateRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Port < 1 || body.Port > 65535 {
		http.Error(w, "port must be between 1 and 65535", http.StatusBadRequest)
		return
	}
	if body.ListenHost == "" {
		body.ListenHost = "0.0.0.0"
	}
	secret := strings.TrimSpace(body.Secret)
	if secret == "" {
		var err error
		secret, err = s.MTProto.GenerateSecret(body.Domain)
		if err != nil {
			writeMTProtoError(w, err)
			return
		}
	}
	item, err := s.MTProto.Create(mtproto.Proxy{ID: body.ID, Name: body.Name, Listen: netJoinHostPort(body.ListenHost, body.Port), PublicHost: body.PublicHost, Secret: secret, Domain: body.Domain, Enabled: body.Enabled})
	if err != nil {
		writeMTProtoError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(item)
}

// UpdateMTProto edits an existing proxy without changing its stable identifier.
func (s *Service) UpdateMTProto(w http.ResponseWriter, r *http.Request) {
	var body mtprotoCreateRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Port < 1 || body.Port > 65535 {
		http.Error(w, "port must be between 1 and 65535", http.StatusBadRequest)
		return
	}
	if body.ListenHost == "" {
		body.ListenHost = "0.0.0.0"
	}
	secret := strings.TrimSpace(body.Secret) // Empty means preserve the current secret.
	item, err := s.MTProto.Update(chi.URLParam(r, "id"), mtproto.Proxy{
		Name: body.Name, Listen: netJoinHostPort(body.ListenHost, body.Port),
		PublicHost: body.PublicHost, Secret: secret, Domain: body.Domain, Enabled: body.Enabled,
	})
	if err != nil {
		writeMTProtoError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(item)
}

func (s *Service) SetMTProtoEnabled(w http.ResponseWriter, r *http.Request) {
	var body mtprotoEnabledRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	item, err := s.MTProto.SetEnabled(chi.URLParam(r, "id"), body.Enabled)
	if err != nil {
		writeMTProtoError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(item)
}

func (s *Service) DeleteMTProto(w http.ResponseWriter, r *http.Request) {
	if err := s.MTProto.Delete(chi.URLParam(r, "id")); err != nil {
		writeMTProtoError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func netJoinHostPort(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func (s *Service) TestMTProto(w http.ResponseWriter, r *http.Request) {
	output, err := s.MTProto.Test(chi.URLParam(r, "id"))
	if err != nil {
		writeMTProtoError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "output": output})
}
