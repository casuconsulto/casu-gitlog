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

env (mode 600 on the box, never in git): `GITHUB_WEBHOOK_SECRET`,
`DISCORD_BOT_TOKEN`, `GITLOG_READ_TOKEN`, optional `GITLOG_ADDR`,
`GITLOG_FORUM_ID`, `GITLOG_GUILD_ID`, `GITLOG_THREADS_PATH`, `GITLOG_EVENTS_PATH`, `GITLOG_ALLOWLIST_URL`,
`GITLOG_ALLOWLIST_SEED`, optional `BLOG_CHANNEL_ID`, `BLOG_POSTS_URL`,
`BLOG_STATE_PATH`, `BLOG_POLL_SECS` (defaults in code).

deploy: `deploy/deploy.sh` (build, scp, systemd, caddy handle, health check).
forum posts: `deploy/sync-forum-posts.py` seeds/keeps #git-projects +
#git-log posts idempotently (token via env or --env-file, never printed).
webhooks: `deploy/register-webhooks.sh` runs on the box (reads the secret from
the service env, repo list from the registry) and idempotently registers the
push webhook on every property repo. re-run it when the registry grows.

owed: deploy-budget registry entry (slug not invented).
