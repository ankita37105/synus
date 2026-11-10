/**
 * Tailwind is wired to the single design-token source (src/lib/styles/tokens.css).
 * Every color/spacing/radius utility resolves to a CSS variable, so the dark
 * default and the [data-theme="light"] override both flow through automatically
 * without a second source of truth.
 * @type {import('tailwindcss').Config}
 */
export default {
	darkMode: ['class', '[data-theme="dark"]'],
	content: ['./src/**/*.{html,js,svelte,ts}'],
	theme: {
		colors: {
			transparent: 'transparent',
			current: 'currentColor',
			bg: 'var(--bg)',
			elev: 'var(--bg-elev)',
			input: 'var(--bg-input)',
			accent: 'var(--accent)',
			'accent-hover': 'var(--accent-hover)',
			text: 'var(--text)',
			'text-dim': 'var(--text-dim)',
			border: 'var(--border)',
			ok: 'var(--ok)',
			warn: 'var(--warn)',
			err: 'var(--err)'
		},
		borderColor: {
			DEFAULT: 'var(--border)',
			border: 'var(--border)',
			accent: 'var(--accent)',
			transparent: 'transparent'
		},
		fontFamily: {
			sans: 'var(--font)'
		},
		fontSize: {
			xs: 'var(--fs-xs)',
			sm: 'var(--fs-sm)',
			md: 'var(--fs-md)',
			base: 'var(--fs-md)',
			lg: 'var(--fs-lg)',
			xl: 'var(--fs-xl)',
			'2xl': 'var(--fs-2xl)'
		},
		spacing: {
			0: '0',
			1: 'var(--sp-1)',
			2: 'var(--sp-2)',
			3: 'var(--sp-3)',
			4: 'var(--sp-4)',
			5: 'var(--sp-5)',
			6: 'var(--sp-6)',
			8: 'var(--sp-8)'
		},
		borderRadius: {
			none: '0',
			sm: 'var(--r-sm)',
			md: 'var(--r-md)',
			lg: 'var(--r-lg)',
			full: 'var(--r-full)'
		},
		boxShadow: {
			1: 'var(--sh-1)',
			2: 'var(--sh-2)',
			none: 'none'
		},
		extend: {
			lineHeight: {
				tight: 'var(--lh-tight)',
				normal: 'var(--lh)'
			},
			transitionTimingFunction: {
				smooth: 'var(--ease)'
			},
			transitionDuration: {
				fast: 'var(--d-fast)',
				base: 'var(--d-base)'
			}
		}
	},
	plugins: []
};
