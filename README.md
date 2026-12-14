# casu-gitlog

the programmatic half of the two-variant devlog for the casuconsulto.click
discord. `#git-log` (forum, one post per property repo) gets every push as
it lands, in that project's post; `#git-projects` (forum, one post per
public repo) is source-side discussion; `#devlog` gets semantic summaries
tacitus batches from those events.
full design + semantic process: [SPEC.md](SPEC.md).

go stdlib only. ec2 loopback 127.0.0.1:8024 behind caddy at
`api.casuconsulto.click/gitlog*`.

- `POST /gitlog/github` — github webhook receiver (hmac-verified, push only,
  registry allowlist, delivery dedupe, one formatted message per push)
- `GET /gitlog/health` — public, content-free
- `GET /gitlog/events?limit=N` — bearer-gated event store read (semantic layer)
- blog feed poller (dec 14, 2026): polls the public blog `posts.json`
  (published only) every 2 min and announces each new slug once in
  `#blog`, oldest first; state `blog-announced.json` (mode 600) beside
  the binary, first run backfills. edits/republish never repost.
- join hailer (dec 14, 2026): `#welcome` is read-only and the guild
  system channel; discord prints a join system message there per join
  and this polls it every 2 min, posts "hail the new flesh — @user
  just joined… seems sus." (humans pinged, bots hailed unpinged), deletes the
  stock system message. member-list polling is 403 without the
  privileged GUILD_MEMBERS intent, hence system messages. state
  `join-hailer.json` (mode 600) is a message cursor; first run seeds
  at the latest message so existing members aren't hailed, rejoin
  hails again.

env (mode 600 on the box, never in git): `GITHUB_WEBHOOK_SECRET`,
`DISCORD_BOT_TOKEN`, `GITLOG_READ_TOKEN`, optional `GITLOG_ADDR`,
`GITLOG_FORUM_ID`, `GITLOG_GUILD_ID`, `GITLOG_THREADS_PATH`, `GITLOG_EVENTS_PATH`, `GITLOG_ALLOWLIST_URL`,
`GITLOG_ALLOWLIST_SEED`, optional `BLOG_CHANNEL_ID`, `BLOG_POSTS_URL`,
`BLOG_STATE_PATH`, `BLOG_POLL_SECS`, `JOIN_CHANNEL_ID`, `JOIN_STATE_PATH`
(defaults in code).

deploy: `deploy/deploy.sh` (build, scp, systemd, caddy handle, health check).
forum posts: `deploy/sync-forum-posts.py` seeds/keeps #git-projects +
#git-log posts idempotently (token via env or --env-file, never printed).
webhooks: `deploy/register-webhooks.sh` runs on the box (reads the secret from
the service env, repo list from the registry) and idempotently registers the
push webhook on every property repo. re-run it when the registry grows.

owed: deploy-budget registry entry (slug not invented).
