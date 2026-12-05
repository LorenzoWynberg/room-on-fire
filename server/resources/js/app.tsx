import '../css/app.css';
import { configureEcho } from '@laravel/echo-react';
import { createInertiaApp } from '@inertiajs/react';

configureEcho({
    broadcaster: 'reverb',
    namespace: false,
    key: import.meta.env.VITE_REVERB_APP_KEY || 'room-on-fire-local',
    wsHost: import.meta.env.VITE_REVERB_HOST || window.location.hostname,
    wsPort: Number(import.meta.env.VITE_REVERB_PORT || 8080),
    wssPort: Number(import.meta.env.VITE_REVERB_PORT || 8080),
    forceTLS: import.meta.env.VITE_REVERB_SCHEME === 'https',
    authEndpoint: '/broadcasting/auth',
    channelAuthorization: {
        transport: 'ajax',
        endpoint: '/broadcasting/auth',
        headersProvider: () => {
            const token = window.sessionStorage.getItem('room-on-fire.player-token');
            return token ? { Authorization: `Bearer ${token}` } : {};
        },
    },
});

void createInertiaApp({
    serverHead: true,
    progress: {
        color: '#F53003',
    },
});
