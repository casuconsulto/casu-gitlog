package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func signControl(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func controlReq(s *server, method, body, secret string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/control", strings.NewReader(body))
	if secret != "" {
		req.Header.Set("X-Control-Signature", signControl(secret, []byte(body)))
	}
	rec := httptest.NewRecorder()
	s.handleControl(rec, req)
	return rec
}

func TestControlEndpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control-state.json")
	s := &server{cfg: config{controlSecret: "s3cret"}, control: openControlStore(path)}

	if rec := controlReq(s, "GET", "", ""); rec.Code != 401 {
		t.Fatalf("unsigned GET = %d, want 401", rec.Code)
	}
	if rec := controlReq(s, "GET", "", "wrong"); rec.Code != 401 {
		t.Fatalf("bad-sig GET = %d, want 401", rec.Code)
	}
	rec := controlReq(s, "GET", "", "s3cret")
	if rec.Code != 200 {
		t.Fatalf("signed GET = %d", rec.Code)
	}
	var st controlState
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || !st.HailEnabled || !st.BlogEnabled || !st.GitlogEnabled {
		t.Fatalf("defaults wrong: %+v err=%v", st, err)
	}
	rec = controlReq(s, "POST", `{"hail_enabled":false,"hail_template":"yo {user} seems sus"}`, "s3cret")
	if rec.Code != 200 {
		t.Fatalf("POST = %d body=%s", rec.Code, rec.Body)
	}
	st = s.control.get()
	if st.HailEnabled || st.HailTemplate != "yo {user} seems sus" || !st.BlogEnabled {
		t.Fatalf("patch not applied selectively: %+v", st)
	}
	// persisted across reopen
	st2 := openControlStore(path).get()
	if st2.HailEnabled || st2.HailTemplate != st.HailTemplate {
		t.Fatalf("state not persisted: %+v", st2)
	}
	if rec := controlReq(s, "POST", `{"hail_template":"no placeholder"}`, "s3cret"); rec.Code != 400 {
		t.Fatalf("template without {user} = %d, want 400", rec.Code)
	}
	// unconfigured secret fails closed
	s2 := &server{control: openControlStore("")}
	if rec := controlReq(s2, "GET", "", "anything"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured = %d, want 503", rec.Code)
	}
}

func TestHailTemplateRendering(t *testing.T) {
	var m discordMessage
	m.Author.ID = "123"
	if got := formatJoinHailTemplate(m, "hail {user}. seems sus."); got != "hail <@123>. seems sus." {
		t.Fatalf("template render = %q", got)
	}
	if got := formatJoinHail(m); !strings.Contains(got, "seems sus") || !strings.Contains(got, "<@123>") {
		t.Fatalf("default hail = %q", got)
	}
}
