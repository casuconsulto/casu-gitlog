#!/usr/bin/env python3
"""refresh misc-repos.json: public, non-archived, non-fork casuconsulto repos
that are NOT registry properties. those route to flat #git-misc; registry
repos route to their #git-log forum post. private/archived/fork repos are
never listed (fail-closed: unlisted repos get 403 from the receiver).

usage: sync-misc-repos.py [--dry-run]
then: deploy/deploy.sh (ships misc-repos.json) + deploy/register-webhooks.sh
(hooks registry + misc repos, idempotent).
"""
import json, re, subprocess, sys, urllib.request

dry = "--dry-run" in sys.argv
repos = json.loads(subprocess.run(
    ["gh", "repo", "list", "casuconsulto", "--limit", "200",
     "--json", "nameWithOwner,visibility,isArchived,isFork"],
    capture_output=True, text=True, check=True).stdout)
eligible = {r["nameWithOwner"] for r in repos
            if r["visibility"] == "PUBLIC" and not r["isArchived"] and not r["isFork"]}
reg = json.load(urllib.request.urlopen(
    "https://api.casuconsulto.click/registry/projects.json"))
registry = set()
for p in reg["projects"]:
    url = (p.get("repo") or {}).get("url") or ""
    m = re.match(r"https://github.com/([^/]+/[^/]+)", url)
    if m:
        registry.add(m.group(1))
misc = sorted(eligible - registry)
print(f"eligible {len(eligible)} registry {len(registry)} misc {len(misc)}")
if dry:
    print("\n".join(misc))
else:
    with open("misc-repos.json", "w") as f:
        json.dump(misc, f, indent=1)
        f.write("\n")
    print("wrote misc-repos.json")
