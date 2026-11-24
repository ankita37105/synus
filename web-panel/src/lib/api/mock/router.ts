// The mock hub's route table. Domain modules add routes with route(); ./index.ts calls the
// domain register functions in a fixed order, and mockFetch tries routes in that order.
export type Handler = (a: {
	uid: string;
	/** id of the session making the request */
	sid: string;
	body: Record<string, any>;
	/** set for multipart uploads */
	form?: FormData;
	m: RegExpMatchArray;
	q: URLSearchParams;
}) => Promise<Response> | Response;
export interface Route {
	method: string;
	re: RegExp;
	auth: boolean;
	h: Handler;
}
export const routes: Route[] = [];
export const route = (method: string, path: string, auth: boolean, h: Handler) =>
	routes.push({ method, re: new RegExp(`^${path}$`), auth, h });
