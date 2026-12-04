# Room protocol

This document describes the account-free room API and game lifecycle implemented by the server and browser client.

## Guest identity and room state

Creating or joining a room creates a guest player and returns an opaque `player_token` alongside the room snapshot. The token is a bearer credential: send it as `Authorization: Bearer <player_token>` for protected room reads and actions, and when authorizing the room's private broadcast channel. The browser stores the token in tab-scoped `sessionStorage`; it does not use an account or a server-side login session for room identity. Keep the token private.

Room state is held in the server process's memory. Restarting that process loses its active rooms and guest tokens. A room expires after 15 minutes without a successful room mutation or phase transition. An ordinary authenticated snapshot read does not refresh that idle timeout. If a snapshot read observes an elapsed answer deadline and advances the phase, that transition does refresh activity.

Room codes are generated as four uppercase letters or digits. The route accepts four alphanumeric characters, and the service normalizes codes to uppercase, so a lowercase code resolves to the same room. Player names are trimmed and must contain 1–24 characters. A room holds up to 8 players; at least 3 players must be present and every player must be ready before the host can start. Answers are trimmed and must contain 1–120 characters.

## HTTP API

All room endpoints use the `/api` prefix and JSON. Create and join return HTTP 201; successful reads and actions return HTTP 200. Responses use the envelope `{ "room": RoomSnapshot }`. Only create and join add `player_token` to that envelope.

| Method and path | Request JSON | Token | Who may use it |
| --- | --- | --- | --- |
| `POST /api/rooms` | `{ "name": "..." }` | No | Anyone; creates the room and its host guest |
| `POST /api/rooms/{code}/join` | `{ "name": "..." }` | No | Anyone; joins an open lobby |
| `GET /api/rooms/{code}` | — | Required | A guest in that room |
| `POST /api/rooms/{code}/ready` | `{ "ready": true }` | Required | Any guest in the lobby |
| `POST /api/rooms/{code}/start` | `{}` | Required | Host only |
| `POST /api/rooms/{code}/answers` | `{ "answer": "..." }` | Required | Any guest during answering |
| `POST /api/rooms/{code}/votes` | `{ "answer_id": "..." }` | Required | Any eligible guest during voting |
| `POST /api/rooms/{code}/next` | `{}` | Required | Host only, from results before the final round |

The host is the guest who created the room. Other guests can change their own ready state, answer once per round, and vote once per round when eligible. Start requires at least three players and all players ready. The host can advance from results through round four; the fifth round ends on results.

The room snapshot includes a decimal-string `revision`, `code`, `phase`, `round`, `total_rounds`, `finished`, `host_player_id`, optional `prompt` and `deadline`, `answers_count`, `votes_count`, `players`, and `answers`. Revisions increase for each snapshot issued for a room, including tick-driven phase transitions. A broadcast retry keeps the revision of the snapshot being retried. Player entries include `id`, `name`, `ready`, and `score`. Answer entries include `id` and `text`; author fields are omitted until results.

Only the authenticated `GET /api/rooms/{code}` adds `own_answer_id`, and only while the room is voting. It identifies the caller's own answer so the client can disable that choice. This caller-specific field is absent from create/join and all other action responses, from `RoomSnapshot`, and from every `room.updated` event.

The handlers and feature tests establish these status distinctions: a protected request without a bearer token returns 401; a wrong or expired room token on a snapshot read is reported as 404; a non-host attempting a host-only action is forbidden (403); a duplicate or out-of-phase action conflicts (409); and invalid input or a vote for one's own answer is unprocessable (422). This is not an exhaustive list of every possible framework or server error.

## Phases, deadlines, and scoring

The server moves each room through `lobby → answering → voting → results`. Starting the game begins round one and sets an absolute 30-second answer deadline using the server clock. All players submitting an answer moves the room to voting immediately. Otherwise, the once-per-second room tick advances answering to voting when the deadline passes; an authenticated snapshot read also applies an elapsed deadline before returning the current snapshot. The browser clock only displays the remaining time. At the deadline, the browser asks the server for a fresh snapshot; it never changes the server phase itself. There is no voting deadline.

During voting, each eligible guest may vote once for another player's answer. A guest cannot vote for their own answer. Answers are shown without author IDs or names during voting. The authenticated voting snapshot's `own_answer_id` lets the browser disable the caller's own answer without revealing who wrote the other answers. Voting ends when every eligible guest has voted. At results, answer authors are revealed and each vote received gives the answer owner one point. The host alone advances to the next round. There are five rounds, and the final round remains on results with `finished: true`.

## Private updates and recovery

Each room broadcasts on the private channel `rooms.{code}`; its wire channel name is `private-rooms.{code}`. A browser subscribes through `POST /broadcasting/auth` and must provide the same guest bearer token. The channel authorization checks that the token belongs to a guest in that room, which keeps subscriptions isolated between rooms.

The custom event name is `.room.updated`, with payload `{ "room": RoomSnapshot }`. Every subscriber receives the same snapshot, so event snapshots apply the same author visibility rules as HTTP snapshots: authors stay hidden during voting and appear at results. The event never contains `own_answer_id` because that value belongs only to the authenticated caller's voting GET response.

The client keeps current room state in memory and its guest session in `sessionStorage`. On page load it restores the token and room code, then fetches an authenticated snapshot. It fetches again after a WebSocket reconnect and when the displayed answer deadline reaches zero. If a caller enters voting from a broadcast without its caller-only answer marker, the client fetches a snapshot to obtain `own_answer_id`. For the same room, the client ignores an HTTP response or broadcast whose revision is not newer than its current snapshot. These reads recover the current server state; the server clock and room tick own phase changes.

A successful state mutation remains committed even if its immediate broadcast cannot be delivered. The room manager retains the latest snapshot and the room tick retries it, so a temporary Reverb failure does not undo the action.
