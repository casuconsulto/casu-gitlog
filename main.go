// casu-gitlog: github push receiver feeding #gitlog in the
// casuconsulto.click discord. see SPEC.md.
package main

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type config struct {
	addr          string
	webhookSecret string
	readToken     string
	discordToken  string
	channelID     string
	forumID       string
	guildID       string
	threadsPath   string
	eventsPath    string
	allowlistURL  string
	seedPath      string
	discordBase   string
	miscChannelID string
	miscPath      string
	blogChannelID string
	blogPostsURL  string
	blogStatePath string
	blogPollSecs  int
	joinChannelID string
	joinStatePath string
	joinPollSecs  int
	controlSecret string
	controlPath   string
	rollupSecs    int // per repo+branch digest window; 0 = post per push
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func loadConfig() config {
	return config{
		addr:          envOr("GITLOG_ADDR", "127.0.0.1:8024"),
		webhookSecret: os.Getenv("GITHUB_WEBHOOK_SECRET"),
		readToken:     os.Getenv("GITLOG_READ_TOKEN"),
		discordToken:  os.Getenv("DISCORD_BOT_TOKEN"),
		channelID:     envOr("GITLOG_CHANNEL_ID", ""),
		forumID:       envOr("GITLOG_FORUM_ID", "1581952424409702472"),
		guildID:       envOr("GITLOG_GUILD_ID", "1581939894119301251"),
		threadsPath:   envOr("GITLOG_THREADS_PATH", "gitlog-threads.json"),
		eventsPath:    envOr("GITLOG_EVENTS_PATH", "gitlog-events.jsonl"),
		allowlistURL:  envOr("GITLOG_ALLOWLIST_URL", "https://api.casuconsulto.click/registry/projects.json"),
		seedPath:      envOr("GITLOG_ALLOWLIST_SEED", "allowlist-seed.json"),
		discordBase:   envOr("GITLOG_DISCORD_BASE", "https://discord.com/api/v10"),
		miscChannelID: envOr("GITLOG_MISC_CHANNEL_ID", "1582117138561372284"),
		miscPath:      envOr("GITLOG_MISC_REPOS", "misc-repos.json"),
		blogChannelID: envOr("BLOG_CHANNEL_ID", "1581958244950081637"),
		blogPostsURL:  envOr("BLOG_POSTS_URL", "https://api.casuconsulto.click/blog/posts.json"),
		blogStatePath: envOr("BLOG_STATE_PATH", "blog-announced.json"),
		blogPollSecs:  120,
		joinChannelID: envOr("JOIN_CHANNEL_ID", "1581947108750135358"), // #welcome
		joinStatePath: envOr("JOIN_STATE_PATH", "join-hailer.json"),
		joinPollSecs:  120,
		controlSecret: os.Getenv("CONTROL_HMAC_SECRET"),
		controlPath:   envOr("CONTROL_STATE_PATH", "control-state.json"),
		rollupSecs:    180,
	}
}

// --- allowlist -----------------------------------------------------------

type allowlist struct {
	mu    sync.RWMutex
	repos map[string]bool
	// seed repos (allowlist-seed.json) are enrollment records for
	// registry repos absent from hub projects.json; refresh unions
	// them instead of clobbering (retention-pond-page, 2026-12-21).
	seed map[string]bool
}

var repoURLRe = regexp.MustCompile(`^https://github\.com/([^/]+/[^/]+?)(?:\.git)?/?$`)

func parseRegistry(body []byte) (map[string]bool, error) {
	var doc struct {
		Projects []struct {
			Repo *struct {
				URL string `json:"url"`
			} `json:"repo"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range doc.Projects {
		if p.Repo == nil {
			continue
		}
		if m := repoURLRe.FindStringSubmatch(p.Repo.URL); m != nil {
			out[strings.ToLower(m[1])] = true
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("registry yielded no repos")
	}
	return out, nil
}

func (a *allowlist) set(repos map[string]bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for r := range a.seed {
		repos[r] = true
	}
	a.repos = repos
}

func (a *allowlist) has(repo string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.repos[strings.ToLower(repo)]
}

func (a *allowlist) count() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.repos)
}

func (a *allowlist) refresh(client *http.Client, url string) error {
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("registry status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	repos, err := parseRegistry(body)
	if err != nil {
		return err
	}
	a.set(repos)
	return nil
}

func (a *allowlist) loadSeed(path string) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var list []string
	if err := json.Unmarshal(body, &list); err != nil {
		return err
	}
	repos := map[string]bool{}
	for _, r := range list {
		repos[strings.ToLower(r)] = true
	}
	a.mu.Lock()
	a.seed = repos
	a.mu.Unlock()
	a.set(map[string]bool{})
	return nil
}

// --- event store ---------------------------------------------------------

type commit struct {
	ID      string `json:"id"`
	Message string `json:"message"`
	URL     string `json:"url"`
}

type event struct {
	Delivery  string   `json:"delivery"`
	Repo      string   `json:"repo"`
	Branch    string   `json:"branch"`
	Commits   []commit `json:"commits"`
	Compare   string   `json:"compare"`
	MessageID string   `json:"message_id,omitempty"`
	TS        string   `json:"ts"`
}

type store struct {
	mu   sync.Mutex
	path string
	seen map[string]bool
}

func openStore(path string) (*store, error) {
	s := &store{path: path, seen: map[string]bool{}}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var e event
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Delivery != "" {
			s.seen[e.Delivery] = true
		}
	}
	return s, sc.Err()
}

func (s *store) has(delivery string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[delivery]
}

func (s *store) append(e event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if dir := filepath.Dir(s.path); dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		return err
	}
	s.seen[e.Delivery] = true
	return nil
}

func (s *store) recent(limit int) ([]event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var all []event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var e event
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			all = append(all, e)
		}
	}
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all, sc.Err()
}

// --- formatting ----------------------------------------------------------

const maxCommitsListed = 10

func formatPush(repo, branch string, commits []commit, compare string) string {
	noun := "commits"
	if len(commits) == 1 {
		noun = "commit"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** · `%s` · %d %s", repo, branch, len(commits), noun)
	listed := commits
	if len(listed) > maxCommitsListed {
		listed = listed[:maxCommitsListed]
	}
	for _, c := range listed {
		sha := c.ID
		if len(sha) > 7 {
			sha = sha[:7]
		}
		subject := strings.TrimSpace(strings.SplitN(c.Message, "\n", 2)[0])
		if len(subject) > 120 {
			subject = subject[:117] + "..."
		}
		fmt.Fprintf(&b, "\n`%s` %s", sha, subject)
	}
	if extra := len(commits) - len(listed); extra > 0 {
		fmt.Fprintf(&b, "\n+%d more", extra)
	}
	if compare != "" {
		fmt.Fprintf(&b, "\n%s", compare)
	}
	return b.String()
}

// --- server --------------------------------------------------------------

type server struct {
	cfg      config
	control  *controlStore
	allow    *allowlist
	misc     *allowlist
	store    *store
	http     *http.Client
	tmu      sync.Mutex
	threads  map[string]string // repo full_name (lower) -> forum post (thread) id
	blogETag string            // last posts.json etag; conditional poll (blog.go)
	rmu      sync.Mutex
	pending  map[string]*pendingPush // repo|branch -> digest window (rollup)
}

// pendingPush accumulates pushes to one repo+branch inside a rollup
// window so a burst lands as one discord message, not a pager storm.
type pendingPush struct {
	repo    string
	branch  string
	commits []commit
	seen    map[string]bool
	compare string
	pushes  int
	timer   *time.Timer
}

func (s *server) queuePush(repo, branch string, commits []commit, compare string) {
	key := strings.ToLower(repo) + "|" + branch
	s.rmu.Lock()
	defer s.rmu.Unlock()
	if s.pending == nil {
		s.pending = map[string]*pendingPush{}
	}
	p := s.pending[key]
	if p == nil {
		p = &pendingPush{repo: repo, branch: branch, seen: map[string]bool{}}
		s.pending[key] = p
		window := time.Duration(s.cfg.rollupSecs) * time.Second
		p.timer = time.AfterFunc(window, func() { s.flushPush(key) })
	}
	for _, c := range commits {
		if c.ID != "" && p.seen[c.ID] {
			continue
		}
		p.seen[c.ID] = true
		p.commits = append(p.commits, c)
	}
	p.compare = compare
	p.pushes++
}

func (s *server) flushPush(key string) {
	s.rmu.Lock()
	p := s.pending[key]
	delete(s.pending, key)
	s.rmu.Unlock()
	if p == nil || len(p.commits) == 0 {
		return
	}
	content := formatPush(p.repo, p.branch, p.commits, p.compare)
	if p.pushes > 1 {
		content = strings.Replace(content, " · ", fmt.Sprintf(" · %d pushes · ", p.pushes), 1)
	}
	if _, err := s.postDiscord(p.repo, content); err != nil {
		log.Printf("discord rollup post failed repo=%s pushes=%d err=%v", p.repo, p.pushes, err)
	}
}

func (s *server) loadThreads() {
	s.threads = map[string]string{}
	if s.cfg.threadsPath == "" {
		return
	}
	if b, err := os.ReadFile(s.cfg.threadsPath); err == nil {
		_ = json.Unmarshal(b, &s.threads)
	}
}

func (s *server) saveThreadsLocked() {
	if s.cfg.threadsPath == "" {
		return
	}
	b, _ := json.MarshalIndent(s.threads, "", "  ")
	tmp := s.cfg.threadsPath + ".tmp"
	if os.WriteFile(tmp, b, 0600) == nil {
		_ = os.Rename(tmp, s.cfg.threadsPath)
	}
}

func verifySignature(secret string, body []byte, header string) bool {
	if secret == "" || !strings.HasPrefix(header, "sha256=") {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	want := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(want), []byte(strings.TrimPrefix(header, "sha256="))) == 1
}

type pushPayload struct {
	Ref        string   `json:"ref"`
	Deleted    bool     `json:"deleted"`
	Compare    string   `json:"compare"`
	Commits    []commit `json:"commits"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

func (s *server) discordReq(method, path string, body any) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, s.cfg.discordBase+path, rdr)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bot "+s.cfg.discordToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "casu-gitlog (https://casuconsulto.click, 1.0)")
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, respBody, nil
}

// threadFor returns the forum post id for a repo, discovering an existing
// post by title or creating one on first event. mapping persists to disk.
func (s *server) threadFor(repo string) (string, error) {
	key := strings.ToLower(repo)
	name := repo[strings.LastIndex(repo, "/")+1:]
	s.tmu.Lock()
	defer s.tmu.Unlock()
	if s.threads == nil {
		s.loadThreads()
	}
	if id := s.threads[key]; id != "" {
		return id, nil
	}
	// discover existing post (seeded by sync-forum-posts.py) by title
	type threadList struct {
		Threads []struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			ParentID string `json:"parent_id"`
		} `json:"threads"`
		HasMore bool `json:"has_more"`
	}
	paths := []string{"/guilds/" + s.cfg.guildID + "/threads/active",
		"/channels/" + s.cfg.forumID + "/threads/archived/public?limit=100"}
	for _, path := range paths {
		status, body, err := s.discordReq("GET", path, nil)
		if err != nil || status != 200 {
			continue
		}
		var tl threadList
		if json.Unmarshal(body, &tl) != nil {
			continue
		}
		for _, t := range tl.Threads {
			if t.ParentID == s.cfg.forumID && strings.EqualFold(t.Name, name) {
				s.threads[key] = t.ID
				s.saveThreadsLocked()
				return t.ID, nil
			}
		}
	}
	// create the post
	seed := fmt.Sprintf("**%s** — push history for this project lands here, one message per push.\nhttps://github.com/%s", repo, repo)
	status, body, err := s.discordReq("POST", "/channels/"+s.cfg.forumID+"/threads",
		map[string]any{"name": name, "auto_archive_duration": 10080,
			"message": map[string]string{"content": seed}})
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("discord create thread status %d", status)
	}
	var th struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(body, &th) != nil || th.ID == "" {
		return "", fmt.Errorf("discord create thread: no id")
	}
	s.threads[key] = th.ID
	s.saveThreadsLocked()
	return th.ID, nil
}

// routeFor: registry repos -> #git-log forum post; other allowlisted
// public repos -> flat #git-misc; anything else fail-closed upstream.
func (s *server) routeFor(repo string) string {
	if s.allow.has(repo) {
		return "forum"
	}
	if s.misc != nil && s.misc.has(repo) {
		return "misc"
	}
	return ""
}

func (s *server) postDiscord(repo, content string) (string, error) {
	target := s.cfg.channelID
	switch s.routeFor(repo) {
	case "misc":
		target = s.cfg.miscChannelID
	case "forum":
		if s.cfg.forumID != "" {
			id, err := s.threadFor(repo)
			if err != nil {
				return "", err
			}
			target = id
		}
	}
	status, respBody, err := s.discordReq("POST", "/channels/"+target+"/messages",
		map[string]string{"content": content})
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("discord status %d", status)
	}
	var msg struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(respBody, &msg)
	return msg.ID, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *server) handleGitHub(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"error": "post only"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "unreadable body"})
		return
	}
	if !verifySignature(s.cfg.webhookSecret, body, r.Header.Get("X-Hub-Signature-256")) {
		writeJSON(w, 401, map[string]string{"error": "bad signature"})
		return
	}
	eventType := r.Header.Get("X-GitHub-Event")
	delivery := r.Header.Get("X-GitHub-Delivery")
	switch eventType {
	case "ping":
		writeJSON(w, 200, map[string]any{"ok": true, "event": "ping"})
		return
	case "push":
	default:
		writeJSON(w, 200, map[string]any{"ok": true, "ignored": eventType})
		return
	}
	var p pushPayload
	if err := json.Unmarshal(body, &p); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad payload"})
		return
	}
	repo := p.Repository.FullName
	if s.routeFor(repo) == "" {
		writeJSON(w, 403, map[string]string{"error": "repo not allowlisted (registry or public misc)"})
		return
	}
	if s.control != nil && !s.control.get().GitlogEnabled {
		writeJSON(w, 200, map[string]any{"ok": true, "skipped": "gitlog feed off (control)"})
		return
	}
	if delivery != "" && s.store.has(delivery) {
		writeJSON(w, 200, map[string]any{"ok": true, "duplicate": true})
		return
	}
	branch := strings.TrimPrefix(p.Ref, "refs/heads/")
	if p.Deleted || len(p.Commits) == 0 {
		writeJSON(w, 200, map[string]any{"ok": true, "skipped": "no commits"})
		return
	}
	ev := event{
		Delivery: delivery, Repo: repo, Branch: branch,
		Commits: p.Commits, Compare: p.Compare,
		TS: time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.store.append(ev); err != nil {
		log.Printf("event store append failed repo=%s err=%v", repo, err)
	}
	if s.cfg.rollupSecs > 0 {
		s.queuePush(repo, branch, p.Commits, p.Compare)
		writeJSON(w, 200, map[string]any{"ok": true, "queued": true, "rollup_secs": s.cfg.rollupSecs})
		return
	}
	content := formatPush(repo, branch, p.Commits, p.Compare)
	msgID, err := s.postDiscord(repo, content)
	if err != nil {
		log.Printf("discord post failed repo=%s err=%v", repo, err)
		writeJSON(w, 502, map[string]string{"error": "discord post failed"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message_id": msgID})
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	misc := 0
	if s.misc != nil {
		misc = s.misc.count()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "service": "casu-gitlog", "allowlist_repos": s.allow.count(), "misc_repos": misc})
}

func (s *server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if s.cfg.readToken == "" ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.cfg.readToken)) != 1 {
		writeJSON(w, 401, map[string]string{"error": "unauthorized"})
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	events, err := s.store.recent(limit)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "store read failed"})
		return
	}
	if events == nil {
		events = []event{}
	}
	writeJSON(w, 200, map[string]any{"events": events})
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/gitlog/github", s.handleGitHub)
	mux.HandleFunc("/gitlog/health", s.handleHealth)
	mux.HandleFunc("/gitlog/events", s.handleEvents)
	mux.HandleFunc("/control", s.handleControl) // loopback only via caddy (no public handle)
	return mux
}

