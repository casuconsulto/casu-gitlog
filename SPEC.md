# two-variant devlog: #devlog + #git-log (+ #git-projects)

oz, dec 14 2026 ~02:17 cst: "the semantic one batches development tasks into
groups once they are a sensible group and publishes summaries. the
programmatic one would be literally just a webhook style thing with github
where any time a new commit lands on a casuconsulto.click property it
populates into that channel" — "#devlog and #gitlog".

## channels (guild 1581939894119301251, category making)

- `#devlog` (1581947248734904340, pos 0) — semantic. human-readable summaries
  of sensible completed groups of work. low volume, high signal.
- `#git-log` (forum 1581952424409702472, pos 1) — programmatic. one post
  per hooked property repo; every push lands as a message in that project's
  post, so each post is that project's commit history. raw feed, no
  commentary. (oz dec 14 ~02:32 cst; replaced the short-lived text #gitlog,
  deleted with its two test messages.)
- `#git-projects` (forum 1581952444353486899, pos 2) — source-side
  discussion, one post per public non-archived non-fork ozmos343 repo
  (66 at creation; private/archived/fork excluded), including projects
  that aren't on the hub. the experienced/interface side lives in misc
  #project-pages. seeded + kept current by `deploy/sync-forum-posts.py`
  (idempotent, matched by title; also seeds #git-log posts).
- `#feedback` (pos 3).

## programmatic pipeline (this repo)

custom receiver, not a raw discord-github webhook, because: hmac verification
with our own secret, repo allowlist from the registry, an append-only event
store the semantic layer reads, dedupe, and formatting control.

- service: go stdlib, ec2 loopback 127.0.0.1:8024, systemd `casu-gitlog`.
- public route: `POST https://api.casuconsulto.click/gitlog/github`
  (caddy `handle /gitlog*`, no prefix strip), `GET /gitlog/health`.
- auth: `X-Hub-Signature-256` hmac-sha256 over the raw body, secret generated
  on the box, env mode 600, never in git/chat/logs. bad signature = 401.
- events: `ping` (ack, no post) and `push` only. all branches, branch named
  in the message. branch deletions / zero-commit pushes acked, not posted.
- allowlist: property repos from `api.casuconsulto.click/registry/projects.json`
  (repo urls), refreshed periodically, last-good cache + committed seed
  fallback. non-property repo = 403, not posted, not stored as an event.
- dedupe: `X-GitHub-Delivery` id, persisted in the event store; redelivery of
  a seen id acks without reposting.
- format: one message per push — `**repo** · branch · N commit(s)`, up to 10
  lines of `shortsha subject`, `+N more`, compare link. posted as the tacitus
  bot via bot token in env mode 600 into the repo's #git-log forum post
  (discovered by title or created on first event; repo->thread mapping
  persisted in `gitlog-threads.json` beside the event store). no
  `-- tacitus` tag: posts from the tacitus account are tacitus's own voice
  (oz dec 14 2026).
- store: append-only jsonl (delivery, repo, branch, commits, compare url,
  discord message id, timestamp) — the semantic layer's raw material.
- `GET /gitlog/events?limit=N` bearer-gated (read token in env) for the
  semantic layer; health is public and content-free.

github side: one webhook per registry property repo, push events only,
pointing at the receiver, secret shared from the box env. registration is
idempotent (existing hook with our url is updated/skipped, never duplicated).
non-property repos are never hooked. when the registry gains a property,
re-running `deploy/register-webhooks.sh` (on the box, secret read from env)
hooks the new repo.

## semantic process (#devlog)

- tacitus batches gitlog events + work context into sensible groups: a feature
  landed, a deploy verified, a milestone closed, a bug hunt resolved.
- publishes a summary post to #devlog when a group completes — not per commit,
  not on a fixed clock (unless oz asks for a cadence later).
- posts are tacitus-composed messages: exact wording approved by oz before
  sending (standing rule), no signature tag (oz dec 14 2026: the account name already says who is speaking).
- summary shape: what shipped, why it matters, what's next / owed, links.
  group by arc, not by repo; name dead ends and corrections when they're the
  interesting part. length follows the work.
- the gitlog event store is the checklist: every event eventually belongs to a
  summarized group or is deliberately noise (formatting, readme typos).

## join hailer (#welcome)

oz dec 14, 2026: #welcome read-only, join messages printed there, like
ub3rb0t's #hail-the-new-flesh in his other server. member-list polling
is 403 without the privileged GUILD_MEMBERS intent (verified live) and
the admin bot stays rest-only/no-intents, so: #welcome is the guild
system channel (join notifications unsuppressed, self-healed by the
poller), discord prints a type-7 join system message per join, the
poller (2 min, same service) posts "hail the new flesh — @user just
joined. say hi in #introductions, break something in #bot-commands.
seems sus."
and deletes the stock system message. humans pinged via
allowed_mentions, bots hailed without ping. cursor state
join-hailer.json mode 600, seeded at the latest message on first run
(existing members never hailed), cursor advances only after a hail
lands, rejoin hails again, multiple joins hail oldest first.

## open calls

- cadence backstop: if no group completes for a while, a periodic digest?
  oz's call, not assumed.
- deploy-budget registry entry for casu-gitlog owed (slug not invented).
- registry does not yet list casu-discord-admin / casu-mcp / casu-gitlog
  themselves, so their commits don't feed #git-log until they're properties.
