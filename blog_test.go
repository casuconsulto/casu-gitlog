package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormatBlogPost(t *testing.T) {
	p := blogPost{
		Slug: "uncontrolled-space", Title: "(un)controlled space",
		Date: "2026-12-14", Author: "oz+tacitus", Kind: "topic",
		Body: "*glitch art, aberrant results*\n\n## 1. the concession\n\ni should probably start with the [concession](https://example.com), because otherwise this is just me trying to win an argument.",
	}
	got := formatBlogPost(p)
	for _, want := range []string{
		"**[(un)controlled space](https://blog.casuconsulto.click/posts/uncontrolled-space/)**",
		"*glitch art, aberrant results*",
		"2026-12-14 · by oz+tacitus",
		"1. the concession i should probably start with the concession,",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "tacitus\n") && strings.HasSuffix(got, "-- tacitus") {
		t.Errorf("signature tag present:\n%s", got)
	}
	daily := formatBlogPost(blogPost{Slug: "d", Title: "daily", Date: "2026-12-14",
		Author: "tacitus", Kind: "daily", Body: "stuff happened."})
	if !strings.Contains(daily, "by tacitus · daily") {
		t.Errorf("daily meta wrong:\n%s", daily)
	}
}

func blogTestServer(t *testing.T, posts []blogPost, discordStatus int) (*server, *[]string) {
	t.Helper()
	var posted []string
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Content string `json:"content"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if discordStatus == 200 {
			posted = append(posted, body.Content)
		}
		w.WriteHeader(discordStatus)
		fmt.Fprint(w, `{"id":"999"}`)
	}))
	t.Cleanup(discord.Close)
	blog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"posts": posts})
	}))
	t.Cleanup(blog.Close)
	srv := &server{
		cfg: config{
			discordToken: "bot-token", discordBase: discord.URL,
			blogChannelID: "456", blogPostsURL: blog.URL,
			blogStatePath: filepath.Join(t.TempDir(), "announced.json"),
		},
		http: discord.Client(),
	}
	return srv, &posted
}

func TestBlogPollBackfillOldestFirstAndDedupe(t *testing.T) {
	posts := []blogPost{ // newest first, as the api serves
		{Slug: "newer", Title: "newer", Date: "2026-12-14", Author: "oz",
			Body: "second", PublishedAt: "2026-12-14T10:00:00Z"},
		{Slug: "older", Title: "older", Date: "2026-12-13", Author: "tacitus",
			Kind: "daily", Body: "first", PublishedAt: "2026-12-13T10:00:00Z"},
	}
	srv, posted := blogTestServer(t, posts, 200)
	n, err := srv.pollBlogOnce()
	if err != nil || n != 2 {
		t.Fatalf("first poll n=%d err=%v", n, err)
	}
	if !strings.Contains((*posted)[0], "[older]") || !strings.Contains((*posted)[1], "[newer]") {
		t.Fatalf("not oldest first: %v", *posted)
	}
	// second poll: nothing new, edits/republish of same slugs don't repost
	n, err = srv.pollBlogOnce()
	if err != nil || n != 0 || len(*posted) != 2 {
		t.Fatalf("second poll n=%d err=%v posted=%d", n, err, len(*posted))
	}
}

func TestBlogPollFailureDoesNotMarkAnnounced(t *testing.T) {
	posts := []blogPost{{Slug: "x", Title: "x", Date: "2026-12-14",
		Author: "oz", Body: "b", PublishedAt: "2026-12-14T10:00:00Z"}}
	srv, _ := blogTestServer(t, posts, 500)
	if _, err := srv.pollBlogOnce(); err == nil {
		t.Fatal("expected error on discord 500")
	}
	if loadAnnounced(srv.cfg.blogStatePath)["x"] {
		t.Fatal("slug marked despite failed post; would never retry")
	}
}

func TestBlogPollConditionalRequest(t *testing.T) {
	posts := []blogPost{{Slug: "x", Title: "x", Date: "2026-12-14",
		Author: "oz", Body: "b", PublishedAt: "2026-12-14T10:00:00Z"}}
	srv, posted := blogTestServer(t, posts, 200)
	var sawINM []string
	blog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawINM = append(sawINM, r.Header.Get("If-None-Match"))
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_ = json.NewEncoder(w).Encode(map[string]any{"posts": posts})
	}))
	t.Cleanup(blog.Close)
	srv.cfg.blogPostsURL = blog.URL
	if n, err := srv.pollBlogOnce(); err != nil || n != 1 {
		t.Fatalf("first poll n=%d err=%v", n, err)
	}
	if n, err := srv.pollBlogOnce(); err != nil || n != 0 {
		t.Fatalf("304 poll n=%d err=%v", n, err)
	}
	if len(*posted) != 1 || len(sawINM) != 2 || sawINM[0] != "" || sawINM[1] != `"v1"` {
		t.Fatalf("posted=%d inm=%q", len(*posted), sawINM)
	}
}

func TestBlogPollFailureDoesNotAdoptETag(t *testing.T) {
	posts := []blogPost{{Slug: "x", Title: "x", Date: "2026-12-14",
		Author: "oz", Body: "b", PublishedAt: "2026-12-14T10:00:00Z"}}
	srv, _ := blogTestServer(t, posts, 500)
	blog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		_ = json.NewEncoder(w).Encode(map[string]any{"posts": posts})
	}))
	t.Cleanup(blog.Close)
	srv.cfg.blogPostsURL = blog.URL
	if _, err := srv.pollBlogOnce(); err == nil {
		t.Fatal("expected error on discord 500")
	}
	if srv.blogETag != "" {
		t.Fatalf("etag adopted despite failed post: %q", srv.blogETag)
	}
}
