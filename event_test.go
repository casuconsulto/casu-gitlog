package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestDrawEventPhraseAndStreak(t *testing.T) {
	seam := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("x-casu-signature") == "" {
				w.WriteHeader(401)
				return
			}
			fmt.Fprint(w, `{"emit":true,"phrase":"classic."}`)
		}))
	defer seam.Close()
	t.Setenv("CLOWN_SEAM_SECRET", "sekret")
	t.Setenv("CLOWN_SEAM_URL", seam.URL)
	var posted []string
	discord := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			b := make([]byte, 4096)
			n, _ := r.Body.Read(b)
			posted = append(posted, string(b[:n]))
			fmt.Fprint(w, `{}`)
		}))
	defer discord.Close()
	s := &server{cfg: config{discordBase: discord.URL,
		discordToken: "t"}, http: http.DefaultClient}
	if got := s.drawEventPhrase("excuse", "deploy", "failed", "c1", false); got != "classic." {
		t.Fatalf("phrase = %q", got)
	}
	streak := &pollerStreak{source: "blog-feed"}
	streak.fail(s, fmt.Errorf("boom"))
	streak.fail(s, fmt.Errorf("boom"))
	if len(posted) != 0 {
		t.Fatal("emitted before streak of 3")
	}
	streak.fail(s, fmt.Errorf("boom"))
	if len(posted) != 1 || !strings.Contains(posted[0], "failing") ||
		!strings.Contains(posted[0], "classic.") {
		t.Fatalf("streak post = %v", posted)
	}
	streak.ok(s)
	if len(posted) != 2 || !strings.Contains(posted[1], "recovered") {
		t.Fatalf("recovery post = %v", posted)
	}
	// seam unconfigured: factual line alone, no block
	os.Unsetenv("CLOWN_SEAM_SECRET")
	if got := s.drawEventPhrase("excuse", "x", "y", "c", false); got != "" {
		t.Fatalf("unconfigured phrase = %q", got)
	}
}
