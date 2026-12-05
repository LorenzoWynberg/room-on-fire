import { routes, type VercelConfig } from '@vercel/config/v1';

export const config: VercelConfig = {
    framework: null,
    buildCommand: 'npm run build',
    outputDirectory: 'public',
    rewrites: [routes.rewrite('/(.*)', 'https://room-on-fire-api-e3sw.onrender.com/$1')],
};
