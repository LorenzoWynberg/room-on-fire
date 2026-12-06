import { useCallback, useEffect, useRef, useState } from 'react';
import type { FormEvent } from 'react';
import { useConnectionStatus, useEcho } from '@laravel/echo-react';

interface Props {
    laravelVersion: string;
}

type RoomPhase = 'lobby' | 'answering' | 'voting' | 'results';

interface RoomPlayer {
    id: string;
    name: string;
    ready: boolean;
    score: number;
}

interface RoomAnswer {
    id: string;
    text: string;
    player_id?: string;
    player_name?: string;
}

interface RoomSnapshot {
    revision: string;
    code: string;
    phase: RoomPhase;
    round: number;
    total_rounds: number;
    finished: boolean;
    host_player_id: string;
    prompt?: string;
    deadline?: string;
    answers_count: number;
    votes_count: number;
    players: RoomPlayer[];
    answers: RoomAnswer[];
}

interface RoomEnvelope {
    room: RoomSnapshot;
    player_token?: string;
    own_answer_id?: string;
}

interface RoomUpdatedEvent {
    room: RoomSnapshot;
}

interface RoomChannelProps {
    code: string;
    onUpdate: (event: RoomUpdatedEvent) => void;
}

class RoomRequestError extends Error {
    constructor(
        readonly status: number,
        readonly payload: unknown,
    ) {
        super(`Room request failed with status ${status}`);
    }
}

const roomTokenKey = 'room-on-fire.player-token';
const roomCodeKey = 'room-on-fire.room-code';
const roomHostKey = 'room-on-fire.is-host';
const playerNameKey = 'room-on-fire.player-name';
const readyKey = 'room-on-fire.is-ready';
const submittedRoundKey = 'room-on-fire.submitted-round';
const votedRoundKey = 'room-on-fire.voted-round';
const votedAnswerKey = 'room-on-fire.voted-answer';
const nameLimit = 24;
const answerLimit = 120;

const avatarColors = ['#f5d9cc', '#e4ebd6', '#e8dff0', '#fae9bc', '#d5e8ed', '#efdbeb', '#e7e2d0', '#d8e5d2'];

async function requestRoom(path: string, token?: string, body?: Record<string, unknown>): Promise<RoomEnvelope> {
    const headers = new Headers({ Accept: 'application/json' });
    if (body) headers.set('Content-Type', 'application/json');
    if (token) headers.set('Authorization', `Bearer ${token}`);

    const response = await fetch(path, {
        method: body ? 'POST' : 'GET',
        headers,
        body: body ? JSON.stringify(body) : undefined,
    });
    const payload = await response.json().catch(() => null);
    if (!response.ok) throw new RoomRequestError(response.status, payload);
    if (!payload || typeof payload !== 'object' || !('room' in payload)) {
        throw new Error('The room server returned an unreadable response.');
    }

    return payload as RoomEnvelope;
}

function roomError(error: unknown, fallback: string, action: 'general' | 'answer' | 'vote' = 'general') {
    if (!(error instanceof RoomRequestError)) {
        return error instanceof Error && error.message.includes('fetch')
            ? 'Could not reach the room server. Check your connection and try again.'
            : fallback;
    }

    const payload = error.payload as { message?: unknown; errors?: Record<string, unknown> } | null;
    if (typeof payload?.message === 'string' && payload.message.trim()) return payload.message;
    if (payload?.errors) {
        const first = Object.values(payload.errors)
            .flat()
            .find((message) => typeof message === 'string' && message.trim());
        if (typeof first === 'string') return first;
    }

    switch (error.status) {
        case 401:
            return 'Your room session has expired. Rejoin with the room code.';
        case 403:
            return 'Only the room host can do that.';
        case 404:
            return 'We could not find that room. Check the code or start a new one.';
        case 409:
            return action === 'answer'
                ? 'Your answer may already be locked in, or time may be up.'
                : 'The room changed before that went through. Give it a second and try again.';
        case 422:
            if (action === 'vote') return 'That is your own answer. Pick someone else.';
            if (action === 'answer') return 'Check your answer and try again.';
            return 'Check the name or room code and try again.';
        default:
            return error.status >= 500 ? 'The room server hit a problem. Please try again.' : fallback;
    }
}

