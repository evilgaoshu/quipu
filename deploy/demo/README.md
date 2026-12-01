# Public Demo Deployment (`demo.quipumem.com`)

Reproducible seed script, configuration, systemd units, hourly reset timer, and
nginx vhost template for the public Quipu demo instance.

## Architecture

- **Isolation**: runs under its own system user (`quipu-demo`), binary
  (`/usr/local/bin/quipu-demo`), config (`/etc/quipu-demo/config.toml`), data
  directory (`/var/lib/quipu-demo`), and loopback port (`127.0.0.1:7741`),
  completely isolated from any production Quipu service on the same host.
- **FTS5-only**: no `[llm]` or `[embedding]` provider is configured, so the demo
  never makes external model calls or stores provider API keys.
- **Synthetic seed data**: `seed.sh` builds a fresh database exclusively through
  the public CLI and REST `/v1` API with fictional project `aurora-payments`,
  shared team project `platform-standards`, human-confirmed and agent-written
  memories, version history, memory relations, pending reviews, and synthetic
  hook sessions with injection logs and transcript hits.
- **Hourly reset**: `quipu-demo-reset.timer` invokes `reset.sh` every hour to
  stop `quipu-demo.service`, restore `/var/lib/quipu-demo/seed/quipu.db`, and
  verify `/healthz`. Snapshots older than 20 hours are regenerated first, so
  seeded timestamps stay inside the Stats page's default 30-day window.
- **Client IP & TLS**: nginx terminates TLS (Let's Encrypt via `acme.sh`
  webroot, Cloudflare SSL/TLS **Full (strict)**), resolves `CF-Connecting-IP`
  only from Cloudflare's published IP ranges, and Quipu trusts loopback plus
  Cloudflare CIDRs in `server.trusted_proxies` so rate limits apply per client
  IP.

## Initial Deployment

1. **Create user and directories**:
   ```bash
   useradd --system --no-create-home --shell /usr/sbin/nologin quipu-demo
   install -d -m 0700 -o quipu-demo -g quipu-demo /var/lib/quipu-demo
   install -d -m 0750 -o root -g quipu-demo /var/lib/quipu-demo/seed /etc/quipu-demo
   ```

2. **Generate a random admin password** (never commit or log it):
   ```bash
   install -d -m 0700 /root/.config/quipu
   umask 077
   printf 'QUIPU_ADMIN_PASSWORD=%s\n' "$(openssl rand -base64 24)" > /root/.config/quipu/demo-admin.env
   chmod 600 /root/.config/quipu/demo-admin.env
   ```

3. **Install the binary and seed the snapshot**:
   ```bash
   # Build with Web UI embedded (internal/webui/dist must already be built):
   CGO_ENABLED=0 go build -o /usr/local/bin/quipu-demo ./cmd/quipu

   QUIPU_ADMIN_PASSWORD_FILE=/root/.config/quipu/demo-admin.env \
     ./deploy/demo/seed.sh /usr/local/bin/quipu-demo /var/lib/quipu-demo/seed
   chown root:quipu-demo /var/lib/quipu-demo/seed/quipu.db
   chmod 0640 /var/lib/quipu-demo/seed/quipu.db

   cp /var/lib/quipu-demo/seed/quipu.db /var/lib/quipu-demo/quipu.db
   chown quipu-demo:quipu-demo /var/lib/quipu-demo/quipu.db
   chmod 0600 /var/lib/quipu-demo/quipu.db
   ```

4. **Install config, reset script, and systemd units**:
   ```bash
   install -m 0640 -o root -g quipu-demo deploy/demo/config.toml.example /etc/quipu-demo/config.toml
   install -m 0755 deploy/demo/reset.sh /usr/local/sbin/quipu-demo-reset.sh
   # reset.sh regenerates the snapshot with this script once it is older than
   # 20 hours, so the Stats page's 30-day window never goes empty.
   install -D -m 0755 deploy/demo/seed.sh /usr/local/share/quipu-demo/seed.sh
   install -m 0644 deploy/demo/quipu-demo.service /etc/systemd/system/
   install -m 0644 deploy/demo/quipu-demo-reset.service /etc/systemd/system/
   install -m 0644 deploy/demo/quipu-demo-reset.timer /etc/systemd/system/
   systemctl daemon-reload
   systemctl enable --now quipu-demo.service quipu-demo-reset.timer
   ```

5. **Provision TLS certificate and nginx vhost**:
   - Create webroot `/www/wwwroot/demo.quipumem.com` and cert dir `/www/server/panel/vhost/cert/demo.quipumem.com`.
   - Start with an HTTP-only vhost serving `/.well-known/acme-challenge/`, validate with `nginx -t`, reload, and issue the certificate via `acme.sh --issue -d demo.quipumem.com -w /www/wwwroot/demo.quipumem.com` and `--install-cert`.
   - Install `deploy/demo/nginx-demo.quipumem.com.conf`, run `nginx -t`, and reload nginx.

6. **Verify reset**:
   ```bash
   systemctl start quipu-demo-reset.service
   curl -fsS http://127.0.0.1:7741/healthz
   ```

## Post-Release Switchover

Once a tagged release containing demo mode is published:

1. Download the verified release tarball from GitHub Releases and replace
   `/usr/local/bin/quipu-demo` atomically.
2. Regenerate the seed snapshot with the release binary so the schema version
   and `/healthz` version stamp match the release:
   ```bash
   QUIPU_ADMIN_PASSWORD_FILE=/root/.config/quipu/demo-admin.env \
     ./deploy/demo/seed.sh /usr/local/bin/quipu-demo /var/lib/quipu-demo/seed
   chown root:quipu-demo /var/lib/quipu-demo/seed/quipu.db
   chmod 0640 /var/lib/quipu-demo/seed/quipu.db
   systemctl start quipu-demo-reset.service
   ```
3. Verify `https://demo.quipumem.com/healthz` reports the release version and
   `quipu-demo-reset.timer` remains active.
