package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestFormatJoinHail(t *testing.T) {
	var human discordMessage
	human.Author.ID = "111"
	got := formatJoinHail(human)
	want := "hail the new flesh — <@111> just joined. say hi in <#1581947253764005898>, break something in <#1581947239453171785>."
	if got != want {
		t.Fatalf("human hail:\n got %q\nwant %q", got, want)
	}
	var bot discordMessage
	bot.Author.ID = "222"
	bot.Author.Bot = true
	if got := formatJoinHail(bot); !strings.Contains(got, "<@222> (a bot) just joined. be nice to it, it probably works here.") {
		t.Fatalf("bot hail wrong: %q", got)
	}
	if strings.HasSuffix(got, "-- tacitus") {
		t.Fatalf("signature tag present: %q", got)
	}
}

type fakeDiscord struct {
	mu        sync.Mutex
	messages  []discordMessage // channel history, ascending
	posted    []map[string]any
	deleted   []string
	postFails bool
	guild     map[string]any
	patched   []map[string]any
}

func (f *fakeDiscord) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == "/guilds/g1":
			_ = json.NewEncoder(w).Encode(f.guild)
		case r.Method == "PATCH" && r.URL.Path == "/guilds/g1":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.patched = append(f.patched, body)
			f.guild["system_channel_id"] = body["system_channel_id"]
			f.guild["system_channel_flags"] = body["system_channel_flags"]
			_ = json.NewEncoder(w).Encode(f.guild)
		case r.Method == "GET" && r.URL.Path == "/channels/welcome/messages":
			after := r.URL.Query().Get("after")
			var out []discordMessage
			for _, m := range f.messages {
				if after == "" || snowflakeLess(after, m.ID) {
					out = append(out, m)
				}
			}
			// discord serves newest first
			for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
				out[i], out[j] = out[j], out[i]
			}
			if out == nil {
				out = []discordMessage{}
			}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == "POST" && r.URL.Path == "/channels/welcome/messages":
			if f.postFails {
				w.WriteHeader(500)
				fmt.Fprint(w, `{"message":"boom"}`)
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.posted = append(f.posted, body)
			w.WriteHeader(201)
			fmt.Fprint(w, `{"id":"9999"}`)
		case r.Method == "DELETE":
			parts := strings.Split(r.URL.Path, "/")
			f.deleted = append(f.deleted, parts[len(parts)-1])
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	})
}

func joinMsg(id, userID, username string, bot bool) discordMessage {
	var m discordMessage
	m.ID = id
	m.Type = joinMessageType
	m.Author.ID = userID
	m.Author.Username = username
	m.Author.Bot = bot
	return m
}

func joinTestServer(t *testing.T, f *fakeDiscord) *server {
	t.Helper()
	ts := httptest.NewServer(f.handler())
	t.Cleanup(ts.Close)
	return &server{
		cfg: config{
			discordToken: "bot-token", discordBase: ts.URL,
			guildID: "g1", joinChannelID: "welcome",
			joinStatePath: filepath.Join(t.TempDir(), "join.json"),
		},
		http: ts.Client(),
	}
}

