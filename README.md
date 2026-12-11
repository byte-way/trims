<p align="center">
  <a href="https://trims.app">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://github.com/byte-way/trims/raw/main/.github/assets/logo-dark.png">
      <img src=".github/assets/logo-light.png" alt="TRIMS" height="52">
    </picture>
  </a>
</p>

<h3 align="center">Know what every link is worth.</h3>

<p align="center">
  Open-source link management for marketers and agencies.<br>
  Branded short links, QR codes you can change after printing,<br>
  and click analytics that count bots and VPNs apart from people.
  <br><br>
  <a href="https://trims.app"><strong>Try it at trims.app »</strong></a>
</p>

<p align="center">
  <a href="#quick-start"><b>Quick start</b></a> ·
  <a href="#features"><b>Features</b></a> ·
  <a href="#self-hosting"><b>Self-hosting</b></a> ·
  <a href="#api"><b>API</b></a> ·
  <a href="#development"><b>Development</b></a> ·
  <a href="CONTRIBUTING.md"><b>Contributing</b></a>
</p>

<p align="center">
  <a href="LICENSE"><img alt="License: AGPL-3.0" src="https://img.shields.io/badge/license-AGPL--3.0-18181b"></a>
  <a href="https://github.com/byte-way/trims/actions/workflows/server.yml"><img alt="Server CI" src="https://github.com/byte-way/trims/actions/workflows/server.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/byte-way/trims/actions/workflows/web.yml"><img alt="Web CI" src="https://github.com/byte-way/trims/actions/workflows/web.yml/badge.svg?branch=main"></a>
  <a href="#quick-start"><img alt="Self-host with Docker" src="https://img.shields.io/badge/self--host-Docker-2496ED?logo=docker&logoColor=white"></a>
</p>

<br>

<p align="center">
  <img src=".github/assets/demo.gif" alt="A tour of TRIMS: workspace analytics, a new link with routing rules, the links list, styled QR codes and clicks by country" width="100%">
</p>

## Why TRIMS

TRIMS checks every click as it arrives. Bot, VPN and proxy traffic is counted
on its own line, so the numbers you report are real visitors.

- **Your domains, your data.** Links run on your own domains, and every click
  is stored in your own database.
- **Small to run.** One Go server with PostgreSQL and Redis. It starts with
  `docker compose up` and needs no cloud accounts.
- **Open source.** The core is AGPL-3.0. The white-label add-on is kept apart
  in marked `ee` folders.

