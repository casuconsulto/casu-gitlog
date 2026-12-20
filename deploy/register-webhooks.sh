#!/usr/bin/env bash
# register the gitlog push webhook on every registry property repo plus
# every misc repo in misc-repos.json (public non-registry -> #git-misc).
# reads GITHUB_WEBHOOK_SECRET from the box service env (never printed;
# over ssh when run from the vm), repo list from the registry, gh as ozmos343.
# idempotent: a hook with our url is updated in place, never duplicated.
set -euo pipefail
ENV_FILE="${ENV_FILE:-/home/ubuntu/casu-gitlog/.env}"
HOOK_URL="https://api.casuconsulto.click/gitlog/github"
if [ -f "$ENV_FILE" ]; then
  SECRET="$(grep '^GITHUB_WEBHOOK_SECRET=' "$ENV_FILE" | cut -d= -f2-)"
else
  # run from the vm: pull the secret over ssh into this process only,
  # never printed, never written to disk here.
  SECRET="$(ssh -i /home/hatch/.ssh/id_ed25519 -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -o ProxyCommand=none ubuntu@54.204.96.124 "grep '^GITHUB_WEBHOOK_SECRET=' /home/ubuntu/casu-gitlog/.env | cut -d= -f2-")"
fi
[ -n "$SECRET" ] || { echo "no GITHUB_WEBHOOK_SECRET in $ENV_FILE" >&2; exit 1; }
REPOS="$(curl -fsS https://api.casuconsulto.click/registry/projects.json | python3 -c '
import json,re,sys
d=json.load(sys.stdin)
repos=sorted({re.match(r"https://github.com/([^/]+/[^/]+)",p["repo"]["url"]).group(1)
              for p in d["projects"] if p.get("repo") and p["repo"].get("url")})
print("\n".join(repos))')"
# union in misc repos (next to this script's repo root or cwd)
for f in "$(dirname "$0")/../misc-repos.json" "./misc-repos.json" "/home/ubuntu/casu-gitlog/misc-repos.json"; do
  if [ -f "$f" ]; then
    MISC="$(python3 -c 'import json,sys; print("\n".join(json.load(open(sys.argv[1]))))' "$f")"
    REPOS="$(printf '%s\n%s\n' "$REPOS" "$MISC" | sort -u)"
    break
  fi
done
# org move dec 19 2026: registry urls may still say ozmos343; hooks live under casuconsulto now (profile repo excepted)
REPOS="$(printf '%s\n' "$REPOS" | sed 's|^ozmos343/\(.\)|casuconsulto/\1|' | sed 's|^casuconsulto/ozmos343$|ozmos343/ozmos343|' | sort -u)"
echo "registering $(printf '%s\n' "$REPOS" | grep -c .) repos"
for repo in $REPOS; do
  existing="$(gh api "repos/$repo/hooks" --jq ".[] | select(.config.url==\"$HOOK_URL\") | .id" 2>/dev/null || true)"
  payload="$(SECRET="$SECRET" HOOK_URL="$HOOK_URL" python3 -c '
import json,os
print(json.dumps({"name":"web","active":True,"events":["push"],
  "config":{"url":os.environ["HOOK_URL"],"content_type":"json",
            "secret":os.environ["SECRET"],"insecure_ssl":"0"}}))')"
  if [ -n "$existing" ]; then
    echo "$payload" | gh api -X PATCH "repos/$repo/hooks/$existing" --input - >/dev/null \
      && echo "updated  $repo" || echo "FAILED   $repo (update)"
  else
    echo "$payload" | gh api -X POST "repos/$repo/hooks" --input - >/dev/null \
      && echo "hooked   $repo" || echo "FAILED   $repo (create)"
  fi
done
