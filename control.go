package main

// control channel for the discord control surface (CONTROL-SPEC.md in
// casu-discord-admin, phase 1): casu-discord-admin owns the keyword
// verbs; the hail/blog/gitlog flags live here because the pollers and
// receiver live here. loopback-only hmac endpoint, shared secret
// CONTROL_HMAC_SECRET (mode-600 env both ends). smaller than a polled
// config: effect is immediate, state persists in control-state.json.

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
)

type controlState struct {
	HailEnabled   bool   `json:"hail_enabled"`
	HailTemplate  string `json:"hail_template"`
	BlogEnabled   bool   `json:"blog_enabled"`
	GitlogEnabled bool   `json:"gitlog_enabled"`
}

func defaultControlState() controlState {
	return controlState{
		HailEnabled:   true,
		HailTemplate:  defaultHailTemplate,
		BlogEnabled:   true,
		GitlogEnabled: true,
	}
}

type controlStore struct {
	mu    sync.Mutex
	path  string
	state controlState
}

func openControlStore(path string) *controlStore {
	cs := &controlStore{path: path, state: defaultControlState()}
	if path != "" {
		if b, err := os.ReadFile(path); err == nil {
			var st controlState
			if json.Unmarshal(b, &st) == nil {
				if st.HailTemplate == "" {
					st.HailTemplate = defaultHailTemplate
				}
				cs.state = st
			}
		}
	}
	return cs
}

func (cs *controlStore) get() controlState {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.state
}

func (cs *controlStore) update(fn func(*controlState)) controlState {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	fn(&cs.state)
	if cs.path != "" {
		b, _ := json.MarshalIndent(cs.state, "", "  ")
		tmp := cs.path + ".tmp"
		if os.WriteFile(tmp, b, 0600) == nil {
			_ = os.Rename(tmp, cs.path)
		}
	}
	return cs.state
}

// handleControl: GET returns state, POST applies a partial update
// {hail_enabled?, hail_template?, blog_enabled?, gitlog_enabled?}.
// hmac sha256 over the raw body (empty body for GET), header
// x-control-signature: sha256=<hex>. no secret configured = 503, so a
// missing env fails closed rather than open.
func (s *server) handleControl(w http.ResponseWriter, r *http.Request) {
	if s.cfg.controlSecret == "" {
		writeJSON(w, 503, map[string]string{"error": "control channel not configured"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "unreadable body"})
		return
	}
	if !verifySignature(s.cfg.controlSecret, body, r.Header.Get("X-Control-Signature")) {
		writeJSON(w, 401, map[string]string{"error": "bad signature"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, s.control.get())
	case http.MethodPost:
		var patch struct {
			HailEnabled   *bool   `json:"hail_enabled"`
			HailTemplate  *string `json:"hail_template"`
			BlogEnabled   *bool   `json:"blog_enabled"`
			GitlogEnabled *bool   `json:"gitlog_enabled"`
		}
		if err := json.Unmarshal(body, &patch); err != nil {
			writeJSON(w, 400, map[string]string{"error": "bad payload"})
			return
		}
		if patch.HailTemplate != nil {
			t := strings.TrimSpace(*patch.HailTemplate)
			if !strings.Contains(t, "{user}") || len([]rune(t)) > 500 {
				writeJSON(w, 400, map[string]string{"error": "hail template must contain {user} and be <=500 chars"})
				return
			}
			*patch.HailTemplate = t
		}
		st := s.control.update(func(st *controlState) {
			if patch.HailEnabled != nil {
				st.HailEnabled = *patch.HailEnabled
			}
			if patch.HailTemplate != nil {
				st.HailTemplate = *patch.HailTemplate
			}
			if patch.BlogEnabled != nil {
				st.BlogEnabled = *patch.BlogEnabled
			}
			if patch.GitlogEnabled != nil {
				st.GitlogEnabled = *patch.GitlogEnabled
			}
		})
		writeJSON(w, 200, st)
	default:
		writeJSON(w, 405, map[string]string{"error": "get or post only"})
	}
}

// controlState is nil-safe for tests constructing server directly.
func (s *server) controlState() controlState {
	if s.control == nil {
		return defaultControlState()
	}
	return s.control.get()
}
