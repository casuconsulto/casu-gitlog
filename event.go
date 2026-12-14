package main

// excuse/success event seam emitter (TCP-MIRROR-SPEC §7.2, phase 5):
// gitlog draws phrases from mu's clown store over the loopback hmac
// seam. failures -> excuse riding the factual line; wins (member
// joins, poller recovery) -> success. rate caps live seam-side
// (<=1/channel/10min, <=6/hr; joins exempt channel cap). seam
// unconfigured/unreachable = factual line alone, never blocked.

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// drawEventPhrase asks the seam; "" when capped or seam down.
func (s *server) drawEventPhrase(kind, source, summary, channelID string, join bool) string {
	secret := os.Getenv("CLOWN_SEAM_SECRET")
	if secret == "" {
		return ""
	}
	base := envOr("CLOWN_SEAM_URL", "http://127.0.0.1:8025")
	body, _ := json.Marshal(map[string]any{
		"kind": kind, "source": source, "summary": summary,
		"channel_id": channelID, "join": join,
		"ctx": map[string]any{"cmd": source},
	})
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonceBytes := make([]byte, 8)
	_, _ = rand.Read(nonceBytes)
	nonce := hex.EncodeToString(nonceBytes)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "." + nonce + ".POST./clown/event."))
	mac.Write(body)
	req, err := http.NewRequest("POST", base+"/clown/event",
		bytes.NewReader(body))
	if err != nil {
		return ""
	}
	req.Header.Set("x-casu-timestamp", ts)
	req.Header.Set("x-casu-nonce", nonce)
	req.Header.Set("x-casu-signature", hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("content-type", "application/json")
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var out struct {
		Emit   bool   `json:"emit"`
		Phrase string `json:"phrase"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(raw, &out) != nil ||
		!out.Emit {
		return ""
	}
	return out.Phrase
}

// postEventLine posts factual line + phrase (if caps allow) to bot-log.
func (s *server) postEventLine(kind, source, summary string) {
	channelID := envOr("BOT_LOG_CHANNEL_ID", "1581947259510325340")
	line := summary
	if phrase := s.drawEventPhrase(kind, source, summary, channelID, false); phrase != "" {
		line = strings.TrimSpace(line + " " + phrase)
	}
	if status, _, err := s.discordReq("POST",
		"/channels/"+channelID+"/messages",
		map[string]any{"content": line,
			"allowed_mentions": map[string]any{"parse": []string{}}}); err != nil ||
		status < 200 || status >= 300 {
		log.Printf("event line post failed kind=%s source=%s status=%d err=%v",
			kind, source, status, err)
	}
}

// pollerStreak tracks consecutive poll failures; emits excuse at 3,
// success on recovery after a streak that emitted.
type pollerStreak struct {
	source  string
	fails   int
	emitted bool
}

func (p *pollerStreak) fail(s *server, err error) {
	p.fails++
	if p.fails == 3 {
		p.emitted = true
		s.postEventLine("excuse", p.source,
			fmt.Sprintf("%s poller failing (3 in a row): %v.", p.source, err))
	}
}

func (p *pollerStreak) ok(s *server) {
	if p.emitted {
		s.postEventLine("success", p.source,
			fmt.Sprintf("%s poller recovered after %d failures.",
				p.source, p.fails))
	}
	p.fails, p.emitted = 0, false
}
