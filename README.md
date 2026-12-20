# casu-gitlog

the programmatic half of the two-variant devlog for the casuconsulto.click
discord. `#git-log` (forum, one post per property repo) gets every push as
it lands, in that project's post; `#git-misc` (flat text channel) gets
every push from public non-registry repos (oz dec 14 ~13:27 cst — specs
was the noticed gap); `#git-projects` (forum, one post per
public repo) is source-side discussion; `#devlog` gets semantic summaries
tacitus batches from those events.
full design + semantic process: [SPEC.md](SPEC.md).

go stdlib only. ec2 loopback 127.0.0.1:8024 behind caddy at
`api.casuconsulto.click/gitlog*`.

- `POST /gitlog/github` — github webhook receiver (hmac-verified, push only,
  registry+misc allowlist, delivery dedupe, one formatted message per push)
- `GET /gitlog/health` — public, content-free
- `GET /gitlog/events?limit=N` — bearer-gated event store read (semantic layer)
- blog feed poller (dec 14, 2026): polls the public blog `posts.json`
  (published only) every 2 min and announces each new slug once in
  `#blog`, oldest first; state `blog-announced.json` (mode 600) beside
  the binary, first run backfills. edits/republish never repost.
- join hailer (dec 14, 2026): `#welcome` is read-only and the guild
  system channel; discord prints a join system message there per join
  and this polls it every 2 min, posts "hail the new flesh — @user
  just joined…" (humans pinged, bots hailed unpinged), deletes the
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

deploy: driver service channel via deploy-budget registry entry `casu-gitlog`; `deploy/deploy.sh` (build, scp, systemd, caddy handle, health check) is the bootstrap it encoded.
forum posts: `deploy/sync-forum-posts.py` seeds/keeps #git-projects +
#git-log posts idempotently (token via env or --env-file, never printed).
webhooks: `deploy/register-webhooks.sh` (reads the secret from the service
env, repo list = registry ∪ `misc-repos.json`) idempotently registers the
push webhook on every property + misc repo. when repos/registry change:
`deploy/sync-misc-repos.py` (refreshes `misc-repos.json` = public
non-archived non-fork repos minus registry; private never listed),
commit, `deploy/deploy.sh`, then `deploy/register-webhooks.sh`.

registry: deploy-budget entry `casu-gitlog` (service channel, encoded dec 20 2026); driver route is sanctioned, `deploy/deploy.sh` is the historical bootstrap.