This is the same code that runs [trims.app](https://trims.app), so you can use
the hosted version, which has a free plan, or run your own copy.

## Features

<table>
  <tr>
    <td width="50%" valign="top">
      <img src=".github/assets/links.png" alt="The links list with branded short links, tags and click counts">
      <p><b>Branded links</b><br>Short links on your own domains, with folders, tags, UTM templates, bulk edits and CSV import, Bitly exports included.</p>
    </td>
    <td width="50%" valign="top">
      <img src=".github/assets/qr-codes.png" alt="QR Studio with style presets and an Instagram-styled QR code">
      <p><b>QR codes you can change</b><br>Style a code, print it, then point it somewhere else at any time. Scans are counted apart from clicks.</p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <img src=".github/assets/geography.png" alt="Clicks by country on a world map, with top countries and cities">
      <p><b>Analytics</b><br>Countries, cities, devices, referrers and a weekday by hour heatmap, with bots, VPNs and proxies kept separate.</p>
    </td>
    <td width="50%" valign="top">
      <img src=".github/assets/insights.png" alt="Link insights with a click timeline, dark social share and performance percentile">
      <p><b>Insights</b><br>7-day click forecasts, spike alerts, dark social and visitor cohorts, worked out from your own clicks.</p>
    </td>
  </tr>
</table>

And also:

- **Routing.** Send visitors to different pages by device, OS, country,
  language or time of day, or split traffic for A/B tests and rotation.
- **Safe links.** Links can expire, ask for a password, or warn visitors when
  the destination looks unsafe.
- **Teams.** Workspaces with roles, audit logs and two-factor sign-in.
- **API and webhooks.** A REST API with scoped tokens, and webhooks for your
  own systems. See [API](#api).
- **Client dashboards.** White-label analytics pages with your logo, colors and
  domain. This part is under a commercial license; see [License](#license).

## How it works

```mermaid
flowchart LR
    V([Visitor]) -->|short link or QR scan| W
    T([Your team]) -->|dashboard| W
    W["web<br>Next.js"] -->|"/api, /auth and short links"| S["server<br>Go"]
    S --> P[(PostgreSQL)]
    S --> R[(Redis)]
    S --> Q["qr<br>Node"]
    S -.->|optional| C[(ClickHouse)]
```

The web app serves the dashboard and forwards API calls and short links to the
Go server, so everything runs on one domain. The server answers redirects from
a Redis cache in front of PostgreSQL, records each click, and runs the
background jobs. Caddy sits in front of it all when you turn on HTTPS.

## Quick start

You need Docker with Compose 2.24 or newer.

```sh
git clone https://github.com/byte-way/trims.git
cd trims
docker compose up -d --build
```

Then open http://localhost:3000 and create an account. These defaults are for
trying TRIMS out: they use development secrets and only listen on localhost.

## Self-hosting

To run it on a server with HTTPS:

```sh
cp .env.example .env    # set DOMAIN, PUBLIC_URL and every secret
docker compose --profile tls up -d --build
```

Point the domain's DNS at the server first. Caddy then gets a certificate for
it. In production the server refuses to start while a secret or the database
password still holds a development value.

`PUBLIC_URL`, `PUBLIC_WS_URL` and `WHITE_LABEL_ENABLED` are built into the web
image, so add `--build` after you change them.

| Part | What runs |
|---|---|
| `web` | the dashboard and marketing site; it forwards `/api`, `/auth` and short links to the server |
| `server` | the Go API, the redirect service and the background jobs |
| `qr` | the Node service that renders styled QR codes |
| `postgres`, `redis` | storage and caches |
| `caddy` | HTTPS, with `--profile tls` |
| `clickhouse` | optional analytics store, with `--profile analytics` and `CLICKHOUSE_DSN` |

Email, Google sign-in, billing and the other optional services are server
settings. Add them to `.env`; `server/.env.production.example` lists them all.

From the repository root, back up the database with
`deploy/backup-postgres.sh` and restore it with
`deploy/restore-postgres.sh BACKUP_FILE`.

### Updating

```sh
deploy/backup-postgres.sh
git pull
docker compose --profile tls up -d --build
```

The server applies new database migrations itself when it starts.

### Plans

Every workspace starts on the Free plan, and paid features such as password
links stay locked until it has a plan. Without Paddle billing, set one from
the database:

```sh
docker compose exec postgres psql -U trims -d trims -c "
  INSERT INTO subscriptions (workspace_id, plan, status)
  SELECT id, 'advanced', 'active' FROM workspaces WHERE slug = 'your-workspace'
  ON CONFLICT (workspace_id)
  DO UPDATE SET plan = 'advanced', status = 'active', current_period_end = NULL;
  UPDATE workspaces SET plan = 'advanced' WHERE slug = 'your-workspace';"
docker compose restart server
```

`advanced` is the top plan; `pro` and `intermediate` are the others.

### Troubleshooting

| What you see | What to do |
|---|---|
| The server exits at start in production | A secret or the database password still has a development value. Set them all in `.env`. |
| A new `PUBLIC_URL` has no effect | It is built into the web image. Run the `up` command again with `--build`. |
| Password links and other paid features stay locked | Give the workspace a plan, as shown in [Plans](#plans). |

## API

Links, tags, domains, folders and campaigns are available over a REST API.
Create a token on the **API tokens** page (`/api-tokens`), then:

```sh
curl -X POST https://links.example.com/api/v1/links \
  -H "Authorization: Bearer $TRIMS_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{ "url": "https://example.com/pricing", "customCode": "pricing" }'
```

The reply is the new link, including its `shortUrl`. Each token has scopes,
such as `links.read` and `links.write`, so an integration gets only what it
needs. The OpenAPI spec is at `/api/v1/openapi.json`, and the full reference is
at `/api-reference` on your install.

## Development

| Tool | Version |
|---|---|
| Go | 1.25 or newer |
| Node.js | 22 |
| Docker Compose | 2.24 or newer |

```sh
docker compose up -d postgres redis

cd server
make env        # creates server/.env from .env.example
make run        # API and redirects on http://localhost:8080

cd web
npm ci
npm run dev     # dashboard on http://localhost:3000
```

### Tests

```sh
cd server && go vet ./... && go test ./...
cd web && npx tsc --noEmit && npm test
```

Tests that need PostgreSQL run when `TRIMS_TEST_DATABASE_URL` points at a
database they may write to. Without it they are skipped.

### Tech stack

- [Go](https://go.dev) with [pgx](https://github.com/jackc/pgx): the API, redirects and background jobs
- [Next.js](https://nextjs.org) and [React](https://react.dev): the dashboard and the website
- [Tailwind CSS](https://tailwindcss.com): styling
- [PostgreSQL](https://www.postgresql.org): the main database
- [Redis](https://redis.io): caching
- [ClickHouse](https://clickhouse.com): optional analytics store
- [Caddy](https://caddyserver.com): HTTPS
- [Paddle](https://www.paddle.com): billing on trims.app, not needed to self-host

### Layout

| Folder | What it is |
|---|---|
| `server/cmd/trims` | the server's entry point |
| `server/internal/app` | HTTP handlers, routes and background workers |
| `server/internal/...` | auth, analytics, billing and the other packages |
| `server/migrations` | PostgreSQL schema, applied in order on start |
| `server/qr-service` | the QR renderer |
| `server/ee` | white-label client dashboards (commercial license) |
| `web/src/app` | Next.js pages; `(ee)` route groups hold the white-label pages |
| `deploy` | the Caddy config and the backup scripts |

## Roadmap

- **Bio Pages**, a link-in-bio and landing page builder, is coming. Its code
  is in `server/internal/bio`, it has no screens yet, and its routes stay off
  unless `BIO_PAGES_ENABLED=true`.
- Revenue tracking from your own site, and one-click integrations (Zapier,
  Slack), are planned.
- On a self-hosted install, custom domains need a proxy that serves those
  hosts as well. The bundled Caddyfile serves only `DOMAIN`.

## Contributing

- [Open an issue](https://github.com/byte-way/trims/issues/new/choose) for a
  bug or an idea.
- For anything bigger than a small fix, say what you plan before you write it.
- Follow [CONTRIBUTING.md](CONTRIBUTING.md) for the checks to run and the
  commit style.

Report security problems privately, as described in [SECURITY.md](SECURITY.md).

## License

About 98% of the code is under the
[GNU Affero General Public License v3.0](LICENSE). The other 2%, the `ee`
folders with the white-label dashboards, is under the TRIMS Commercial
License, and running it in production needs a TRIMS subscription.
[LICENSE](LICENSE) lists the folders and has both texts.
