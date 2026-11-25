/**
 * Tailwind maps onto the CSS variables in src/lib/styles/tokens.css, so dark/light
 * switching (data-theme on <html>) needs no per-utility variants.
 * Keep existing names: many components use them. Add new names, never rename.
 * @type {import('tailwindcss').Config}
 */
import plugin from 'tailwindcss/plugin';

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
			active: 'var(--active)',
			panel: 'var(--panel)',
			border: 'var(--border)',
			'border-strong': 'var(--border-strong)',
			fg: 'var(--text)',
			'fg-2': 'var(--text-2)',
			muted: 'var(--muted)',
			subtle: 'var(--subtle)',
			accent: 'var(--accent)',
			'accent-hover': 'var(--accent-hover)',
			'accent-soft': 'var(--accent-soft)',
			'on-accent': 'var(--on-accent)',
			ring: 'var(--ring)',
			inverse: 'var(--inverse)',
			'on-inverse': 'var(--on-inverse)',
			running: 'var(--st-running)',
			waiting: 'var(--st-waiting)',
			done: 'var(--st-done)',
			danger: 'var(--st-error)',
			'running-soft': 'var(--st-running-soft)',
			'waiting-soft': 'var(--st-waiting-soft)',
			'done-soft': 'var(--st-done-soft)',
			'danger-soft': 'var(--st-error-soft)',
			'on-waiting': 'var(--on-waiting)',
			'input-border': 'var(--input-border)',
			'input-border-hover': 'var(--input-border-hover)',
			overlay: 'var(--overlay)',
			'bubble-user': 'var(--bubble-user)',
			'on-bubble-user': 'var(--on-bubble-user)',
			'bubble-bot': 'var(--bubble-bot)'
		},
		borderRadius: {
			none: '0',
			sm: 'var(--r-sm)',
			ctl: 'var(--r-ctl)',
			DEFAULT: 'var(--r-md)',
			md: 'var(--r-md)',
			card: 'var(--r-card)',
			lg: 'var(--r-lg)',
			xl: 'var(--r-xl)',
			island: 'var(--r-island)',
			full: 'var(--r-full)'
		},
		fontFamily: {
			sans: 'var(--font-sans)',
			mono: 'var(--font-mono)'
		},
		fontSize: {
			micro: ['11px', { lineHeight: '1.35' }],
			meta: ['12px', { lineHeight: '1.4' }],
			xs: ['12px', { lineHeight: '1.5' }],
			sm: ['13px', { lineHeight: '1.5' }],
			label: ['14px', { lineHeight: '1.4', fontWeight: '525' }],
			base: ['15px', { lineHeight: '1.6' }],
			title: ['20px', { lineHeight: '1.3', fontWeight: '650' }],
			display: ['clamp(34px, 6vw, 56px)', { lineHeight: '1.04', fontWeight: '650' }]
		},
		letterSpacing: { tight: '-0.01em', tighter: '-0.03em', normal: '0', wide: '0.04em' },
		extend: {
			ringColor: { DEFAULT: 'var(--ring)' },
			ringOffsetColor: { DEFAULT: 'var(--bg)' },
			fontWeight: { normal: '425', medium: '525', semibold: '650' },
			maxWidth: { col: 'var(--col-w)' },
			width: {
				sidebar: 'var(--sidebar-w)',
				sidebar2: 'var(--sidebar-w2)',
				rail: 'var(--rail-w)',
				panel: 'var(--panel-w)',
				tile: 'var(--tile)'
			},
			zIndex: {
				base: 'var(--z-base)',
				sticky: 'var(--z-sticky)',
				panel: 'var(--z-panel)',
				popover: 'var(--z-popover)',
				modal: 'var(--z-modal)',
				toast: 'var(--z-toast)'
			},
			boxShadow: { pop: 'var(--pop-shadow)', island: 'var(--island-shadow)' },
			transitionTimingFunction: { out: 'var(--ease)' },
			transitionDuration: {
				DEFAULT: '160ms',
				fast: '120ms',
				slow: '240ms',
				slower: '320ms'
			}
		}
	},
	plugins: [
		// `coarse:` = touch screens (finger-sized targets: 44px)
		plugin(({ addVariant }) => addVariant('coarse', '@media (pointer: coarse)'))
	]
};
