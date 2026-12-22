const core = new URL(process.env.CORE_URL || 'http://127.0.0.1:8080').origin;
const studio = new URL(process.env.NEXT_PUBLIC_STUDIO_URL || 'http://127.0.0.1:3001').origin;
const publicBearer = process.env.NEXT_PUBLIC_PUBLIC_BEARER === '1';
const frameSources = process.env.NEXT_PUBLIC_DISABLE_STUDIO === '1' ? "'none'" : studio;

/** @type {import('next').NextConfig} */
const config = {
  poweredByHeader: false,
  distDir: process.env.AETHER_WEB_DIST_DIR || '.next',
  async rewrites() {
    return [{source: '/api/:path*', destination: `${core}/api/:path*`}];
  },
  async headers() {
    return [{source: '/:path*', headers: [
      ...(!publicBearer ? [{key:'Content-Security-Policy', value:`frame-src ${frameSources}; frame-ancestors 'none'; object-src 'none'; base-uri 'self'`}] : []),
      {key:'Referrer-Policy', value:publicBearer?'no-referrer':'strict-origin-when-cross-origin'},
      {key:'X-Content-Type-Options', value:'nosniff'},
    ]}];
  },
};
export default config;
