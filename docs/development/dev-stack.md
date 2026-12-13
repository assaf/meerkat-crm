---
title: Dev stage (Docker)
parent: Development
nav_order: 6
---

# Dev stage: Meerkat and its integrations in Docker

`docker-compose.dev.yml` runs Meerkat, built from your working tree with the production
`Dockerfile`, together with the servers it talks to, in one Docker network. Each server
is set up and seeded automatically, so integrations can be tried without clicking
through install wizards first.

```bash
make dev-up                                    # Meerkat + Mailpit + Baikal + Radicale
make dev-up PROFILES="carddav nextcloud immich" # more servers
make dev-down                                  # stop, keep data
make dev-reset                                 # stop and delete all data
```

`make dev-up` rebuilds the image, starts the services, waits until they are healthy and
runs `scripts/dev-stack/seed.sh`. Run `make dev-up` again after changing code. The seed
is idempotent, so it leaves existing data alone.

The stack is throwaway. Every password and key in it is fixed and public, so never put
real data in it, and never expose it beyond your machine except through the tunnel
described below, with dev data only.

## What runs

| Service | Profile | From your machine | From Meerkat (type this in Settings) | Login |
|---|---|---|---|---|
| Meerkat | always | http://localhost:7400 | | `demo` / `test_12345` |
| Mailpit (all mail Meerkat sends) | always | http://localhost:7425 | | |
| Fixtures (.ics feed, Monica API) | always | | `http://fixtures/calendar.ics`, `http://fixtures/` | |
| Baikal | `carddav` | http://localhost:7401 (admin UI: `admin` / `admin`) | `http://baikal/dav.php` | `testuser` / `testpass` |
| Radicale | `carddav` | http://localhost:7402 | `http://radicale:5232/` | `testuser` / `testpass` |
| Nextcloud | `nextcloud` | http://localhost:7403 | `http://nextcloud/remote.php/dav` | `testuser` / `testpass` |
| Immich | `immich` | http://localhost:7404 | `http://immich-server:2283` | `admin@example.com` / `testpass` |
| Cloudflare quick tunnel | `tunnel` | `make dev-tunnel-url` | | |

The ports are in the 74xx range, so the stack runs alongside `yarn start` (7300),
`go run` (8080), `docker-compose.test.yml` and `docker-compose.carddav-test.yml`.

After seeding:

- **Meerkat** has the user `demo` with eight contacts, relationships, notes, activities
  and reminders. It is subscribed to the fixture calendar (one imported event) and, when
  Baikal runs, has a two-way CardDAV connection to Baikal's `default` address book that
  has synced once. Meerkat allows one CardDAV connection per user, so to try Radicale or
  Nextcloud, replace it in Settings, or register a second user.
- **Baikal** is configured without its install wizard by
  `docker/dev-stack/baikal/35-meerkat-dev-bootstrap.sh`, with Basic auth (Meerkat's
  CardDAV client does not speak Digest) and an address book `default`.
- **Radicale** has an address book `/testuser/contacts/`. It implements sync-collection
  REPORT, so it exercises token-based sync and deletion tombstones.
- **Nextcloud** has its own `contacts` address book. Its first boot takes a minute or two.
- **Immich** runs without its machine-learning container, so face and smart search are
  off but uploads, albums and the API work. The seed creates the admin and an API key
  with all permissions, and writes the key to `.dev-stack.env` (gitignored).

To seed a backend started with `go run` instead, run
`MEERKAT_URL=http://localhost:8080 scripts/dev-stack/seed.sh`. It seeds the demo user
and skips the steps that need the compose network.

## Testing with a real phone (iOS Contacts, DAVx5)

A phone needs to reach Meerkat over HTTPS. Use a machine that stays on, such as your
own computer, a home server or a small VPS, and start the tunnel profile:

```bash
make dev-up PROFILES="carddav tunnel"
make dev-tunnel-url        # https://<random>.trycloudflare.com
```

On the iPhone, open **Settings > Contacts > Accounts > Add Account > Other > Add CardDAV
Account**, enter that host as the server and `demo` / `test_12345`. iOS finds the
address book through `/.well-known/carddav`. See [CardDAV Sync](../carddav.md) for
Android.

The quick tunnel needs no Cloudflare account. Its URL changes on every start, so the
phone account has to be edited after a restart, and anyone who has the URL can reach
this Meerkat. For an address that stays the same, put the stack behind Tailscale
(`tailscale serve 7400`) or a named Cloudflare tunnel instead.

## Claude Code cloud sessions

The stack also runs in a Claude Code cloud session, which lets Claude run integration
work against real servers. That session's environment needs:

- `dockerd` started (the environment's setup script does this)
- `pkg-containers.githubusercontent.com` (GHCR images, Immich) and
  `dl-cdn.alpinelinux.org` (Alpine packages during the image build) in its allowed hosts

Outbound HTTPS there goes through a TLS-intercepting proxy that containers do not trust.
`scripts/dev-stack/build-image.sh` detects it and builds a temporary copy of the
`Dockerfile` that trusts the proxy's CA. It works the same behind a corporate proxy with
`DEV_BUILD_CA=/path/to/ca.pem`. The repository's `Dockerfile` is never changed. The
same script builds the E2E image, since `docker compose ... --build` cannot get through
the proxy:

```bash
DEV_IMAGE=meerkat-crm-test:latest scripts/dev-stack/build-image.sh
docker compose -f docker-compose.test.yml up -d --no-build --wait
```

What the cloud session cannot do: it has no public address and is deleted when idle, so
the `tunnel` profile and real phones need one of the machines above. iOS Simulator
testing needs macOS.
