#!/usr/bin/env bash
# deploy casu-gitlog to ec2: build, ship, systemd, caddy handle, health.
# env file on the box is assembled separately (secrets never transit chat/git).
set -euo pipefail
cd "$(dirname "$0")/.."
GO="${GO:-$HOME/workspace/go-toolchain/go/bin/go}"
SSH=(ssh -i /home/hatch/.ssh/id_ed25519 -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -o ProxyCommand=none)
SCP=(scp -i /home/hatch/.ssh/id_ed25519 -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -o ProxyCommand=none)
BOX=ubuntu@54.204.96.124
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 "$GO" build -o /tmp/casu-gitlog-bin .
"${SSH[@]}" "$BOX" 'mkdir -p /home/ubuntu/casu-gitlog'
"${SCP[@]}" /tmp/casu-gitlog-bin "$BOX:/home/ubuntu/casu-gitlog/casu-gitlog.new"
"${SCP[@]}" allowlist-seed.json misc-repos.json deploy/register-webhooks.sh "$BOX:/home/ubuntu/casu-gitlog/"
"${SSH[@]}" "$BOX" 'chmod +x /home/ubuntu/casu-gitlog/register-webhooks.sh && mv /home/ubuntu/casu-gitlog/casu-gitlog.new /home/ubuntu/casu-gitlog/casu-gitlog'
"${SCP[@]}" deploy/casu-gitlog.service "$BOX:/tmp/casu-gitlog.service"
"${SSH[@]}" "$BOX" 'sudo cp /tmp/casu-gitlog.service /etc/systemd/system/casu-gitlog.service && sudo systemctl daemon-reload && sudo systemctl enable --now casu-gitlog && sudo systemctl restart casu-gitlog'
# caddy handle (idempotent)
"${SSH[@]}" "$BOX" 'sudo grep -q "handle /gitlog" /etc/caddy/Caddyfile || sudo python3 - <<PY
import pathlib, time
p = pathlib.Path("/etc/caddy/Caddyfile"); t = p.read_text()
block = "\n\t# gitlog receiver (dec 14, 2026) - github push webhooks for #gitlog, backend :8024. no prefix strip.\n\thandle /gitlog* {\n\t\treverse_proxy 127.0.0.1:8024\n\t}\n"
anchor = "\thandle /blog* {"
assert anchor in t
pathlib.Path(f"/etc/caddy/Caddyfile.bak-{int(time.time())}").write_text(t)
p.write_text(t.replace(anchor, block + "\n" + anchor, 1))
PY
sudo caddy validate --config /etc/caddy/Caddyfile >/dev/null && sudo systemctl reload caddy'
curl -fsS https://api.casuconsulto.click/gitlog/health; echo
