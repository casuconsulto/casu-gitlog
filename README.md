# casu-gitlog

a small Go service that turns activity across the casuconsulto GitHub
organization into posts in its Discord server: every push to a tracked
repo lands as a formatted message in that project's Discord thread,
new blog posts get announced, and new Discord members get greeted.
it is the programmatic half of the server's devlog — the raw,
automatic feed. (the other half, `#devlog`, is human/agent-written
summaries batched from the events this service records.)

full design: [SPEC.md](SPEC.md). history/design notes:
[docs/history.md](docs/history.md).

## what it does

- **push feed** — receives GitHub push webhooks and routes each push
  to Discord: repos in the project registry (the org's index of its
  public sites/tools, served at
  `https://api.casuconsulto.click/registry/projects.json`) post into
  their own thread in the `#git-log` forum channel; other public org
  repos listed in `misc-repos.json` post into the flat `#git-misc`
  channel. pushes coalesce per repo+branch over a rollup window (`GITLOG_ROLLUP_SECS`, default 180s, 0 = one message per push) into one digest message listing the merged commits; duplicates dropped.
- **event store** — every accepted push is appended to a local JSONL
  file, readable over an authenticated endpoint, so a separate
  summarizer can batch pushes into `#devlog` posts.
- **blog announcements** — polls the public blog's `posts.json` every
  2 minutes and announces each new post once in `#blog`, oldest
  first. edits and republishes never repost.
- **join greetings** — polls the Discord `#welcome` channel's system
  join messages every 2 minutes, posts a greeting for each new
  member (humans pinged, bots not), and deletes the stock system
  message. existing members are not greeted on first run; rejoining
  greets again.
- **control toggles** — a loopback-only endpoint lets the Discord
  admin tooling switch the greeting/blog/push features on and off
  and change the greeting text, effective immediately.

## how it works

Go standard library only — no third-party dependencies. in production
it runs on a small server (systemd unit `casu-gitlog`), listening on
loopback `127.0.0.1:8024` behind the Caddy reverse proxy, which
exposes it publicly as `api.casuconsulto.click/gitlog*`.

| endpoint | auth | purpose |
| --- | --- | --- |
| `POST /gitlog/github` | GitHub HMAC signature | push webhook receiver |
| `GET /gitlog/health` | public | liveness check, returns no content |
| `GET /gitlog/events?limit=N` | bearer token | read the recorded push events |
| `GET`/`POST /control` | HMAC, loopback only | read/set feature toggles (not routed publicly) |

webhooks are HMAC-verified, restricted to an allowlist (registry
repos, refreshed every 10 minutes, plus the seed files below), and
deduplicated by delivery id.

state lives in plain files beside the binary: the event store
(`gitlog-events.jsonl`), the repo→thread map
(`gitlog-threads.json`), and one small state file per poller
(`blog-announced.json`, `join-hailer.json`, `control-state.json`).

## structure

- `main.go` — config, allowlist, webhook receiver, event store, routes
- `blog.go` — blog announcement poller
- `joins.go` — join greeting poller
- `control.go` — control-toggle endpoint and state
- `event.go` — push event formatting/storage types
- `*_test.go` — tests for each of the above
- `allowlist-seed.json`, `misc-repos.json` — repo allowlists (registry
  seed + public non-registry repos)
- `deploy/` — deployment and maintenance scripts (see below)
- `SPEC.md` — the full devlog design this service implements

## run it

requires Go 1.23+. two environment variables are mandatory; the
service refuses to start without them:

```bash
export GITHUB_WEBHOOK_SECRET=...   # secret configured on the GitHub webhooks
export DISCORD_BOT_TOKEN=...       # Discord bot token
export GITLOG_READ_TOKEN=...       # bearer token for /gitlog/events
go run .
# or: go build -o casu-gitlog . && ./casu-gitlog
curl http://127.0.0.1:8024/gitlog/health
```

optional environment variables override the defaults in `main.go`:
listen address (`GITLOG_ADDR`), Discord channel/forum/guild ids
(`GITLOG_FORUM_ID`, `GITLOG_MISC_CHANNEL_ID`, `GITLOG_GUILD_ID`,
`BLOG_CHANNEL_ID`, `JOIN_CHANNEL_ID`), state file paths
(`GITLOG_THREADS_PATH`, `GITLOG_EVENTS_PATH`, `BLOG_STATE_PATH`,
`JOIN_STATE_PATH`, `CONTROL_STATE_PATH`), allowlist sources
(`GITLOG_ALLOWLIST_URL`, `GITLOG_ALLOWLIST_SEED`,
`GITLOG_MISC_REPOS`), blog feed (`BLOG_POSTS_URL`, `BLOG_POLL_SECS`,
minimum 30), and the control endpoint secret (`CONTROL_HMAC_SECRET`).
secrets live in a mode-600 env file on the server, never in git.

tests: `go test ./...`

## deploy / maintenance

production deploys go through the org's internal deployment driver
(a registry-driven deploy tool; this service's registry entry is
`casu-gitlog`). the scripts in `deploy/` are the bootstrap and
maintenance tooling it was built from:

- `deploy/deploy.sh` — build, copy to the server, install the
  systemd unit and Caddy route, health-check
- `deploy/sync-forum-posts.py` — idempotently create/keep the
  per-project forum threads in `#git-log` and `#git-projects`
  (the latter is a discussion forum, one thread per public repo)
- `deploy/register-webhooks.sh` — idempotently register the push
  webhook on every registry + misc repo
- `deploy/sync-misc-repos.py` — refresh `misc-repos.json` (public,
  non-archived, non-fork org repos minus registry repos; private
  repos are never listed)

when repos are added or the registry changes: run
`sync-misc-repos.py`, commit, deploy, then `register-webhooks.sh`.
