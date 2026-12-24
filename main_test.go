package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func testServer(t *testing.T) (*server, *[]string) {
	t.Helper()
	var posted []string
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Content string `json:"content"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		posted = append(posted, body.Content)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"999"}`)
	}))
	t.Cleanup(discord.Close)
	st, err := openStore(filepath.Join(t.TempDir(), "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	allow := &allowlist{repos: map[string]bool{"ozmos343/blog": true}}
	srv := &server{
		cfg: config{
			webhookSecret: "test-secret", readToken: "read-token",
			discordToken: "bot-token", channelID: "123",
			discordBase: discord.URL,
		},
		allow: allow, store: st, http: discord.Client(),
	}
	return srv, &posted
}

func pushBody(repo string, n int) []byte {
	commits := []map[string]string{}
	for i := 0; i < n; i++ {
		commits = append(commits, map[string]string{
			"id":      fmt.Sprintf("%040d", i+1),
			"message": fmt.Sprintf("commit %d\n\nbody", i+1),
			"url":     "https://github.com/x/y/commit/abc",
		})
	}
	body, _ := json.Marshal(map[string]any{
		"ref": "refs/heads/main", "compare": "https://github.com/x/y/compare/a...b",
		"commits":    commits,
		"repository": map[string]string{"full_name": repo},
	})
	return body
}

func deliver(srv *server, event, delivery string, body []byte, secret string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/gitlog/github", strings.NewReader(string(body)))
	req.Header.Set("X-GitHub-Event", event)
	req.Header.Set("X-GitHub-Delivery", delivery)
	if secret != "" {
		req.Header.Set("X-Hub-Signature-256", sign(secret, body))
	}
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	return rec
}

func TestSignatureAcceptAndPost(t *testing.T) {
	srv, posted := testServer(t)
	rec := deliver(srv, "push", "d1", pushBody("ozmos343/blog", 2), "test-secret")
	if rec.Code != 200 {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
	if len(*posted) != 1 || !strings.Contains((*posted)[0], "**ozmos343/blog**") {
		t.Fatalf("posted %v", *posted)
	}
}

func TestSignatureReject(t *testing.T) {
	srv, posted := testServer(t)
	rec := deliver(srv, "push", "d1", pushBody("ozmos343/blog", 1), "wrong-secret")
	if rec.Code != 401 || len(*posted) != 0 {
		t.Fatalf("code %d posted %v", rec.Code, *posted)
	}
}

func TestAllowlistReject(t *testing.T) {
	srv, posted := testServer(t)
	rec := deliver(srv, "push", "d1", pushBody("ozmos343/not-a-property", 1), "test-secret")
	if rec.Code != 403 || len(*posted) != 0 {
		t.Fatalf("code %d posted %v", rec.Code, *posted)
	}
}

func TestDedupe(t *testing.T) {
	srv, posted := testServer(t)
	body := pushBody("ozmos343/blog", 1)
	if rec := deliver(srv, "push", "same-id", body, "test-secret"); rec.Code != 200 {
		t.Fatalf("first code %d", rec.Code)
	}
	rec := deliver(srv, "push", "same-id", body, "test-secret")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "duplicate") {
		t.Fatalf("second code %d body %s", rec.Code, rec.Body)
	}
	if len(*posted) != 1 {
		t.Fatalf("posted %d times", len(*posted))
	}
}

func TestPingAndFormatCap(t *testing.T) {
	srv, posted := testServer(t)
	if rec := deliver(srv, "ping", "p1", []byte(`{"zen":"hi"}`), "test-secret"); rec.Code != 200 {
		t.Fatalf("ping code %d", rec.Code)
	}
	if len(*posted) != 0 {
		t.Fatalf("ping posted %v", *posted)
	}
	commits := make([]commit, 25)
	for i := range commits {
		commits[i] = commit{ID: fmt.Sprintf("%040d", i+1), Message: fmt.Sprintf("c%d", i+1)}
	}
	out := formatPush("ozmos343/blog", "main", commits, "https://example/compare")
	if !strings.Contains(out, "25 commits") || !strings.Contains(out, "+15 more") {
		t.Fatalf("format cap wrong:\n%s", out)
	}
	if strings.Count(out, "\n`") != maxCommitsListed {
		t.Fatalf("listed %d commits", strings.Count(out, "\n`"))
	}
}

func TestParseRegistry(t *testing.T) {
	body := []byte(`{"projects":[
		{"repo":{"url":"https://github.com/ozmos343/blog"}},
		{"repo":{"url":"https://github.com/ozmos343/player.git"}},
		{"repo":null},{}
	]}`)
	repos, err := parseRegistry(body)
	if err != nil || len(repos) != 2 || !repos["ozmos343/blog"] || !repos["ozmos343/player"] {
		t.Fatalf("repos %v err %v", repos, err)
	}
}

func TestEventsReadGate(t *testing.T) {
	srv, _ := testServer(t)
	req := httptest.NewRequest("GET", "/gitlog/events", nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("unauth code %d", rec.Code)
	}
	req.Header.Set("Authorization", "Bearer read-token")
	rec = httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("auth code %d", rec.Code)
	}
}