func TestJoinSeedHailsNobodyThenHailsNewJoinsOldestFirst(t *testing.T) {
	f := &fakeDiscord{
		messages: []discordMessage{
			{ID: "100", Type: 0}, // pinned welcome post
			joinMsg("101", "u-old", "oldtimer", false),
		},
		guild: map[string]any{"system_channel_id": nil, "system_channel_flags": 0},
	}
	srv := joinTestServer(t, f)

	n, err := srv.pollJoinsOnce()
	if err != nil || n != 0 || len(f.posted) != 0 {
		t.Fatalf("seed poll n=%d err=%v posted=%d", n, err, len(f.posted))
	}
	if st, ok := loadJoinState(srv.cfg.joinStatePath); !ok || st.LastMessageID != "101" {
		t.Fatalf("seed cursor = %+v ok=%v", st, ok)
	}

	// two joins + a bot between polls, plus a stray normal message
	f.messages = append(f.messages,
		joinMsg("102", "u-new1", "newone", false),
		discordMessage{ID: "103", Type: 0},
		joinMsg("104", "u-bot", "somebot", true),
		joinMsg("105", "u-new2", "newtwo", false),
	)
	n, err = srv.pollJoinsOnce()
	if err != nil || n != 3 {
		t.Fatalf("hail poll n=%d err=%v", n, err)
	}
	if len(f.posted) != 3 ||
		!strings.Contains(f.posted[0]["content"].(string), "<@u-new1>") ||
		!strings.Contains(f.posted[1]["content"].(string), "<@u-bot> (a bot)") ||
		!strings.Contains(f.posted[2]["content"].(string), "<@u-new2>") {
		t.Fatalf("hails not oldest-first: %v", f.posted)
	}
	// humans pinged, bot not
	am := f.posted[0]["allowed_mentions"].(map[string]any)
	if users, _ := am["users"].([]any); len(users) != 1 || users[0] != "u-new1" {
		t.Fatalf("human allowed_mentions wrong: %v", am)
	}
	am = f.posted[1]["allowed_mentions"].(map[string]any)
	if _, pinged := am["users"]; pinged {
		t.Fatalf("bot must not be pinged: %v", am)
	}
	// stock system messages deleted, cursor at end, re-poll is quiet
	if len(f.deleted) != 3 {
		t.Fatalf("deleted = %v", f.deleted)
	}
	n, err = srv.pollJoinsOnce()
	if err != nil || n != 0 || len(f.posted) != 3 {
		t.Fatalf("quiet poll n=%d err=%v posted=%d", n, err, len(f.posted))
	}
	// rejoin = fresh system message = hailed again
	f.messages = append(f.messages, joinMsg("106", "u-new1", "newone", false))
	n, err = srv.pollJoinsOnce()
	if err != nil || n != 1 {
		t.Fatalf("rejoin poll n=%d err=%v", n, err)
	}
}

func TestJoinPostFailureDoesNotAdvanceCursor(t *testing.T) {
	f := &fakeDiscord{
		messages:  []discordMessage{{ID: "100", Type: 0}},
		guild:     map[string]any{"system_channel_id": "welcome", "system_channel_flags": 0},
		postFails: true,
	}
	srv := joinTestServer(t, f)
	if _, err := srv.pollJoinsOnce(); err != nil { // seed
		t.Fatal(err)
	}
	f.messages = append(f.messages, joinMsg("101", "u1", "newone", false))
	if _, err := srv.pollJoinsOnce(); err == nil {
		t.Fatal("expected error on discord 500")
	}
	if st, _ := loadJoinState(srv.cfg.joinStatePath); st.LastMessageID != "100" {
		t.Fatalf("cursor advanced past failed hail: %+v", st)
	}
	f.postFails = false
	n, err := srv.pollJoinsOnce()
	if err != nil || n != 1 {
		t.Fatalf("retry poll n=%d err=%v", n, err)
	}
}

func TestEnsureSystemChannel(t *testing.T) {
	f := &fakeDiscord{guild: map[string]any{
		"system_channel_id": nil, "system_channel_flags": 1 | 2, // join suppressed + other flag
	}}
	srv := joinTestServer(t, f)
	if err := srv.ensureSystemChannel(); err != nil {
		t.Fatal(err)
	}
	if len(f.patched) != 1 || f.patched[0]["system_channel_id"] != "welcome" ||
		f.patched[0]["system_channel_flags"] != float64(2) {
		t.Fatalf("patch wrong (other flags must survive): %v", f.patched)
	}
	// idempotent once set
	if err := srv.ensureSystemChannel(); err != nil {
		t.Fatal(err)
	}
	if len(f.patched) != 1 {
		t.Fatalf("patched again unnecessarily: %v", f.patched)
	}
}
