# Room on Fire

Room on Fire is an account-free party game built with Laravel for Go v0.2.0. Guests join a room, answer timed prompts, and vote for each other's answers. The server keeps active room state in process memory, so a server restart ends active games. Hosting and deployment are not part of this project setup.

## Local development

### Prerequisites

- Go 1.27, as declared in `server/go.mod`.
- Node.js `^22.18.0`, `^24.11.0`, or `>=26.0.0`, as allowed by `server/package.json`.
- PostgreSQL available locally. The example database URL is `postgres://postgres@127.0.0.1/laravel`.
- The Laravel for Go `laravel` CLI is convenient, but optional; Go can run the same application commands if it is unavailable.

### Install and migrate

From the repository root, copy the example environment file and install the Go and Node dependencies:

```sh
cp server/.env.example server/.env
cd server && npm ci && go mod download
```

Start a local PostgreSQL server and make sure the database and credentials match `DATABASE_URL` in `server/.env`. The example URL connects to database `laravel` on `127.0.0.1` as `postgres` with no password in the URL. Then, from `server/`, create the schema:

```sh
laravel migrate
```

If the `laravel` CLI is not installed, run the command through Go instead:

```sh
go run . migrate
```

The example file sets `APP_URL=http://localhost:8000`; the application is available at the URL configured by `APP_URL`.

### Run the application

From `server/`, start the application server, queue worker, and Vite together:

```sh
npm run dev
```

By default, `.env.example` sets `BROADCAST_CONNECTION=log`, which writes broadcasts to the log and does not deliver live room updates to browsers. To try live room updates locally, set matching local values for `REVERB_APP_ID`, `REVERB_APP_KEY`, and `REVERB_APP_SECRET` in `server/.env`, and set `BROADCAST_CONNECTION=reverb`. Keep `REVERB_APP_SECRET` on the server and do not publish real credentials. Run Reverb in a second terminal from `server/`:

```sh
laravel reverb:start
```

If the `laravel` CLI is not installed, use the Go fallback:

```sh
go run . reverb:start
```

The example environment exposes Reverb's browser-facing values through `VITE_REVERB_*`. Restart Vite after changing those values so the browser bundle receives the updated configuration.

## Verification

Run the configured full verification command from the repository root:

```sh
cd server && go test ./... && go vet ./... && npm run check && npm run build
```

## Room protocol

See [the room protocol](docs/room-protocol.md) for the HTTP API, guest tokens, game phases, scoring, private broadcasts, and client recovery behavior.
