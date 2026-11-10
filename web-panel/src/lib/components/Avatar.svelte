<script lang="ts">
  // Avatar — sizes: sm, md, lg. Shows an image, or initials with a deterministic
  // background colour derived from the name.
  interface Props {
    name?: string;
    src?: string;
    size?: 'sm' | 'md' | 'lg';
    alt?: string;
  }
  let { name = '', src, size = 'md', alt }: Props = $props();

  let failed = $state(false);

  const initials = $derived(
    name
      .trim()
      .split(/\s+/)
      .slice(0, 2)
      .map((w) => w[0]?.toUpperCase() ?? '')
      .join('') || '?'
  );

  // Deterministic hue from the name so each user keeps a stable colour.
  const hue = $derived.by(() => {
    let h = 0;
    for (let i = 0; i < name.length; i++) h = (h * 31 + name.charCodeAt(i)) % 360;
    return h;
  });

  const showImg = $derived(!!src && !failed);
</script>

<span
  class="avatar avatar--{size}"
  style:background={showImg ? 'transparent' : `hsl(${hue} 52% 42%)`}
  role="img"
  aria-label={alt ?? (name ? `${name}'s avatar` : 'avatar')}
  title={name || undefined}
>
  {#if showImg}
    <img class="avatar__img" {src} alt="" onerror={() => (failed = true)} />
  {:else}
    <span class="avatar__initials" aria-hidden="true">{initials}</span>
  {/if}
</span>

<style>
  .avatar {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex: none;
    border-radius: var(--r-full);
    overflow: hidden;
    color: #ffffff;
    font-weight: 600;
    line-height: 1;
    text-transform: uppercase;
    user-select: none;
  }
  .avatar--sm {
    width: 28px;
    height: 28px;
    font-size: var(--fs-xs);
  }
  .avatar--md {
    width: 40px;
    height: 40px;
    font-size: var(--fs-sm);
  }
  .avatar--lg {
    width: 56px;
    height: 56px;
    font-size: var(--fs-lg);
  }
  .avatar__img {
    width: 100%;
    height: 100%;
    object-fit: cover;
  }
</style>
