# Contributing to Supreme Local Dev

Thanks for contributing. This guide covers how to set up a local environment, run the control plane and dashboard, and open a change against upstream.

Product usage (quick start, domains, HTTPS) lives in the [README](README.md). Design context lives under [`docs/architecture`](docs/architecture) and [`docs/adr`](docs/adr).

## Prerequisites

- **Docker** (Docker Desktop on Windows/macOS; Docker Engine on Linux)
- **Go** matching [`go.mod`](go.mod) (currently Go 1.25.x)
- **Node.js and npm** if you work on the dashboard (`sld-dashboard`)

## Fork and clone

1. Fork [supreme-majesty/supreme-local-dev](https://github.com/supreme-majesty/supreme-local-dev) on GitHub.
2. Clone your fork:

```bash
git clone https://github.com/YOUR_USERNAME/supreme-local-dev.git
cd supreme-local-dev
```

3. Add upstream (optional but useful for syncing):

```bash
git remote add upstream https://github.com/supreme-majesty/supreme-local-dev.git
```

## Local Go engine

Install module dependencies, run tests, and build the `sld` binary:

```bash
go mod download
go test ./cmd/... ./internal/... ./pkg/...   # or: make test
go build -o sld ./cmd/sld                    # or: make build-fast
```

- `make build-fast` — backend only; embeds whatever is already in `pkg/assets/gui`.
- `make build` — builds the dashboard first, copies it into `pkg/assets/gui`, then builds `sld`.
- `make serve` — build (with frontend) and run `sld serve` in the foreground.

From a project folder that already has `.sld/config.yaml`, you can use the binary for `sld status`, `sld start`, and so on (Docker must be available).

## Control plane via Docker Compose

The usual way to run the authenticated dashboard and API during development:

```bash
cp .env.example .env    # optional: ports, SLD_WORKSPACE, TLD
docker compose up -d --build
# or: make docker-up
```

- Open **http://127.0.0.1:2025** and sign in with the admin token.
- First start: `docker compose logs app` prints the token once.
- Later: `make token` (runs `docker compose exec app sld token`) prints a new token and sign-in link.

Useful variants:

| Command | Purpose |
|---|---|
| `make docker-app` | Start only the SLD `app` service (when host 3306/6379 are already in use) |
| `make docker-up-pg` | Also start PostgreSQL (`--profile postgres`) |
| `make docker-logs` / `make docker-shell` | Follow logs / shell into the app container |

By default the folder **containing** this repository is mounted as `/workspace`. Override with `SLD_WORKSPACE` in `.env`. If another stack already uses 3306 or 6379, set `MYSQL_PORT` / `REDIS_PORT` in `.env`.

## Dashboard frontend

The Vite app proxies `/api` to the control plane on port **2025**, so start Compose (or `sld serve`) first.

```bash
cd sld-dashboard
npm ci
npm run dev
```

Open **http://localhost:5173**. Production builds of the UI are embedded into the Go binary:

```bash
make verify-ui   # tsc --noEmit + vite build
make frontend    # build UI and copy into pkg/assets/gui
```

## End-to-end tests

Image-level E2E uses its own router and network, so it can run next to a real SLD instance:

```bash
make e2e SLD_IMAGE=sld:local
```

Authenticated HTTP API coverage (no full image):

```bash
make test-e2e-api
```

## Windows and WSL

- **PowerShell volume mounts:** use an absolute Windows path, e.g. `-v "C:\Users\me\Projects:/workspace"`, or set `SLD_WORKSPACE=C:/Users/me/Projects` in `.env` for Compose.
- **Performance:** keep project trees on the **WSL filesystem** (`\\wsl$\Ubuntu\home\me\Projects`) and run Compose/CLI from WSL when you can. Projects on `C:\` work but file I/O through Docker Desktop is slower.
- **Docker Desktop:** ensure the projects folder is shared (*Settings → Resources → File sharing*). On macOS, VirtioFS is preferred; on Windows, WSL2 backend is the default path.

See the README quick-start OS notes for Linux socket group and multi-workspace mounts.

## How to propose a feature

1. For non-trivial features or design changes, **open a GitHub Issue** on [supreme-majesty/supreme-local-dev](https://github.com/supreme-majesty/supreme-local-dev/issues) first and describe the problem and approach. (Discussions are not enabled on the repo.)
2. Create a branch from an up-to-date `main`:

```bash
git checkout -b feature/short-description
```

3. Prefer **conventional commits** when you can (`feat:`, `fix:`, `docs:`, `test:`, …).
4. Open a **Pull Request against `main`**. In the description include:
   - why the change is needed
   - what you changed
   - how you tested it (`make test`, dashboard steps, `make e2e`, …)

Small, focused PRs (docs-only, one bugfix, one detector) are easier to review than large mixed changes.

## Architecture

Read these before changing orchestration, routing, auth, or project identity:

- [`docs/architecture/SLD_V2_ARCHITECTURE.md`](docs/architecture/SLD_V2_ARCHITECTURE.md) — current system
- [`docs/architecture`](docs/architecture) — DNS, runtime, reconciliation, security
- [`docs/adr`](docs/adr) — decisions (Docker runtime, identity, reconcile, drivers, auth, path mapping)

## Code style

- **Go:** run `go fmt` (or `gofmt`) on changed packages; keep comments for non-obvious behavior.
- **Dashboard:** TypeScript/React; match existing patterns in `sld-dashboard/src`. Prefer `make verify-ui` before opening a UI PR.

## Pull request checklist

- [ ] Branch is based on current `main`
- [ ] Relevant tests pass (`make test`, and UI/E2E if you touched those areas)
- [ ] PR describes why, what, and how you tested
- [ ] No secrets (`.env`, tokens, credentials) committed
