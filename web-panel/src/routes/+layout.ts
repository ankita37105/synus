// SPA mode: the panel is a client-rendered app embedded in the nx-hub binary
// and talks to the API/WSS at runtime, so nothing is server-rendered or
// prerendered. adapter-static emits a single index.html fallback that boots
// client-side routing (including the "/" -> /dashboard/chat redirect).
export const ssr = false;
export const prerender = false;
export const trailingSlash = 'never';
