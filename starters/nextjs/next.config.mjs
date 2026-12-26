const backend = process.env.RUXBASE_INTERNAL_URL || "http://127.0.0.1:8090";
const endpoint = new URL(backend);
if (!["http:", "https:"].includes(endpoint.protocol) || !endpoint.hostname ||
    endpoint.username || endpoint.password || endpoint.search || endpoint.hash ||
    endpoint.pathname !== "/" || endpoint.origin !== backend.replace(/\/$/, "")) {
  throw new Error("RUXBASE_INTERNAL_URL must be a trusted server origin without credentials or paths");
}
export default {
  // Next's gzip buffers the proxied realtime event stream, so no event would
  // reach the browser. Compress at your reverse proxy instead.
  compress: false,
  // The proxy drops an idle stream after 30 s by default. Ruxbase closes idle
  // realtime connections itself after 5 minutes, so wait a little longer.
  experimental: { proxyTimeout: 6 * 60 * 1000 },
  // The browser uses only same-origin /api, never a secret or database URL.
  async rewrites() {
    return [{ source: "/api/:path*", destination: backend + "/api/:path*" }];
  },
};
