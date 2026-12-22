# casu-gitlog — history / design notes

material moved out of the README in the newcomer readme pass; the
full original design is in [../SPEC.md](../SPEC.md).

- the devlog is deliberately two-variant: `#git-log` (forum, one post
  per registry/property repo) gets every push as it lands;
  `#git-misc` (flat text channel) gets every push from public
  non-registry repos — added dec 14, 2026 after the `specs` repo
  turned out to be a noticed gap in coverage; `#git-projects`
  (forum, one post per public repo) is source-side discussion;
  `#devlog` gets semantic summaries batched from the recorded events.
- blog feed poller (dec 14, 2026): polls the public blog
  `posts.json` (published only) every 2 min and announces each new
  slug once in `#blog`, oldest first; state `blog-announced.json`
  (mode 600) beside the binary, first run backfills. edits/republish
  never repost.
- join hailer (dec 14, 2026): `#welcome` is read-only and the guild
  system channel; Discord prints a join system message there per
  join and this polls it every 2 min, posts "hail the new flesh —
  @user just joined…" (humans pinged, bots hailed unpinged), deletes
  the stock system message. member-list polling is 403 without the
  privileged GUILD_MEMBERS intent, hence system messages. state
  `join-hailer.json` (mode 600) is a message cursor; first run seeds
  at the latest message so existing members aren't hailed, rejoin
  hails again.
- deploy route: the deployment driver's registry entry `casu-gitlog`
  (service channel) was encoded dec 20, 2026; the driver route is
  the sanctioned one and `deploy/deploy.sh` is the historical
  bootstrap it encoded.
