# cypress

Cypress is the owner's web interface to [Dendrophylax](https://github.com/vysciera/dendrophylax).
It replaces microgarden's Rails UI. It has no database of its own: Dendrophylax
is the source of truth, and Cypress talks to it over its Unix socket API.

- One owner. Registration needs a setup token and closes once the owner exists.
- Passwords use PBKDF2-SHA256 with 600,000 iterations.
- A recovery key is shown once at registration. Using it to reset the password
  rotates the key and signs out every session.
- Sessions are signed cookies carrying a session version, so a reset revokes
  them. Every form has a CSRF token, and login and recovery are rate-limited
  per client IP.
- Server-rendered pages under a strict CSP. The only script is
  `static/app.js` (confirmations and live job progress).
- Every spec edit is read, change, then `PUT` with `If-Match`. If someone else
  saved in between, the change is refused and you are told to reload. Nothing
  is overwritten silently.

## What it does

- Applications: create from a container image, a static-site ZIP or a source
  ZIP (with a Dockerfile). Start, stop, restart, reconcile and remove them.
- Domains: add, remove, enable, disable and choose the primary. Domains under
  the management hostname are refused by Dendrophylax.
- Showcase: one switch per application, off by default. `GET /api/showcase`
  tells anyone the name, slug, address and status (`online`, `offline` or
  `unknown`) of the showcased ones, and nothing else. Flowerpress reads it for
  its application pages. Private applications are left out.
- Environment: set and delete variables, and import a `.env` file. Values that
  look secret can be moved into secrets. Exports leave secret values out.
- Secrets: encrypted at rest by Dendrophylax. Each one is mounted as a file
  under `/run/secrets` or injected as an environment variable.
- Releases: upload, activate, delete and roll back, with version and notes.
- Data: snapshots, restore and reset (reset needs a typed confirmation).
- Logs, runtime status, memory and CPU.
- Clone an application, with or without its secrets.
- Jobs with live progress and cancel. Host cleanup and database backups.

## Configuration

| Variable | Default | |
|---|---|---|
| `CYPRESS_ADDR` | `:8080` | listen address |
| `CYPRESS_DATA_DIR` | `/data` | `owner.json`, `session.key`, upload spool |
| `DENDROPHYLAX_SOCKET` | `/run/dendrophylax/dendrophylax.sock` | API socket |
| `CYPRESS_SETUP_TOKEN` | unset | needed to register the owner (24+ characters) |
| `CYPRESS_SESSION_SECRET` | generated into `session.key` | 32+ bytes |
| `CYPRESS_SESSION_DURATION` | `720h` | |
| `CYPRESS_COOKIE_SECURE` | `true` | set `false` only for plain-HTTP testing |
| `CYPRESS_TRUSTED_PROXIES` | private ranges | CIDRs whose `X-Forwarded-For` is believed |

## Running it

On a host set up by Dendrophylax's `deploy/install-pi.sh`, Cypress runs as the
`cypress` container on the `dendrophylax-proxy` network. Caddy serves it at the
management hostname. To build and run it by hand:

```sh
docker build -t cypress:local .
docker run -d --name cypress --restart unless-stopped \
  --network dendrophylax-proxy \
  --group-add "$(stat -c %g /run/dendrophylax/dendrophylax.sock)" \
  -v /run/dendrophylax:/run/dendrophylax:ro \
  -v /srv/apps/_system/cypress:/data \
  -e CYPRESS_SETUP_TOKEN=... cypress:local
```

The data directory must be writable by uid 65532.

## Development

```sh
go test ./...
CYPRESS_DATA_DIR=./data CYPRESS_COOKIE_SECURE=false DENDROPHYLAX_SOCKET=... go run ./cmd/cypress
```

The tests run the real handlers against a small fake Dendrophylax on a Unix
socket. The fake is strict about unknown spec fields and `If-Match`, like the
real daemon.
