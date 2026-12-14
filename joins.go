package main

// join hailer (dec 14, 2026): oz wants #welcome read-only with join
// messages printed in it, like ub3rb0t's #hail-the-new-flesh in his
// other server. the obvious route — poll the guild member list and
// diff — is closed: GET /guilds/{id}/members is 403 without the
// privileged GUILD_MEMBERS intent (verified live dec 14), and the
// admin bot is rest-only/no-intents by design. so this rides discord's
// own system messages instead: #welcome is the guild system channel,
// discord prints a type-7 (user joined) system message there per join,
// and this poller watches for those, posts the custom hail, and
// deletes the stock system message so only the hail remains. rejoin
// prints a fresh system message, so rejoin hails again. bots hail too
// (new flesh is new flesh) but don't get pinged. first run seeds the
// cursor at the latest existing message: nobody already here gets
// hailed retroactively.

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	joinMessageType        = 7 // USER_JOINED_GUILD system message
	suppressJoinFlag       = 1 << 0
	introductionsChannelID = "1581947253764005898"
	botCommandsChannelID   = "1581947239453171785"
)

type discordMessage struct {
	ID     string `json:"id"`
	Type   int    `json:"type"`
	Author struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Bot      bool   `json:"bot"`
	} `json:"author"`
}

// defaultHailTemplate: {user} is replaced with the joiner mention.
// settable via the control channel (hail text verb). no signature
// tag: the tacitus account speaks in its own voice (oz, dec 14, 2026).
const defaultHailTemplate = "hail the new flesh — {user} just joined. say hi in <#1581947253764005898>, break something in <#1581947239453171785>."

func formatJoinHail(m discordMessage) string {
	return formatJoinHailTemplate(m, defaultHailTemplate)
}

func formatJoinHailTemplate(m discordMessage, tmpl string) string {
	if m.Author.Bot {
		return fmt.Sprintf("hail the new flesh — <@%s> (a bot) just joined. be nice to it, it probably works here.",
			m.Author.ID)
	}
	if tmpl == "" {
		tmpl = defaultHailTemplate
	}
	return strings.ReplaceAll(tmpl, "{user}", "<@"+m.Author.ID+">")
}

// --- cursor state ----------------------------------------------------------

type joinState struct {
	LastMessageID string `json:"last_message_id"`
}

func loadJoinState(path string) (joinState, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return joinState{}, false
	}
	var st joinState
	if json.Unmarshal(data, &st) != nil || st.LastMessageID == "" {
		return joinState{}, false
	}
	return st, true
}

func saveJoinState(path string, st joinState) error {
	data, err := json.MarshalIndent(st, "", " ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func snowflakeLess(a, b string) bool {
	ai, aerr := strconv.ParseUint(a, 10, 64)
	bi, berr := strconv.ParseUint(b, 10, 64)
	if aerr == nil && berr == nil {
		return ai < bi
	}
	return a < b
}

// ensureSystemChannel points the guild system channel at #welcome with
// join notifications unsuppressed, so discord prints join system
// messages there. idempotent; preserves other system_channel_flags.
func (s *server) ensureSystemChannel() error {
	status, body, err := s.discordReq("GET", "/guilds/"+s.cfg.guildID, nil)
	if err != nil {
		return err
	}
	if status != 200 {
		return fmt.Errorf("discord guild get status %d", status)
	}
	var g struct {
		SystemChannelID    *string `json:"system_channel_id"`
		SystemChannelFlags int     `json:"system_channel_flags"`
	}
	if err := json.Unmarshal(body, &g); err != nil {
		return err
	}
	if g.SystemChannelID != nil && *g.SystemChannelID == s.cfg.joinChannelID &&
		g.SystemChannelFlags&suppressJoinFlag == 0 {
		return nil
	}
	status, _, err = s.discordReq("PATCH", "/guilds/"+s.cfg.guildID, map[string]any{
		"system_channel_id":    s.cfg.joinChannelID,
		"system_channel_flags": g.SystemChannelFlags &^ suppressJoinFlag,
	})
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("discord guild patch status %d", status)
	}
	log.Printf("join hailer: system channel set to %s (join notifications on)", s.cfg.joinChannelID)
	return nil
}

