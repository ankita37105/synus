<script lang="ts">
  // Spinner — sizes: sm, md. Pure CSS, accessible (role=status).
  interface Props {
    size?: 'sm' | 'md';
    label?: string;
  }
  let { size = 'md', label = 'Loading' }: Props = $props();
</script>

<span
  class="spinner spinner--{size}"
  role="status"
  aria-live="polite"
  aria-label={label}
>
  <span class="sr-only">{label}</span>
</span>

<style>
  .spinner {
    display: inline-block;
    border-radius: var(--r-full);
    border: 2px solid var(--bg-input);
    border-top-color: var(--accent);
    animation: spin 700ms linear infinite;
    vertical-align: middle;
  }
  .spinner--sm {
    width: 14px;
    height: 14px;
  }
  .spinner--md {
    width: 22px;
    height: 22px;
    border-width: 3px;
  }
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    padding: 0;
    margin: -1px;
    overflow: hidden;
    clip: rect(0 0 0 0);
    white-space: nowrap;
    border: 0;
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .spinner {
      animation-duration: 1600ms;
    }
  }
</style>
