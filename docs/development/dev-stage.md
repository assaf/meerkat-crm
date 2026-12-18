---
title: Dev stage
parent: Development
nav_order: 5
---

# Dev stage

A local stack that runs the image built from your checkout next to the services it integrates with. Use it to try a change the way users run it. It holds made-up data only.

| Service | Address | Login |
|---|---|---|
| Meerkat (all-in-one image) | <http://localhost:7400> | `dev` |
| Baikal (CardDAV and CalDAV) | <http://localhost:8800>, admin at `/admin/` | `dev`, admin user `admin` |
| Mailpit (catches outgoing mail) | <http://localhost:8825> | none |

Every login uses the public test password `Stage-Only-Passw0rd!`. Ports are bound to `127.0.0.1`, so other devices cannot reach the stage.

## Set up

You need Docker with Compose 2.17 or newer, `make`, and 10 GB of free disk space. Go, Node and Python are not needed.

```bash
make stage-doctor   # check this machine
make stage-up       # build and start; the first build takes several minutes
make stage-seed     # add test data and run a contact sync
```

To change ports or the password, `cp dev/.env.example dev/.env` and edit it. A changed `STAGE_USER` or `STAGE_PASSWORD` needs `make stage-reset` first.

## Daily use

- After a code change: `make stage-up` rebuilds and restarts Meerkat. Migrations run on startup.
- `make stage-logs` follows all logs.
- `make stage-down` stops the stage and keeps its data; `make stage-reset` deletes it.

## Check that it works

`make stage-seed` ends with `seeded`. It can be run again at any time. Then:

1. Sign in to Meerkat. There are four contacts: two created in Meerkat (Mira, Milo) and two pulled from Baikal (Berta, Bruno).
2. Under Settings → Data, the CardDAV connection shows a successful sync and the calendar subscription is listed. Sync the calendar there to import its event.
3. Add a contact in Meerkat, sync again, and it appears in Baikal. `make stage-seed` also runs a contact sync.

## Addresses inside and outside the stage

Meerkat reaches Baikal by its service name. Enter these URLs in Meerkat's settings:

- Contacts: `http://baikal/dav.php/`
- Calendar: `http://baikal/dav.php/calendars/dev/default/`

A backend started natively with `go run main.go` uses `http://localhost:8800/dav.php/` instead. Set `CARDDAV_ENABLED=true` in `backend/my_environment.env` if it should also serve CardDAV.

## How it is built

- [dev/compose.yml](../../dev/compose.yml): services and defaults
- [dev/baikal/provision.php](../../dev/baikal/provision.php): creates Baikal's config, user, address book and calendar, replacing the web installer
- [dev/seed/seed.py](../../dev/seed/seed.py): test data and Meerkat's connections

The stage is separate from the E2E stack in `docker-compose.test.yml`. Never point the E2E suite at it.

Not covered yet: HTTPS and access from an iPhone, and Immich.
