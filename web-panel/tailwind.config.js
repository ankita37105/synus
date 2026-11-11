/**
 * Tailwind maps onto the CSS variables in src/lib/styles/tokens.css, so dark/light
 * switching (data-theme on <html>) needs no per-utility variants.
 * @type {import('tailwindcss').Config}
 */
export default {
	content: ['./src/**/*.{html,js,svelte,ts}'],
	theme: {
		colors: {
			transparent: 'transparent',
			current: 'currentColor',
			bg: 'var(--bg)',
			sidebar: 'var(--sidebar)',
			surface: 'var(--surface)',
			raised: 'var(--raised)',
			hover: 'var(--hover)',
			border: 'var(--border)',
			'border-strong': 'var(--border-strong)',
			fg: 'var(--text)',
			muted: 'var(--muted)',
			subtle: 'var(--subtle)',
			accent: 'var(--accent)',
			'accent-soft': 'var(--accent-soft)',
			'on-accent': 'var(--on-accent)',
			inverse: 'var(--inverse)',
			'on-inverse': 'var(--on-inverse)',
			running: 'var(--st-running)',
			waiting: 'var(--st-waiting)',
			done: 'var(--st-done)',
			danger: 'var(--st-error)'
		},
		borderRadius: {
			none: '0',
			sm: 'var(--r-sm)',
			DEFAULT: 'var(--r-md)',
			md: 'var(--r-md)',
			lg: 'var(--r-lg)',
			xl: 'var(--r-xl)',
			full: 'var(--r-full)'
		},
		fontFamily: {
			sans: 'var(--font-sans)',
			mono: 'var(--font-mono)'
		},
		fontSize: {
			xs: ['12px', { lineHeight: '1.5' }],
			sm: ['13px', { lineHeight: '1.5' }],
			label: ['14px', { lineHeight: '1.4', fontWeight: '500' }],
			base: ['15px', { lineHeight: '1.6' }],
			title: ['20px', { lineHeight: '1.3', fontWeight: '600' }],
			display: ['clamp(34px, 6vw, 56px)', { lineHeight: '1.04', fontWeight: '600' }]
		},
		letterSpacing: { tight: '-0.01em', tighter: '-0.03em', normal: '0', wide: '0.04em' },
		extend: {
			maxWidth: { col: 'var(--col-w)' },
			width: { sidebar: 'var(--sidebar-w)' },
			boxShadow: { pop: 'var(--pop-shadow)' },
			transitionTimingFunction: { out: 'var(--ease)' },
			transitionDuration: { DEFAULT: '160ms' }
		}
	},
	plugins: []
};
