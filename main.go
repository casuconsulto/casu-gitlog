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
	addr         string
	webhookSecret string
	readToken    string
	discordToken string
	channelID    string
	eventsPath   string
	allowlistURL string
	seedPath     string
	discordBase  string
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
		channelID:     envOr("GITLOG_CHANNEL_ID", "1581948573199761498"),
		eventsPath:    envOr("GITLOG_EVENTS_PATH", "gitlog-events.jsonl"),
		allowlistURL:  envOr("GITLOG_ALLOWLIST_URL", "https://api.casuconsulto.click/registry/projects.json"),
		seedPath:      envOr("GITLOG_ALLOWLIST_SEED", "allowlist-seed.json"),
		discordBase:   envOr("GITLOG_DISCORD_BASE", "https://discord.com/api/v10"),
	}
}

// --- allowlist -----------------------------------------------------------

type allowlist struct {
	mu    sync.RWMutex
	repos map[string]bool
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
	a.set(repos)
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
	cfg   config
	allow *allowlist
	store *store
	http  *http.Client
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

func (s *server) postDiscord(content string) (string, error) {
	body, _ := json.Marshal(map[string]string{"content": content})
	req, err := http.NewRequest("POST",
		s.cfg.discordBase+"/channels/"+s.cfg.channelID+"/messages",
		bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bot "+s.cfg.discordToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "casu-gitlog (https://casuconsulto.click, 1.0)")
	resp, err := s.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("discord status %d", resp.StatusCode)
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
	if !s.allow.has(repo) {
		writeJSON(w, 403, map[string]string{"error": "repo not a casuconsulto.click property"})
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
	content := formatPush(repo, branch, p.Commits, p.Compare)
	msgID, err := s.postDiscord(content)
	if err != nil {
		log.Printf("discord post failed repo=%s err=%v", repo, err)
		writeJSON(w, 502, map[string]string{"error": "discord post failed"})
		return
	}
	ev := event{
		Delivery: delivery, Repo: repo, Branch: branch,
		Commits: p.Commits, Compare: p.Compare, MessageID: msgID,
		TS: time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.store.append(ev); err != nil {
		// message is already posted; surface but don't ask github to retry
		// into a duplicate post.
		log.Printf("event store append failed repo=%s err=%v", repo, err)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message_id": msgID})
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "service": "casu-gitlog", "allowlist_repos": s.allow.count()})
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
	return mux
}

func main() {
	cfg := loadConfig()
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
	srv := &server{cfg: cfg, allow: allow, store: st, http: client}
	// deterministic startup line for journal checks; no secrets.
	repos := []string{}
	allow.mu.RLock()
	for r := range allow.repos {
		repos = append(repos, r)
	}
	allow.mu.RUnlock()
	sort.Strings(repos)
	log.Printf("casu-gitlog listening on %s channel=%s repos=%d", cfg.addr, cfg.channelID, len(repos))
	log.Fatal(http.ListenAndServe(cfg.addr, srv.routes()))
}