func main() {
	cfg := loadConfig()
	if v := os.Getenv("GITLOG_ROLLUP_SECS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.rollupSecs = n
		}
	}
	if v := os.Getenv("BLOG_POLL_SECS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 30 {
			cfg.blogPollSecs = n
		}
	}
	if cfg.webhookSecret == "" || cfg.discordToken == "" {
		log.Fatal("GITHUB_WEBHOOK_SECRET and DISCORD_BOT_TOKEN are required")
	}
	allow := &allowlist{repos: map[string]bool{}}
	if err := allow.loadSeed(cfg.seedPath); err != nil {
		log.Printf("allowlist seed not loaded (%v); relying on registry", err)
	}
	client := &http.Client{Timeout: 20 * time.Second}
	if err := allow.refresh(client, cfg.allowlistURL); err != nil {
		log.Printf("registry refresh failed, using seed/last-good: %v", err)
	} else {
		log.Printf("allowlist: %d property repos", allow.count())
	}
	go func() {
		for range time.Tick(10 * time.Minute) {
			if err := allow.refresh(client, cfg.allowlistURL); err != nil {
				log.Printf("registry refresh failed, keeping last-good: %v", err)
			}
		}
	}()
	st, err := openStore(cfg.eventsPath)
	if err != nil {
		log.Fatalf("event store: %v", err)
	}
	misc := &allowlist{repos: map[string]bool{}}
	if err := misc.loadSeed(cfg.miscPath); err != nil {
		log.Printf("misc repos not loaded (%v); #git-misc routing off", err)
	} else {
		log.Printf("misc repos: %d public non-registry repos -> #git-misc", misc.count())
	}
	srv := &server{cfg: cfg, allow: allow, misc: misc, store: st, http: client, control: openControlStore(cfg.controlPath)}
	go srv.blogPollLoop()
	go srv.joinPollLoop()
	// deterministic startup line for journal checks; no secrets.
	repos := []string{}
	allow.mu.RLock()
	for r := range allow.repos {
		repos = append(repos, r)
	}
	allow.mu.RUnlock()
	sort.Strings(repos)
	log.Printf("casu-gitlog listening on %s forum=%s channel=%s repos=%d", cfg.addr, cfg.forumID, cfg.channelID, len(repos))
	log.Fatal(http.ListenAndServe(cfg.addr, srv.routes()))
}
