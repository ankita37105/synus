// Dev mock hub (VITE_MOCK=1, `npm run dev:mock`, all e2e specs). Lazily imported by ./client.ts and
// $lib/sync/syncClient.ts. The implementation is split by domain under ./mock/ (see
// ./mock/README.md); ./mock/index.ts assembles the route table.
export { mockFetch, MockSocket } from './mock/index';
