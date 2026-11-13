// See https://svelte.dev/docs/kit/types#app.d.ts
declare global {
	namespace App {
		/** Shallow-routing state (pushState / replaceState). `settings` is the open Settings section, '' = closed. */
		interface PageState {
			settings?: string;
			/** the open overlay was pushed as its own history entry, so closing goes Back */
			settingsPushed?: boolean;
		}
	}
}

export {};
