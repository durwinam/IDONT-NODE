package rest

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/pasarguard/node/controller/mtproto"
)

func TestCreateMTProtoHandlerGeneratesSecretAndReturnsTelegramLink(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "fake-mtg")
	script := "#!/bin/sh\nif [ \"$1\" = \"generate-secret\" ]; then echo ee0123456789abcdef0123456789abcdef; exit 0; fi\nexit 2\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	service := &Service{MTProto: mtproto.NewManager(root, binary)}
	body := `{"name":"test","listen_host":"0.0.0.0","public_host":"proxy.example.com","port":31281,"domain":"example.com","enabled":false}`
	request := httptest.NewRequest("POST", "/mtproto/proxies", strings.NewReader(body))
	recorder := httptest.NewRecorder()
	service.CreateMTProto(recorder, request)
	if recorder.Code != 201 {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		TGURL   string `json:"tg_url"`
		Secret  string `json:"secret"`
		Running bool   `json:"running"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Secret == "" || response.TGURL == "" || response.Running {
		t.Fatalf("unexpected MTProto response: %+v", response)
	}
}

func TestCreateMTProtoHandlerRejectsUnknownFields(t *testing.T) {
	service := &Service{MTProto: mtproto.NewManager(t.TempDir(), "/missing/mtg")}
	request := httptest.NewRequest("POST", "/mtproto/proxies", strings.NewReader(`{"name":"x","unexpected":true}`))
	recorder := httptest.NewRecorder()
	service.CreateMTProto(recorder, request)
	if recorder.Code != 400 {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestUpdateMTProtoHandlerPreservesSecretWhenOmitted(t *testing.T) {
	root := t.TempDir()
	service := &Service{MTProto: mtproto.NewManager(root, "/missing/mtg")}
	created, err := service.MTProto.Create(mtproto.Proxy{
		ID: "mtp-edit", Name: "before", Listen: "127.0.0.1:31282",
		PublicHost: "proxy.example.com", Secret: "ee0123456789abcdef0123456789abcdef",
		Domain: "example.com", Enabled: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("PUT", "/mtproto/proxies/mtp-edit", strings.NewReader(
		`{"name":"after","listen_host":"127.0.0.1","public_host":"proxy.example.net","port":31283,"domain":"example.com","enabled":false}`,
	))
	ctx := chi.NewRouteContext()
	ctx.URLParams.Add("id", "mtp-edit")
	request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, ctx))
	recorder := httptest.NewRecorder()
	service.UpdateMTProto(recorder, request)
	if recorder.Code != 200 {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.ID != created.ID || response.Name != "after" || response.Secret != "ee0123456789abcdef0123456789abcdef" {
		t.Fatalf("unexpected updated response: %+v", response)
	}
}
