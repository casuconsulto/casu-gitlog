#!/usr/bin/env python3
"""sync forum posts for the git forums in the casuconsulto.click discord.

#git-projects: one post per public, non-archived, non-fork casuconsulto repo
(source-side discussion). #git-log: one post per hooked registry repo
(push history lands in the post via the receiver).

idempotent: existing posts matched by title, only missing ones created.
token from DISCORD_BOT_TOKEN env or --env-file (never printed).

usage: sync-forum-posts.py [--dry-run] [--env-file PATH]
"""
import argparse, json, os, subprocess, sys, time, urllib.request, urllib.error

GUILD = "1581939894119301251"
GIT_LOG_FORUM = "1581952424409702472"
GIT_PROJECTS_FORUM = "1581952444353486899"
REGISTRY = "https://api.casuconsulto.click/registry/projects.json"
API = "https://discord.com/api/v10"

def http(method, path, token, body=None):
    for attempt in range(5):
        req = urllib.request.Request(API + path, method=method,
            data=json.dumps(body).encode() if body else None,
            headers={"Authorization": "Bot " + token,
                     "Content-Type": "application/json",
                     "User-Agent": "casu-gitlog-sync (https://casuconsulto.click, 1.0)"})
        try:
            with urllib.request.urlopen(req) as r:
                return json.loads(r.read() or b"{}")
        except urllib.error.HTTPError as e:
            if e.code == 429:
                wait = json.loads(e.read()).get("retry_after", 2)
                time.sleep(wait + 0.5); continue
            raise
    raise RuntimeError("rate limited repeatedly: " + path)

def existing_posts(forum, token):
    titles = {}
    active = http("GET", f"/guilds/{GUILD}/threads/active", token)
    for t in active.get("threads", []):
        if t.get("parent_id") == forum:
            titles[t["name"].lower()] = t["id"]
    before = None
    while True:
        path = f"/channels/{forum}/threads/archived/public?limit=100"
        if before: path += "&before=" + before
        page = http("GET", path, token)
        threads = page.get("threads", [])
        for t in threads:
            titles[t["name"].lower()] = t["id"]
        if not page.get("has_more") or not threads: break
        before = threads[-1]["thread_metadata"]["archive_timestamp"]
    return titles

def create_post(forum, title, content, token, dry):
    if dry:
        print(f"  would create: {title}"); return None
    d = http("POST", f"/channels/{forum}/threads", token,
             {"name": title[:100], "auto_archive_duration": 10080,
              "message": {"content": content[:2000]}})
    time.sleep(0.6)
    return d["id"]

def registry_by_repo():
    with urllib.request.urlopen(REGISTRY) as r:
        doc = json.loads(r.read())
    out = {}
    for p in doc.get("projects", []):
        repo = (p.get("repo") or {}).get("url", "")
        if "github.com/" in repo:
            out[repo.split("github.com/")[1].strip("/").lower()] = p
    return out

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--dry-run", action="store_true")
    ap.add_argument("--env-file")
    args = ap.parse_args()
    token = os.environ.get("DISCORD_BOT_TOKEN", "")
    if not token and args.env_file:
        for line in open(args.env_file):
            if line.startswith("DISCORD_BOT_TOKEN="):
                token = line.strip().split("=", 1)[1]
    if not token:
        sys.exit("no DISCORD_BOT_TOKEN (env or --env-file)")

    reg = registry_by_repo()

    # --- git-projects: every public non-archived non-fork repo
    repos = json.loads(subprocess.run(
        ["gh", "repo", "list", "casuconsulto", "--limit", "200", "--json",
         "name,description,primaryLanguage,isPrivate,isArchived,isFork,url,homepageUrl"],
        capture_output=True, text=True, check=True).stdout)
    keep = [r for r in repos if not r["isPrivate"] and not r["isArchived"] and not r["isFork"]]
    print(f"git-projects: {len(keep)} repos "
          f"({sum(r['isPrivate'] for r in repos)} private, "
          f"{sum(r['isArchived'] for r in repos)} archived, "
          f"{sum(r['isFork'] for r in repos)} fork excluded)")
    have = existing_posts(GIT_PROJECTS_FORUM, token)
    created = 0
    for r in sorted(keep, key=lambda x: x["name"].lower()):
        if r["name"].lower() in have: continue
        lines = [f"**{r['name']}** — source-side discussion for this repo."]
        if r.get("description"): lines.append(r["description"])
        lines.append(r["url"])
        lang = (r.get("primaryLanguage") or {}).get("name")
        if lang: lines.append(f"language: {lang}")
        p = reg.get(("casuconsulto/" + r["name"]).lower())
        if p and p.get("link"):
            lines.append(f"on the hub: {p['link']}")
        elif r.get("homepageUrl"):
            lines.append(r["homepageUrl"])
        create_post(GIT_PROJECTS_FORUM, r["name"], "\n".join(lines), token, args.dry_run)
        created += 1
    print(f"git-projects: {created} created, {len(keep) - created} already present")

    # --- git-log: one post per hooked registry repo
    seed = json.load(open(os.path.join(os.path.dirname(__file__), "..", "allowlist-seed.json")))
    have = existing_posts(GIT_LOG_FORUM, token)
    created = 0
    mapping = {}
    for full in seed:
        name = full.split("/")[1]
        if name.lower() in have:
            mapping[full.lower()] = have[name.lower()]; continue
        content = (f"**{full}** — push history for this project lands here, "
                   f"one message per push.\nhttps://github.com/{full}")
        tid = create_post(GIT_LOG_FORUM, name, content, token, args.dry_run)
        if tid: mapping[full.lower()] = tid
        created += 1
    print(f"git-log: {created} created, {len(seed) - created} already present")
    if not args.dry_run:
        print("git-log thread mapping:", json.dumps(mapping))

if __name__ == "__main__":
    main()
