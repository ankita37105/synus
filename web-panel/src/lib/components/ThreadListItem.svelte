<script lang="ts">
  import Avatar from './Avatar.svelte';

  // ThreadListItem — states: default, active, unread.
  // Renders as a button so the whole row is keyboard-activatable.
  interface Props {
    title: string;
    preview?: string;
    timestamp?: Date | number | string;
    active?: boolean;
    unread?: number;
    avatarName?: string;
    avatarSrc?: string;
    onselect?: () => void;
  }
  let {
    title,
    preview = '',
    timestamp,
    active = false,
    unread = 0,
    avatarName,
    avatarSrc,
    onselect
  }: Props = $props();

  const hasUnread = $derived(unread > 0);

  const time = $derived.by(() => {
    if (timestamp == null) return '';
    const d = timestamp instanceof Date ? timestamp : new Date(timestamp);
    if (Number.isNaN(d.getTime())) return '';
    const sameDay = d.toDateString() === new Date().toDateString();
    return sameDay
      ? d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
      : d.toLocaleDateString([], { month: 'short', day: 'numeric' });
  });
</script>

<button
  class="item"
  class:item--active={active}
  class:item--unread={hasUnread}
  type="button"
  aria-current={active ? 'true' : undefined}
  onclick={() => onselect?.()}
>
  <Avatar name={avatarName ?? title} src={avatarSrc} size="md" />
  <span class="item__main">
    <span class="item__row">
      <span class="item__title">{title}</span>
      {#if time}<span class="item__time">{time}</span>{/if}
    </span>
    <span class="item__row">
      <span class="item__preview">{preview}</span>
      {#if hasUnread}
        <span class="item__badge" aria-label={`${unread} unread`}>
          {unread > 99 ? '99+' : unread}
        </span>
      {/if}
    </span>
  </span>
</button>

<style>
  .item {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    width: 100%;
    padding: var(--sp-2) var(--sp-3);
    background: transparent;
    border: none;
    border-radius: var(--r-md);
    color: var(--text);
    font-family: var(--font);
    text-align: left;
    cursor: pointer;
    transition: background var(--d-fast) var(--ease);
  }
  .item:hover {
    background: var(--bg-input);
  }
  .item--active {
    background: var(--accent);
  }
  .item--active:hover {
    background: var(--accent);
  }

  .item__main {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .item__row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .item__title {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-md);
    font-weight: 500;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .item__time {
    font-size: var(--fs-xs);
    color: var(--text-dim);
    flex: none;
  }
  .item__preview {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .item--unread .item__preview {
    color: var(--text);
  }
  .item__badge {
    flex: none;
    min-width: 20px;
    height: 20px;
    padding: 0 6px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    background: var(--accent);
    color: #ffffff;
    border-radius: var(--r-full);
    font-size: var(--fs-xs);
    font-weight: 600;
  }

  /* On an active row, invert colours for contrast. */
  .item--active .item__time,
  .item--active .item__preview {
    color: rgba(255, 255, 255, 0.82);
  }
  .item--active .item__badge {
    background: #ffffff;
    color: var(--accent);
  }
  @media (prefers-reduced-motion: reduce) {
    .item {
      transition: none;
    }
  }
</style>
