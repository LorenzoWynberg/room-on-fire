import { deploymentEnv, routes, type VercelConfig } from '@vercel/config/v1';

export const config: VercelConfig = {
    framework: null,
    buildCommand: 'npm run build',
    outputDirectory: 'public',
    rewrites: [routes.rewrite('/:path*', `${deploymentEnv('RENDER_API_URL')}/:path*`)],
};