func TestForumRoutingCreatesAndReusesPost(t *testing.T) {
	var paths []string
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/threads/active"),
			strings.Contains(r.URL.Path, "/threads/archived/"):
			fmt.Fprint(w, `{"threads":[]}`)
		case r.URL.Path == "/channels/forum1/threads":
			fmt.Fprint(w, `{"id":"thread42"}`)
		default:
			fmt.Fprint(w, `{"id":"msg1"}`)
		}
	}))
	defer discord.Close()
	st, err := openStore(filepath.Join(t.TempDir(), "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &server{
		cfg: config{webhookSecret: "test-secret", discordToken: "bot-token",
			forumID: "forum1", guildID: "guild1",
			threadsPath: filepath.Join(t.TempDir(), "threads.json"),
			discordBase: discord.URL},
		allow: &allowlist{repos: map[string]bool{"ozmos343/blog": true}},
		store: st, http: discord.Client(),
	}
	if rec := deliver(srv, "push", "d1", pushBody("ozmos343/blog", 1), "test-secret"); rec.Code != 200 {
		t.Fatalf("first push status %d", rec.Code)
	}
	if rec := deliver(srv, "push", "d2", pushBody("ozmos343/blog", 1), "test-secret"); rec.Code != 200 {
		t.Fatalf("second push status %d", rec.Code)
	}
	creates, posts := 0, 0
	for _, p := range paths {
		if p == "POST /channels/forum1/threads" {
			creates++
		}
		if p == "POST /channels/thread42/messages" {
			posts++
		}
	}
	if creates != 1 || posts != 2 {
		t.Fatalf("creates=%d posts=%d paths=%v", creates, posts, paths)
	}
}

func TestMiscRoutingAndPrivateReject(t *testing.T) {
	var paths []string
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"msg1"}`)
	}))
	defer discord.Close()
	st, err := openStore(filepath.Join(t.TempDir(), "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &server{
		cfg: config{webhookSecret: "test-secret", discordToken: "bot-token",
			forumID: "forum1", guildID: "guild1", miscChannelID: "miscchan",
			threadsPath: filepath.Join(t.TempDir(), "threads.json"),
			discordBase: discord.URL},
		allow: &allowlist{repos: map[string]bool{"ozmos343/blog": true}},
		misc:  &allowlist{repos: map[string]bool{"ozmos343/specs": true}},
		store: st, http: discord.Client(),
	}
	// misc repo -> flat #git-misc channel, no forum thread touched
	if rec := deliver(srv, "push", "m1", pushBody("ozmos343/specs", 1), "test-secret"); rec.Code != 200 {
		t.Fatalf("misc push status %d body %s", rec.Code, rec.Body)
	}
	if len(paths) != 1 || paths[0] != "POST /channels/miscchan/messages" {
		t.Fatalf("misc paths %v", paths)
	}
	// unlisted (e.g. private) repo -> 403, nothing posted
	if rec := deliver(srv, "push", "m2", pushBody("ozmos343/private-thing", 1), "test-secret"); rec.Code != 403 {
		t.Fatalf("private push status %d", rec.Code)
	}
	if len(paths) != 1 {
		t.Fatalf("private repo posted: %v", paths)
	}
	if srv.routeFor("ozmos343/blog") != "forum" || srv.routeFor("ozmos343/specs") != "misc" || srv.routeFor("ozmos343/nope") != "" {
		t.Fatalf("routeFor wrong")
	}
}

func TestAllowlistRefreshUnionsSeed(t *testing.T) {
	a := &allowlist{repos: map[string]bool{}, seed: map[string]bool{"casuconsulto/retention-pond-page": true}}
	a.set(map[string]bool{"ozmos343/blog": true})
	if !a.has("casuconsulto/retention-pond-page") {
		t.Fatal("seed repo clobbered by refresh set")
	}
	if !a.has("ozmos343/blog") || a.count() != 2 {
		t.Fatalf("refresh repos missing: count=%d", a.count())
	}
}

func TestRollupCoalescesPushes(t *testing.T) {
	srv, posted := testServer(t)
	srv.cfg.rollupSecs = 1
	body1 := pushBody("ozmos343/blog", 1)
	// second push, different commit id
	body2, _ := json.Marshal(map[string]any{
		"ref": "refs/heads/main", "compare": "https://github.com/x/y/compare/b...c",
		"commits":    []map[string]string{{"id": fmt.Sprintf("%040d", 99), "message": "second tweak", "url": "u"}},
		"repository": map[string]string{"full_name": "ozmos343/blog"},
	})
	if rec := deliver(srv, "push", "r1", body1, "test-secret"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "queued") {
		t.Fatalf("first code %d body %s", rec.Code, rec.Body)
	}
	if rec := deliver(srv, "push", "r2", body2, "test-secret"); rec.Code != 200 {
		t.Fatalf("second code %d", rec.Code)
	}
	if len(*posted) != 0 {
		t.Fatalf("posted before window: %v", *posted)
	}
	srv.flushPush("ozmos343/blog|main")
	if len(*posted) != 1 {
		t.Fatalf("posted %d messages, want 1 digest", len(*posted))
	}
	msg := (*posted)[0]
	if !strings.Contains(msg, "2 pushes") || !strings.Contains(msg, "2 commits") || !strings.Contains(msg, "second tweak") {
		t.Fatalf("digest wrong:\n%s", msg)
	}
}