function stored(key: string) {
    return typeof window === 'undefined' ? null : window.sessionStorage.getItem(key);
}

function save(key: string, value: string) {
    if (typeof window !== 'undefined') window.sessionStorage.setItem(key, value);
}

function forget(key: string) {
    if (typeof window !== 'undefined') window.sessionStorage.removeItem(key);
}

function RoomChannel({ code, onUpdate }: RoomChannelProps) {
    useEcho<RoomUpdatedEvent>(`rooms.${code}`, '.room.updated', onUpdate, [code, onUpdate]);
    return null;
}

export default function Welcome({ laravelVersion }: Props) {
    const connectionStatus = useConnectionStatus();
    const initialToken = stored(roomTokenKey) ?? '';
    const initialCode = stored(roomCodeKey) ?? '';
    const [playerToken, setPlayerToken] = useState(initialToken);
    const [playerName, setPlayerName] = useState(stored(playerNameKey) ?? '');
    const [room, setRoom] = useState<RoomSnapshot | null>(null);
    const [entryMode, setEntryMode] = useState<'create' | 'join' | null>(null);
    const [name, setName] = useState(stored(playerNameKey) ?? '');
    const [roomCode, setRoomCode] = useState('');
    const [isHost, setIsHost] = useState(stored(roomHostKey) === 'true');
    const [isReady, setIsReady] = useState(stored(readyKey) === 'true');
    const [submittedRound, setSubmittedRound] = useState(Number(stored(submittedRoundKey) ?? 0));
    const [votedRound, setVotedRound] = useState(Number(stored(votedRoundKey) ?? 0));
    const [votedAnswer, setVotedAnswer] = useState(stored(votedAnswerKey));
    const [answer, setAnswer] = useState('');
    const [ownAnswerID, setOwnAnswerID] = useState<string | null | undefined>(undefined);
    const [message, setMessage] = useState('');
    const [busy, setBusy] = useState(false);
    const [loading, setLoading] = useState(Boolean(initialToken && initialCode));
    const [secondsLeft, setSecondsLeft] = useState<number | null>(null);
    const roomRef = useRef<RoomSnapshot | null>(null);
    const tokenRef = useRef(initialToken);
    const sessionGeneration = useRef(0);
    const ownAnswerLookupKey = useRef<string | null>(null);
    const checkedDeadline = useRef<string | null>(null);
    const connectedOnce = useRef(false);

    const applyEnvelope = useCallback((envelope: RoomEnvelope) => {
        const previous = roomRef.current;
        const next = envelope.room;
        if (previous?.code === next.code && BigInt(next.revision) <= BigInt(previous.revision)) return;

        roomRef.current = next;
        setRoom(next);

        if (previous && previous.round !== next.round) {
            setAnswer('');
            setSubmittedRound(0);
            setVotedRound(0);
            setVotedAnswer(null);
            forget(submittedRoundKey);
            forget(votedRoundKey);
            forget(votedAnswerKey);
        }

        if (next.phase === 'voting') {
            if (Object.prototype.hasOwnProperty.call(envelope, 'own_answer_id')) {
                setOwnAnswerID(envelope.own_answer_id || null);
            } else if (!previous || previous.phase !== 'voting' || previous.round !== next.round) {
                setOwnAnswerID(undefined);
            }
        } else {
            setOwnAnswerID(null);
            ownAnswerLookupKey.current = null;
        }
    }, []);

    const clearSession = useCallback(() => {
        sessionGeneration.current += 1;
        [
            roomTokenKey,
            roomCodeKey,
            roomHostKey,
            playerNameKey,
            readyKey,
            submittedRoundKey,
            votedRoundKey,
            votedAnswerKey,
        ].forEach(forget);
        tokenRef.current = '';
        roomRef.current = null;
        setPlayerToken('');
        setPlayerName('');
        setRoom(null);
        setIsHost(false);
        setIsReady(false);
        setSubmittedRound(0);
        setVotedRound(0);
        setVotedAnswer(null);
        setOwnAnswerID(undefined);
        setAnswer('');
        setBusy(false);
        setLoading(false);
    }, []);

    const fetchRoom = useCallback(
        async (silent = false) => {
            const token = tokenRef.current;
            const code = roomRef.current?.code ?? stored(roomCodeKey);
            if (!token || !code) return null;
            const generation = sessionGeneration.current;

            try {
                const envelope = await requestRoom(`/api/rooms/${encodeURIComponent(code)}`, token);
                if (
                    generation !== sessionGeneration.current ||
                    token !== tokenRef.current ||
                    code !== (roomRef.current?.code ?? stored(roomCodeKey))
                ) {
                    return null;
                }
                applyEnvelope(envelope);
                return envelope;
            } catch (error) {
                if (
                    generation !== sessionGeneration.current ||
                    token !== tokenRef.current ||
                    code !== (roomRef.current?.code ?? stored(roomCodeKey))
                ) {
                    return null;
                }
                if (!silent) setMessage(roomError(error, 'Could not refresh the room. Please try again.'));
                if (error instanceof RoomRequestError && (error.status === 401 || error.status === 404)) {
                    clearSession();
                    setMessage(roomError(error, 'This room is no longer available.'));
                }
                return null;
            }
        },
        [applyEnvelope, clearSession],
    );

    useEffect(() => {
        if (!initialToken || !initialCode) {
            setLoading(false);
            return;
        }

        let cancelled = false;
        const generation = sessionGeneration.current;
        const isCurrentRestore = () =>
            !cancelled &&
            generation === sessionGeneration.current &&
            tokenRef.current === initialToken &&
            (roomRef.current?.code ?? stored(roomCodeKey)) === initialCode;
        void requestRoom(`/api/rooms/${encodeURIComponent(initialCode)}`, initialToken)
            .then((envelope) => {
                if (!isCurrentRestore()) return;
                applyEnvelope(envelope);
                setLoading(false);
            })
            .catch((error: unknown) => {
                if (!isCurrentRestore()) return;
                if (error instanceof RoomRequestError && (error.status === 401 || error.status === 404)) {
                    clearSession();
                }
                setMessage(roomError(error, 'This room could not be restored.'));
                setLoading(false);
            });

        return () => {
            cancelled = true;
        };
    }, [applyEnvelope, clearSession, initialCode, initialToken]);

    useEffect(() => {
        if (connectionStatus === 'connected') {
            if (connectedOnce.current && roomRef.current) void fetchRoom(true);
            connectedOnce.current = true;
        }
    }, [connectionStatus, fetchRoom]);

    const inRoom = Boolean(room && playerToken);
    useEffect(() => {
        if (!inRoom) return;
        // Broadcasts can fail silently, so poll as a fallback; stale snapshots are ignored by revision.
        const interval = window.setInterval(
            () => {
                if (document.visibilityState === 'visible') void fetchRoom(true);
            },
            connectionStatus === 'connected' ? 5000 : 2000,
        );
        return () => window.clearInterval(interval);
    }, [connectionStatus, fetchRoom, inRoom]);

    useEffect(() => {
        if (!room || room.phase !== 'voting' || ownAnswerID !== undefined) return;
        const lookup = `${room.code}:${room.round}`;
        if (ownAnswerLookupKey.current === lookup) return;
        ownAnswerLookupKey.current = lookup;
        void fetchRoom();
    }, [fetchRoom, ownAnswerID, room]);

    useEffect(() => {
        if (!room || room.phase !== 'answering' || !room.deadline) {
            setSecondsLeft(null);
            checkedDeadline.current = null;
            return;
        }

        const updateClock = () => {
            const deadline = Date.parse(room.deadline!);
            const remaining = Number.isFinite(deadline) ? Math.max(0, Math.ceil((deadline - Date.now()) / 1000)) : 0;
            setSecondsLeft(remaining);
            if (remaining === 0 && checkedDeadline.current !== room.deadline) {
                checkedDeadline.current = room.deadline!;
                void fetchRoom(true);
            }
        };

        updateClock();
        const interval = window.setInterval(updateClock, 1000);
        return () => window.clearInterval(interval);
    }, [fetchRoom, room]);

    const receiveRoomUpdate = useCallback(
        (event: RoomUpdatedEvent) => {
            if (event.room.code !== roomRef.current?.code) return;
            applyEnvelope({ room: event.room });
        },
        [applyEnvelope],
    );

    const saveEntry = (envelope: RoomEnvelope, host: boolean, enteredName: string) => {
        const token = envelope.player_token;
        if (!token) {
            setMessage('The room server did not return a player session. Please try again.');
            return;
        }

        sessionGeneration.current += 1;
        tokenRef.current = token;
        save(roomTokenKey, token);
        save(roomCodeKey, envelope.room.code);
        save(roomHostKey, String(host));
        save(playerNameKey, enteredName);
        save(readyKey, 'false');
        forget(submittedRoundKey);
        forget(votedRoundKey);
        forget(votedAnswerKey);
        setPlayerToken(token);
        setPlayerName(enteredName);
        setIsHost(host);
        setIsReady(false);
        setSubmittedRound(0);
        setVotedRound(0);
        setVotedAnswer(null);
        setOwnAnswerID(undefined);
        setMessage('');
        setBusy(false);
        setLoading(false);
        applyEnvelope(envelope);
        setEntryMode(null);
    };

    const createRoom = async (event: FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        setBusy(true);
        setMessage('');
        const generation = sessionGeneration.current;
        try {
            const envelope = await requestRoom('/api/rooms', undefined, { name: name.trim() });
            if (generation !== sessionGeneration.current) return;
            saveEntry(envelope, true, name.trim());
        } catch (error) {
            if (generation === sessionGeneration.current) {
                setMessage(roomError(error, 'Could not start a room. Check your name and try again.'));
            }
        } finally {
            if (generation === sessionGeneration.current) setBusy(false);
        }
    };

    const joinRoom = async (event: FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        setBusy(true);
        setMessage('');
        const generation = sessionGeneration.current;
        try {
            const code = roomCode.trim().toUpperCase();
            const envelope = await requestRoom(`/api/rooms/${encodeURIComponent(code)}/join`, undefined, {
                name: name.trim(),
            });
            if (generation !== sessionGeneration.current) return;
            saveEntry(envelope, false, name.trim());
        } catch (error) {
            if (generation === sessionGeneration.current) {
                setMessage(roomError(error, 'Could not join that room. Check the code and try again.'));
            }
        } finally {
            if (generation === sessionGeneration.current) setBusy(false);
        }
    };

    const submitAction = async (
        path: string,
        body: Record<string, unknown> | undefined,
        fallback: string,
        action: 'general' | 'answer' | 'vote' = 'general',
    ) => {
        const code = roomRef.current?.code;
        const token = tokenRef.current;
        if (!code || !token) {
            setMessage('Your room session is missing. Rejoin to keep playing.');
            return null;
        }

        setBusy(true);
        setMessage('');
        const generation = sessionGeneration.current;
        try {
            const envelope = await requestRoom(`/api/rooms/${encodeURIComponent(code)}${path}`, token, body);
            if (
                generation !== sessionGeneration.current ||
                token !== tokenRef.current ||
                code !== roomRef.current?.code
            ) {
                return null;
            }
            applyEnvelope(envelope);
            return envelope;
        } catch (error) {
            if (
                generation === sessionGeneration.current &&
                token === tokenRef.current &&
                code === roomRef.current?.code
            ) {
                setMessage(roomError(error, fallback, action));
            }
            return null;
        } finally {
            if (generation === sessionGeneration.current) setBusy(false);
        }
    };

    const toggleReady = async () => {
        if (!room) return;
        const next = !isReady;
        const envelope = await submitAction('/ready', { ready: next }, 'Could not update your ready status.');
        if (!envelope) return;
        setIsReady(next);
        save(readyKey, String(next));
    };

    const startGame = async () => {
        await submitAction('/start', {}, 'The room could not start yet. Make sure at least three players are ready.');
    };

    const submitAnswer = async (event: FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        if (!room) return;
        const text = answer.trim();
        if (!text) {
            setMessage('Your adoring public awaits an answer.');
            return;
        }
        if (secondsLeft === 0) {
            setMessage('Time is up. Syncing the room now.');
            void fetchRoom(true);
            return;
        }

        const envelope = await submitAction('/answers', { answer: text }, 'Could not lock in that answer.', 'answer');
        if (!envelope) return;
        setAnswer('');
        setSubmittedRound(room.round);
        save(submittedRoundKey, String(room.round));
        setMessage('Answer locked. Now we wait for the room.');
    };

    const submitVote = async (answerID: string) => {
        if (!room) return;
        if (answerID === ownAnswerID) {
            setMessage('That is your own answer. Pick someone else.');
            return;
        }
        if (votedRound === room.round) return;

        const envelope = await submitAction('/votes', { answer_id: answerID }, 'Could not lock in that vote.', 'vote');
        if (!envelope) return;
        setVotedRound(room.round);
        setVotedAnswer(answerID);
        save(votedRoundKey, String(room.round));
        save(votedAnswerKey, answerID);
        setMessage('Vote locked. Excellent taste.');
    };

    const nextRound = async () => {
        await submitAction('/next', {}, 'The next round could not start yet.');
    };

    const leaveRoom = () => {
        clearSession();
        setEntryMode(null);
        setMessage('You left the room on this tab.');
    };

    const isVoting = room?.phase === 'voting';
    const isResults = room?.phase === 'results';
    const canStart = Boolean(
        isHost && room && room.players.length >= 3 && room.players.every((player) => player.ready),
    );
    const charCount = Array.from(answer).length;
    const statusLabel =
        connectionStatus === 'connected'
            ? 'Live'
            : connectionStatus === 'reconnecting'
              ? 'Reconnecting'
              : connectionStatus === 'failed' || connectionStatus === 'disconnected'
                ? 'Offline'
                : 'Connecting';
    const dotClass =
        connectionStatus === 'connected'
            ? ''
            : connectionStatus === 'connecting' || connectionStatus === 'reconnecting'
              ? 'live-dot--connecting'
              : 'live-dot--offline';

    if (loading) {
        return (
            <div className="shell">
                <header className="topbar">
                    <div className="brand">
                        <div className="brand-mark">
                            <span>✳</span>
                        </div>
                        room on fire
                    </div>
                    <div className="top-right">
                        <span className="live-dot" />
                        Restoring your room…
                    </div>
                </header>
            </div>
        );
    }

    return (
        <>
            {room && playerToken && <RoomChannel code={room.code} onUpdate={receiveRoomUpdate} />}
            <div className="shell">
                <header className="topbar">
                    <div className="brand">
                        <div className="brand-mark">
                            <span>✳</span>
                        </div>
                        room on fire
                    </div>
                    <div className="top-right">
                        <span className={`live-dot ${dotClass}`} />
                        {statusLabel} · the group chat, but louder
                    </div>
                </header>
                {message && (
                    <div className="toast show" role="status" aria-live="polite">
                        {message}
                    </div>
                )}

                <main>
                    {!room && !entryMode && (
                        <section className="page active" id="home">
                            <div className="hero">
                                <div>
                                    <div className="eyebrow">A party game for your people</div>
                                    <h1>
                                        Make it
                                        <br />
                                        weird. Make it
                                        <br />
                                        <span className="fire">count.</span>
                                    </h1>
                                    <p className="hero-copy">
                                        Ridiculous prompts. Questionable answers. One very loud group chat. Get your
                                        friends in a room and let the chaos sort itself out.
                                    </p>
                                    <div className="actions">
                                        <button
                                            className="btn btn-primary"
                                            onClick={() => {
                                                setEntryMode('create');
                                                setMessage('');
                                            }}
                                        >
                                            Start a room <span className="arrow">↗</span>
                                        </button>
                                        <button
                                            className="btn btn-secondary"
                                            onClick={() => {
                                                setEntryMode('join');
                                                setMessage('');
                                            }}
                                        >
                                            Join with a code
                                        </button>
                                    </div>
                                    <div className="micro">
                                        FREE TO PLAY &nbsp;·&nbsp; 3–8 PLAYERS &nbsp;·&nbsp; ZERO GOOD IDEAS REQUIRED
                                    </div>
                                </div>
                                <div className="art" aria-label="Illustration of a flame">
                                    <span className="spark one">✳</span>
                                    <span className="spark two">✳</span>
                                    <div className="art-card">
                                        <div className="sun" />
                                        <div className="flame" />
                                        <div className="art-label">ROOM ON FIRE &nbsp; / &nbsp; EST. RIGHT NOW</div>
                                    </div>
                                    <div className="sticker">
                                        <div>
                                            good friends
                                            <br />
                                            <b>bad</b> ideas
                                        </div>
                                    </div>
                                    <div className="caption">FIG. 01 — THE VIBE</div>
                                </div>
                            </div>
                        </section>
                    )}

                    {!room && entryMode && (
                        <section className="page active" id="setup">
                            <div className="flow">
                                <div className="flow-head">
                                    <button
                                        className="back"
                                        disabled={busy}
                                        onClick={() => {
                                            setEntryMode(null);
                                            setMessage('');
                                        }}
                                    >
                                        ← &nbsp; Back
                                    </button>
                                    <span className="kicker">01 / Get together</span>
                                </div>
                                <div className="flow-card">
                                    <div className="kicker">
                                        {entryMode === 'create' ? 'You are the host' : 'Room code in hand?'}
                                    </div>
                                    <h2>
                                        {entryMode === 'create' ? (
                                            <>
                                                Start your
                                                <br />
                                                own room.
                                            </>
                                        ) : (
                                            <>
                                                Join the
                                                <br />
                                                group chat.
                                            </>
                                        )}
                                    </h2>
                                    <p className="sub">
                                        {entryMode === 'create'
                                            ? 'Give your room a name and invite everyone in.'
                                            : 'Ask the host for their four-character room code.'}
                                    </p>
                                    <form onSubmit={entryMode === 'create' ? createRoom : joinRoom}>
                                        {entryMode === 'join' && (
                                            <>
                                                <label className="field-label" htmlFor="roomCode">
                                                    Room code
                                                </label>
                                                <input
                                                    className="field code"
                                                    id="roomCode"
                                                    value={roomCode}
                                                    maxLength={4}
                                                    autoComplete="off"
                                                    placeholder="ABCD"
                                                    required
                                                    onChange={(event) =>
                                                        setRoomCode(
                                                            event.target.value.replace(/[^a-z0-9]/gi, '').toUpperCase(),
                                                        )
                                                    }
                                                />
                                            </>
                                        )}
                                        <label className="field-label" htmlFor="playerName">
                                            Your name
                                        </label>
                                        <input
                                            className="field"
                                            id="playerName"
                                            value={name}
                                            maxLength={nameLimit}
                                            autoComplete="nickname"
                                            placeholder="What should we call you?"
                                            required
                                            onChange={(event) => setName(event.target.value)}
                                        />
                                        <button className="btn btn-primary wide" type="submit" disabled={busy}>
                                            {busy ? 'One sec…' : entryMode === 'create' ? 'Create room' : 'Let me in'}{' '}
                                            <span className="arrow">↗</span>
                                        </button>
                                    </form>
                                    <div className="note">24-character names &nbsp;·&nbsp; 3–8 players per room</div>
                                </div>
                            </div>
                        </section>
                    )}

                    {room?.phase === 'lobby' && (
                        <section className="page active" id="lobby">
                            <div className="flow">
                                <div className="flow-head">
                                    <button className="back" onClick={leaveRoom}>
                                        ← &nbsp; Leave room
                                    </button>
                                    <span className="kicker">02 / The pregame</span>
                                </div>
                                <div className="flow-card">
                                    <div className="lobby-title">
                                        <div>
                                            <div className="kicker">You made it, {playerName || name}</div>
                                            <h2>Room’s warming up.</h2>
                                            <p className="sub">Waiting on the usual suspects...</p>
                                        </div>
                                        <div className="room-badge">
                                            ROOM <b>{room.code}</b>
                                            <button
                                                className="code-copy"
                                                onClick={() => void navigator.clipboard?.writeText(room.code)}
                                            >
                                                copy code
                                            </button>
                                        </div>
                                    </div>
                                    <div className="player-list">
                                        {room.players.map((player, index) => (
                                            <div className="player" key={player.id}>
                                                <span
                                                    className="avatar"
                                                    style={{ background: avatarColors[index % avatarColors.length] }}
                                                    aria-hidden
                                                >
                                                    {['🧑🏻‍🚀', '🧑🏽‍🎤', '🧑🏼‍🍳', '🧑🏾‍🎨', '🧑🏼‍🔬', '🧑🏿‍🎤', '🧑🏻‍🍳', '🧑🏽‍🚀'][index]}
                                                </span>
                                                <b>{player.name}</b>
                                                <span className="you">
                                                    {player.id === room.host_player_id
                                                        ? 'HOST'
                                                        : player.ready
                                                          ? 'READY'
                                                          : 'WAITING'}
                                                </span>
                                            </div>
                                        ))}
                                    </div>
                                    <div className="ready-row">
                                        <span>Are you ready to cause a scene?</span>
                                        <button
                                            className={`toggle${isReady ? ' on' : ''}`}
                                            type="button"
                                            aria-label="Toggle ready"
                                            aria-pressed={isReady}
                                            onClick={() => void toggleReady()}
                                            disabled={busy}
                                        />
                                    </div>
                                    <button
                                        className="btn btn-primary wide"
                                        type="button"
                                        onClick={() => void startGame()}
                                        disabled={!canStart || busy}
                                    >
                                        {isHost ? 'Start the chaos' : 'Waiting for the host'}{' '}
                                        <span className="arrow">↗</span>
                                    </button>
                                    <div className="note">
                                        {room.players.length} / 8 PLAYERS &nbsp;·&nbsp;{' '}
                                        {room.players.filter((player) => player.ready).length} READY
                                        {!isHost && ' · HOST STARTS THE GAME'}
                                    </div>
                                </div>
                            </div>
                        </section>
                    )}

                    {room && room.phase !== 'lobby' && (
                        <section className="page active" id="round">
                            <div className="round-wrap">
                                <div className="round-top">
                                    <div className="round-name">
                                        ROUND {room.round} &nbsp; / &nbsp;{' '}
                                        {isResults ? 'THE REVEAL' : isVoting ? 'MAKE YOUR PICK' : 'THE PROMPT'}
                                    </div>
                                    <div className="timer">
                                        <i />
                                        <span>
                                            {room.phase === 'answering'
                                                ? secondsLeft === null
                                                    ? '—'
                                                    : `00:${String(secondsLeft).padStart(2, '0')}`
                                                : room.phase === 'voting'
                                                  ? 'VOTE'
                                                  : 'RESULTS'}
                                        </span>
                                    </div>
                                </div>
                                <div className="prompt-card">
                                    <div className="kicker">{isResults ? 'The prompt was' : 'Your prompt'}</div>
                                    <h2>{room.prompt}</h2>
                                    <p>
                                        {room.phase === 'answering'
                                            ? 'Make us laugh. You have 30 seconds.'
                                            : isVoting
                                              ? 'Pick the answer that got you.'
                                              : 'The room has spoken.'}
                                    </p>
                                </div>

                                {room.phase === 'answering' &&
                                    (submittedRound === room.round ? (
                                        <div className="answer-box">
                                            <div className="answer-meta">
                                                <span>Your answer is in</span>
                                                <span>
                                                    {room.answers_count} / {room.players.length} answers
                                                </span>
                                            </div>
                                            <p className="status-message">
                                                The room is warming up. We’ll move to voting when everyone answers or
                                                the clock runs out.
                                            </p>
                                        </div>
                                    ) : (
                                        <form className="answer-box" onSubmit={submitAnswer}>
                                            <div className="answer-meta">
                                                <label htmlFor="answer">Your answer</label>
                                                <span>
                                                    {charCount} / {answerLimit}
                                                </span>
                                            </div>
                                            <textarea
                                                id="answer"
                                                value={answer}
                                                maxLength={answerLimit}
                                                placeholder="Type your masterpiece here..."
                                                onChange={(event) => setAnswer(event.target.value)}
                                            />
                                            <div className="answer-footer">
                                                <span className="note">
                                                    {secondsLeft === 0
                                                        ? 'Time is up. Syncing the room…'
                                                        : 'Keep it short. Keep it cursed.'}
                                                </span>
                                                <button
                                                    className="btn btn-primary"
                                                    type="submit"
                                                    disabled={busy || secondsLeft === 0 || !answer.trim()}
                                                >
                                                    Lock it in ↗
                                                </button>
                                            </div>
                                        </form>
                                    ))}

                                {isVoting && (
                                    <div>
                                        <div className="kicker" style={{ margin: '26px 0 10px' }}>
                                            Pick the one that got you
                                        </div>
                                        <div className="votes-list">
                                            {room.answers.map((item) => {
                                                const ownAnswer = item.id === ownAnswerID;
                                                const alreadyVoted = votedRound === room.round;
                                                return (
                                                    <button
                                                        className={`vote-option${votedAnswer === item.id ? ' selected' : ''}${ownAnswer ? ' own-answer' : ''}`}
                                                        key={item.id}
                                                        type="button"
                                                        disabled={
                                                            busy ||
                                                            alreadyVoted ||
                                                            ownAnswer ||
                                                            ownAnswerID === undefined
                                                        }
                                                        onClick={() => void submitVote(item.id)}
                                                    >
                                                        <span>
                                                            {ownAnswerID === undefined
                                                                ? 'Loading your answer…'
                                                                : ownAnswer
                                                                  ? 'Your answer · you can’t vote for it'
                                                                  : 'Anonymous answer'}
                                                        </span>
                                                        {item.text}
                                                    </button>
                                                );
                                            })}
                                        </div>
                                        <div className="results">
                                            <div className="trophy">{votedRound === room.round ? '✓' : '🗳️'}</div>
                                            <div>
                                                <strong>
                                                    {votedRound === room.round
                                                        ? 'Vote locked. You have excellent taste.'
                                                        : 'Your vote is still open.'}
                                                </strong>
                                                <small>
                                                    {room.votes_count} / {room.players.length} votes in
                                                </small>
                                            </div>
                                        </div>
                                    </div>
                                )}

                                {isResults && (
                                    <div>
                                        <div className="kicker" style={{ margin: '26px 0 10px' }}>
                                            The room said…
                                        </div>
                                        <div className="votes-list">
                                            {room.answers.map((item) => (
                                                <div className="answer-result" key={item.id}>
                                                    <p>{item.text}</p>
                                                    <small>By {item.player_name ?? 'A player'}</small>
                                                </div>
                                            ))}
                                        </div>
                                        <div className="score-list">
                                            {room.players.map((player) => (
                                                <div className="score-row" key={player.id}>
                                                    <span>
                                                        {player.name}
                                                        {player.id === room.host_player_id ? ' · HOST' : ''}
                                                    </span>
                                                    <strong>{player.score}</strong>
                                                </div>
                                            ))}
                                        </div>
                                        <div className="results">
                                            <div className="trophy">🏆</div>
                                            <div>
                                                <strong>
                                                    {room.finished
                                                        ? 'That’s all five rounds. What a game.'
                                                        : 'Vote locked. You have excellent taste.'}
                                                </strong>
                                                <small>Scores are cumulative across all five rounds.</small>
                                            </div>
                                        </div>
                                        {room.finished ? (
                                            <button
                                                className="btn btn-secondary wide"
                                                type="button"
                                                onClick={leaveRoom}
                                            >
                                                Back to the start
                                            </button>
                                        ) : isHost ? (
                                            <button
                                                className="btn btn-primary wide"
                                                type="button"
                                                onClick={() => void nextRound()}
                                                disabled={busy}
                                            >
                                                Start round {room.round + 1} <span className="arrow">↗</span>
                                            </button>
                                        ) : (
                                            <div className="note">Waiting for the host to start the next round.</div>
                                        )}
                                    </div>
                                )}

                                <div className="note">
                                    {room.answers_count} ANSWERS &nbsp;·&nbsp; {room.votes_count} VOTES &nbsp;·&nbsp;
                                    ROOM {room.code}
                                </div>
                            </div>
                        </section>
                    )}
                </main>
                <footer className="absolute inset-x-0 bottom-6 flex items-center justify-center gap-4">
                    <span className="text-[11px] text-zinc-500">Room on Fire</span>
                    <a
                        href="https://laravel.com/go/docs"
                        target="_blank"
                        rel="noreferrer"
                        className="font-medium text-zinc-500 underline decoration-zinc-500/30 underline-offset-4 transition hover:decoration-zinc-500 text-[11px]"
                    >
                        Laravel for Go v{laravelVersion}
                    </a>
                </footer>
            </div>
        </>
    );
}