func (s *server) fetchJoinPage(after string) ([]discordMessage, error) {
	path := "/channels/" + s.cfg.joinChannelID + "/messages?limit=100"
	if after != "" {
		path += "&after=" + after
	}
	status, body, err := s.discordReq("GET", path, nil)
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, fmt.Errorf("discord messages status %d", status)
	}
	var msgs []discordMessage
	if err := json.Unmarshal(body, &msgs); err != nil {
		return nil, err
	}
	sort.Slice(msgs, func(i, j int) bool { return snowflakeLess(msgs[i].ID, msgs[j].ID) })
	return msgs, nil
}

// pollJoinsOnce processes new #welcome messages past the cursor,
// hailing each join system message oldest first. the cursor advances
// past a join only after its hail lands, so a discord failure retries
// next poll; deleting the stock system message is best-effort after
// the hail (a failed delete leaves both messages, never a re-hail).
// first run (no state) seeds the cursor at the latest message and
// hails nobody.
func (s *server) pollJoinsOnce() (int, error) {
	st, seeded := loadJoinState(s.cfg.joinStatePath)
	if !seeded {
		msgs, err := s.fetchJoinPage("")
		if err != nil {
			return 0, err
		}
		if len(msgs) > 0 {
			st.LastMessageID = msgs[len(msgs)-1].ID
		} else {
			st.LastMessageID = "0"
		}
		if err := saveJoinState(s.cfg.joinStatePath, st); err != nil {
			return 0, err
		}
		log.Printf("join hailer: seeded cursor at message %s, existing members not hailed", st.LastMessageID)
		return 0, nil
	}
	hailed := 0
	for {
		msgs, err := s.fetchJoinPage(st.LastMessageID)
		if err != nil {
			return hailed, err
		}
		if len(msgs) == 0 {
			return hailed, nil
		}
		for _, m := range msgs {
			if m.Type == joinMessageType {
				allowed := map[string]any{"parse": []string{}}
				if !m.Author.Bot {
					allowed = map[string]any{"users": []string{m.Author.ID}}
				}
				hail := formatJoinHailTemplate(m, s.controlState().HailTemplate)
				if !m.Author.Bot {
					// join win -> success phrase, at most once per
					// join, hour-capped seam-side (§7.2)
					if phrase := s.drawEventPhrase("success", "join",
						"member joined", s.cfg.joinChannelID, true); phrase != "" {
						hail += " " + phrase
					}
				}
				status, _, err := s.discordReq("POST",
					"/channels/"+s.cfg.joinChannelID+"/messages",
					map[string]any{"content": hail, "allowed_mentions": allowed})
				if err != nil {
					return hailed, err
				}
				if status < 200 || status >= 300 {
					return hailed, fmt.Errorf("discord status %d hailing user %s", status, m.Author.ID)
				}
				hailed++
				log.Printf("join hailer: hailed %s (%s)", m.Author.Username, m.Author.ID)
				if status, _, err := s.discordReq("DELETE",
					"/channels/"+s.cfg.joinChannelID+"/messages/"+m.ID, nil); err != nil ||
					(status < 200 || status >= 300) {
					log.Printf("join hailer: stock system message %s not deleted (status %d, err %v)", m.ID, status, err)
				}
			}
			st.LastMessageID = m.ID
			if err := saveJoinState(s.cfg.joinStatePath, st); err != nil {
				return hailed, err
			}
		}
		if len(msgs) < 100 {
			return hailed, nil
		}
	}
}

func (s *server) joinPollLoop() {
	if s.cfg.joinChannelID == "" {
		log.Printf("join hailer: no JOIN_CHANNEL_ID, poller off")
		return
	}
	interval := time.Duration(s.cfg.joinPollSecs) * time.Second
	for {
		if !s.controlState().HailEnabled {
			time.Sleep(interval)
			continue
		}
		if err := s.ensureSystemChannel(); err != nil {
			log.Printf("join hailer system-channel check failed (will retry): %v", err)
		}
		if n, err := s.pollJoinsOnce(); err != nil {
			log.Printf("join hailer poll failed (will retry): %v", err)
		} else if n > 0 {
			log.Printf("join hailer: hailed %d", n)
		}
		time.Sleep(interval)
	}
}
