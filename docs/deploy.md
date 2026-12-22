# Deploying to a VPS

Runbook for running the API, the worker and the web GUI on a single Linux host
(an EC2 instance, for example) with Docker Compose v2. Two compose files are
combined:

- `docker-compose.prod.yml`: nginx, server, worker, migrations, MySQL, Redis, RabbitMQ.
- `docker-compose.gui.yml`: adds the GUI container and its nginx site.

The GUI lives in its own repository,
[shorten-link-gui](https://github.com/SyDuc7421/shorten-link-gui). You don't
clone it on the host; only its Docker Hub image is used. It gets its own
hostname because the API already owns `/{code}` at the root of `DOMAIN`, which
would clash with GUI pages such as `/login`. Only nginx is exposed (ports 80 and 443); MySQL, Redis and RabbitMQ
stay on the internal Docker network.

## 1. Host, hostnames and GUI image

**Host.** Use an x86_64 instance: CI builds the server and worker for
linux/amd64 only, so ARM types such as `t4g` won't run them. On EC2, attach an
Elastic IP so the address survives a stop/start, and open ports 80 and 443 to
everyone and 22 to your own IP only. Install Docker with Compose v2, `git` and
`make`.

**Hostnames.** You need two, both pointing at the host. Without a domain of
your own, create two free subdomains at [DuckDNS](https://www.duckdns.org) and
set both to the Elastic IP. This page uses `myshort.duckdns.org` (API and short
links) and `myshort-app.duckdns.org` (GUI). With an Elastic IP you don't need
the DuckDNS update script. Changing `DOMAIN` later breaks short links you have
already shared.

**GUI image.** Next.js writes `NEXT_PUBLIC_*` into the JavaScript at build
time, so setting them on the host has no effect. In the GUI repository, under
Settings → Secrets and variables → Actions → Variables, set these, then re-run
CI on `master`:

| Variable | Value |
|---|---|
| `NEXT_PUBLIC_APP_URL` | `https://myshort-app.duckdns.org` |
| `NEXT_PUBLIC_API_URL` | `https://myshort.duckdns.org` |

## 2. First-time setup

```bash
git clone <repo> shorten-link && cd shorten-link
cp .env.example .env
```

Edit `.env`:

| Variable | Set to |
|---|---|
| `COMPOSE_FILE` | Uncomment it. Plain `docker compose` then uses both files. Don't pass `-f docker-compose.prod.yml` by hand: that overrides it and recreates nginx without the GUI site |
| `IMAGE_PREFIX` | `april24/shortlink` (the images CI pushes) |
| `IMAGE_TAG` | `latest`, or a full commit SHA to pin a version |
| `GUI_IMAGE` | `april24/shorten-link-gui:latest`, or `:sha-<short SHA>` to pin a version |
| `DOMAIN` | API hostname, e.g. `myshort.duckdns.org` |
| `GUI_DOMAIN` | GUI hostname, e.g. `myshort-app.duckdns.org` |
| `BASE_URL` | `https://<DOMAIN>` |
| `ALLOWED_ORIGINS` | `https://<GUI_DOMAIN>`. The browser calls the API from the GUI's origin, so a wrong value here blocks every GUI request |
| `MYSQL_ROOT_PASSWORD`, `MYSQL_PASSWORD` | Long random values. **Avoid** `@ : / ? # %` in `MYSQL_PASSWORD` (the migrate URL does not escape them) |
| `REDIS_PASSWORD`, `RABBITMQ_PASSWORD` | Long random values. Avoid the same characters in `RABBITMQ_PASSWORD`, which also goes into a URL |
| `NODE_ID` | `1` (must differ per server instance if you ever run more than one) |
| `PASSWORD_RESET_URL` | `https://<GUI_DOMAIN>/reset-password` (the page the reset email links to) |
| `SMTP_HOST`, `SMTP_PORT` | Your provider's SMTP relay, usually port `587` (STARTTLS). Required in production: with it empty the server refuses to start unless `PASSWORD_RESET_URL` is on localhost |
| `SMTP_USERNAME`, `SMTP_PASSWORD` | SMTP credentials from the provider. Write the password without spaces: `.env` is also read by the shell below |
| `SMTP_FROM` | A sender address your provider has verified. With your own domain, set up SPF/DKIM or mail lands in spam. On DuckDNS you can't set those up fully, so don't send from it; use an address the provider vouches for, such as your own Gmail address with Gmail SMTP |

`MYSQL_HOST`, `REDIS_ADDR`, `RABBITMQ_URL` and the `JWT_*` paths are
overridden by the compose file. You don't need to change them.

Generate the JWT keys. The containers run as uid 65532, so the files must be
readable by that user:

```bash
make keys
chmod 644 keys/public.pem
chmod 640 keys/private.pem && sudo chown :65532 keys/private.pem
```

## 3. TLS certificate (once)

nginx cannot start without a certificate, so issue the first one with certbot
in standalone mode while nothing listens on port 80. One certificate covers
both hostnames. `DOMAIN` must come first, because certbot names the directory
nginx reads after the first one:

```bash
set -a && . ./.env && set +a      # exports DOMAIN and GUI_DOMAIN for the commands below
docker compose run --rm -p 80:80 certbot \
  certonly --standalone -d "$DOMAIN" -d "$GUI_DOMAIN" --agree-tos -m you@example.com --non-interactive
```

## 4. Start

```bash
docker compose pull
docker compose up -d --no-build --wait
curl https://$DOMAIN/healthz     # {"mysql":"ok","rabbitmq":"ok","redis":"ok"}
```

Then open `https://<GUI_DOMAIN>` and sign up. If the page loads but every action
fails, check `ALLOWED_ORIGINS` and the URLs the GUI image was built with (step 1).

Startup order is handled by compose: MySQL, Redis and RabbitMQ become healthy →
`migrate` applies `deploy/migrations` and exits → `server` and `worker` start → nginx. The
GUI container starts on its own, also before nginx.

### First admin

Create the admin account from the VPS. There is no API for this on purpose:
nobody can become admin over HTTP. The password is read from the
`ADMIN_PASSWORD` environment variable, not from the command line, so it stays
out of shell history and the process list:

```bash
read -rs ADMIN_PASSWORD && export ADMIN_PASSWORD   # type it, nothing is echoed
docker compose run --rm --no-deps -e ADMIN_PASSWORD server admin create you@example.com
# created admin you@example.com
unset ADMIN_PASSWORD
```

If the account already exists (for example you registered through the app),
`create` only grants the role and keeps its password; `ADMIN_PASSWORD` is then
not needed. `admin grant <email>` does the same for an existing account, and
`admin revoke <email>` takes the role away. Both are recorded in `audit_log`
with `user_id = 0`. The change applies on the user's next request; they do not
need to log in again.

## 5. Routine operations

| Task | Command |
|---|---|
| Deploy a new version (after CI has pushed the images) | `git pull && docker compose pull && docker compose up -d --no-build --wait && docker compose restart nginx` |
| Logs | `docker compose logs -f server worker gui` |
| Renew TLS (cron, daily) | `docker compose run --rm certbot renew --webroot -w /var/www/certbot && docker compose exec nginx nginx -s reload` |
| Run migrations only | `docker compose run --rm migrate` |
| Create / grant / revoke admin | `docker compose run --rm --no-deps [-e ADMIN_PASSWORD] server admin create\|grant\|revoke <email>` |
| MySQL shell | `docker compose exec mysql mysql -u root -p` |
| Roll back | Set `IMAGE_TAG` (or `GUI_IMAGE`) in `.env` to the previous version, then `docker compose pull && docker compose up -d --no-build --wait && docker compose restart nginx`. Leave the checkout as it is: `migrate` fails if the database is at a version whose file is missing (down-migrations are manual) |

nginx is restarted after each deploy because it looks up container addresses
only when it starts. A recreated container can get a new address, and nginx
would answer 502 until then.

## 6. Not covered yet

These are tracked in [spec.md §5](spec.md#5-path-to-production-prioritized):

- **Backups.** Data lives in the `mysql-data`, `redis-data` and `rabbitmq-data`
  volumes. Schedule `mysqldump` off the host before launch.
- **Observability.** Metrics, logs, dashboards and alerts run locally only
  for now (`make observe`, see [observability.md](observability.md)). The VPS
  stack does not include Prometheus, Loki or Grafana yet; what it needs
  (Grafana behind nginx with TLS, an alert receiver, `env="prod"` labels) is in
  design §9 of [the observability design](superpowers/specs/2026-11-20-observability-design.md#9-path-to-the-vps-not-built-now-design-must-allow-it).
- **Healthchecks for server/worker/GUI containers.** The distroless server and worker
  images have no shell, and the GUI image defines no healthcheck;
  rely on `/healthz` through nginx and on `restart: unless-stopped`.
