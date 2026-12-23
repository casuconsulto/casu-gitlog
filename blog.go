package main

// blog feed poller (dec 14, 2026): oz wants every blog post in #blog
// as it publishes. same shape as the gitlog receiver — a discord feed
// poster on ec2 holding the bot token — so it lives here rather than
// as a publish hook in the blog service (which would need a webhook
// secret moved into the blog env; the admin service never returns
// webhook tokens). polls the public posts.json (published only, drafts
// never appear), dedupes by slug in a state file, posts oldest first.
// edits/unpublish/republish never repost: a slug announces once, ever.
// first run with no state file backfills already-published posts.

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

type blogPost struct {
	Slug        string `json:"slug"`
	Title       string `json:"title"`
	Date        string `json:"date"`
	Author      string `json:"author"`
	Kind        string `json:"kind"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
}

const blogSite = "https://blog.casuconsulto.click"

var (
	mdLinkRe   = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	mdHeadRe   = regexp.MustCompile(`(?m)^#{1,6}\s+`)
	subtitleRe = regexp.MustCompile(`^\*([^*\n]+)\*\s*\n`)
)

// formatBlogPost renders one feed message. no signature tag: the
// tacitus account speaks in its own voice (oz, dec 14, 2026).
func formatBlogPost(p blogPost) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**[%s](%s/posts/%s/)**\n", p.Title, blogSite, p.Slug)
	body := p.Body
	if m := subtitleRe.FindStringSubmatch(body); m != nil {
		fmt.Fprintf(&b, "*%s*\n", strings.TrimSpace(m[1]))
		body = body[len(m[0]):]
	}
	meta := p.Date + " · by " + p.Author
	if p.Kind != "" && p.Kind != "topic" {
		meta += " · " + p.Kind
	}
	b.WriteString(meta + "\n")
	if ex := excerpt(body, 280); ex != "" {
		b.WriteString(ex)
	}
	return strings.TrimRight(b.String(), "\n")
}

func excerpt(body string, limit int) string {
	s := mdHeadRe.ReplaceAllString(body, "")
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("*", "", "_", "", "`", "", ">", "").Replace(s)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= limit {
		return s
	}
	cut := s[:limit]
	if i := strings.LastIndex(cut, " "); i > limit/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:") + "…"
}

// --- announced-slug state ------------------------------------------------

func loadAnnounced(path string) map[string]bool {
	out := map[string]bool{}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var slugs []string
	if json.Unmarshal(data, &slugs) == nil {
		for _, s := range slugs {
			out[s] = true
		}
	}
	return out
}

func saveAnnounced(path string, announced map[string]bool) error {
	slugs := make([]string, 0, len(announced))
	for s := range announced {
		slugs = append(slugs, s)
	}
	sort.Strings(slugs)
	data, err := json.MarshalIndent(slugs, "", " ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// pollBlogOnce fetches published posts and announces unseen slugs,
// oldest first. returns how many were posted. a slug is marked only
// after its message lands, so a discord failure retries next poll.
func (s *server) pollBlogOnce() (int, error) {
	req, err := http.NewRequest(http.MethodGet, s.cfg.blogPostsURL, nil)
	if err != nil {
		return 0, err
	}
	// conditional request: posts.json is ~264kb gzipped and changes
	// about once a day; an unchanged etag answers 304 with no body
	// instead of re-downloading the whole archive every poll.
	if s.blogETag != "" {
		req.Header.Set("If-None-Match", s.blogETag)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return 0, nil
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("blog posts status %d", resp.StatusCode)
	}
	// etag is only adopted after every announcement lands (below):
	// adopting it early would let a discord failure turn into a 304
	// next poll and the post would never announce.
	pendingETag := resp.Header.Get("ETag")
	var doc struct {
		Posts []blogPost `json:"posts"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&doc); err != nil {
		return 0, err
	}
	sort.Slice(doc.Posts, func(i, j int) bool {
		a, b := doc.Posts[i], doc.Posts[j]
		if a.PublishedAt != b.PublishedAt {
			return a.PublishedAt < b.PublishedAt
		}
		return a.Date < b.Date
	})
	announced := loadAnnounced(s.cfg.blogStatePath)
	posted := 0
	for _, p := range doc.Posts {
		if p.Slug == "" || announced[p.Slug] {
			continue
		}
		status, _, err := s.discordReq("POST",
			"/channels/"+s.cfg.blogChannelID+"/messages",
			map[string]string{"content": formatBlogPost(p)})
		if err != nil {
			return posted, err
		}
		if status < 200 || status >= 300 {
			return posted, fmt.Errorf("discord status %d posting blog slug %s", status, p.Slug)
		}
		announced[p.Slug] = true
		if err := saveAnnounced(s.cfg.blogStatePath, announced); err != nil {
			return posted, err
		}
		posted++
		log.Printf("blog feed: announced %s", p.Slug)
	}
	if pendingETag != "" {
		s.blogETag = pendingETag
	}
	return posted, nil
}

func (s *server) blogPollLoop() {
	if s.cfg.blogChannelID == "" {
		log.Printf("blog feed: no BLOG_CHANNEL_ID, poller off")
		return
	}
	interval := time.Duration(s.cfg.blogPollSecs) * time.Second
	streak := &pollerStreak{source: "blog-feed"}
	for {
		if !s.controlState().BlogEnabled {
			time.Sleep(interval)
			continue
		}
		if n, err := s.pollBlogOnce(); err != nil {
			log.Printf("blog feed poll failed (will retry): %v", err)
			streak.fail(s, err) // excuse at 3, factual line rides (§7.2)
		} else if streak.ok(s); n > 0 {
			log.Printf("blog feed: posted %d", n)
		}
		time.Sleep(interval)
	}
}
