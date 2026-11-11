#!/usr/bin/env bash
# Synus node uninstall. Removes the agent, the link daemon, their systemd units, the apt wrapper and
# sudoers drop-in, the link state (node key, token) and all stored secrets. Your project files in
# /home/synus/synus are kept unless you pass --purge.
#
#   sudo bash uninstall.sh [--purge] [--yes]
#
#   --purge   also delete /home/synus/synus (projects, logs) and the `synus` user itself
#   --yes     do not ask for confirmation (needed when piped, e.g. curl ... | sudo bash -s -- --yes)
#
# Idempotent: safe to run again after a partial uninstall. Does not remove system packages
# (git, ripgrep, uv, Docker, and a Node.js or ffmpeg from older installs) because other software may use them.
set -euo pipefail

SYNUS_USER="synus"
LINK_USER="synus-link"
SPOOL_GROUP="synus-spool"
SYNUS_HOME_DIR="/home/${SYNUS_USER}"
SYNUS_HOME="${SYNUS_HOME_DIR}/.synus"
SYNUS_WORKDIR="${SYNUS_HOME_DIR}/synus"
LINK_STATE="/var/lib/synus-link"
SPOOL="/var/spool/synus"
ETC_DIR="/etc/synus"
UNITS="synus-link.service synus-agent.service synus-apply.path synus-apply.service
  synus-agent-restart.path synus-agent-restart.service synus-agent-stop.path synus-agent-stop.service
  synus-link-swap.path synus-link-swap.service"

log() { printf '[synus-uninstall] %s\n' "$*"; }
die() { printf '[synus-uninstall] ERROR: %s\n' "$*" >&2; exit 1; }

# Run a command as an account if it exists (file work inside a directory an account controls
# is done as that account: shred and friends follow symlinks).
as_user() {
  local u="$1"; shift
  id -u "$u" >/dev/null 2>&1 || return 0
  runuser -u "$u" -- env -i "PATH=/usr/bin:/bin" "$@"
}

main() {
  PURGE=0
  ASSUME_YES=0
  local arg
  for arg in "$@"; do
    case "$arg" in
      --purge) PURGE=1 ;;
      --yes|-y) ASSUME_YES=1 ;;
      -h|--help) sed -n '2,13p' "$0" 2>/dev/null || true; exit 0 ;;
      *) die "unknown option: $arg" ;;
    esac
  done

  [ "$(id -u)" -eq 0 ] || die "run as root (use sudo)"
  export PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

  if [ "$ASSUME_YES" -ne 1 ]; then
    [ -r /dev/tty ] || die "no terminal to confirm on; re-run with --yes"
    printf 'This removes Synus from this server (agent, link, stored keys and logins).%s Continue? [y/N] ' \
      "$([ "$PURGE" -eq 1 ] && echo ' It ALSO deletes /home/synus/synus and the synus user.')" > /dev/tty
    local answer
    read -r answer < /dev/tty
    case "$answer" in y|Y|yes|YES) ;; *) die "aborted" ;; esac
  fi

  log "stopping services"
  local unit
  for unit in $UNITS; do
    systemctl disable --now "$unit" >/dev/null 2>&1 || true
  done
  for unit in $UNITS; do
    rm -f "/etc/systemd/system/${unit}"
  done
  systemctl daemon-reload || true
  systemctl reset-failed >/dev/null 2>&1 || true

  log "removing sudoers entry, apt wrapper and binaries"
  rm -f /etc/sudoers.d/synus /usr/local/sbin/synus-apt-install
  rm -f /usr/local/bin/synus-link /usr/local/bin/synus-link.prev /usr/local/bin/synus-secrets /usr/local/bin/synus-delegate /usr/local/sbin/synus-link-swap
  rm -rf /usr/local/bin/synus-link.swap.*

  # Stray processes must not keep files open.
  local u
  for u in "$LINK_USER" "$SYNUS_USER"; do
    if id -u "$u" >/dev/null 2>&1; then
      pkill -u "$u" >/dev/null 2>&1 || true
      sleep 1
      pkill -9 -u "$u" >/dev/null 2>&1 || true
    fi
  done

  log "removing link state (${LINK_STATE}) and spool"
  if [ -d "$LINK_STATE" ] && [ ! -L "$LINK_STATE" ]; then
    as_user "$LINK_USER" sh -c 'for f in "$1"/key "$1"/state.json "$1"/agent-api-key; do
      [ -f "$f" ] && [ ! -L "$f" ] && shred -u "$f" 2>/dev/null; done; true' _ "$LINK_STATE"
  fi
  rm -rf "$LINK_STATE" "$SPOOL" "$ETC_DIR"   # rm -rf never follows symlinks

  log "removing ${SYNUS_HOME} (agent, venvs, stored secrets)"
  if [ -d "$SYNUS_HOME" ] && [ ! -L "$SYNUS_HOME" ]; then
    # Best-effort overwrite of the secret files first, as their owner.
    as_user "$SYNUS_USER" sh -c 'for f in "$1"/.env "$1"/secrets/env.json "$1"/link/key "$1"/link/state.json; do
      [ -f "$f" ] && [ ! -L "$f" ] && shred -u "$f" 2>/dev/null; done; true' _ "$SYNUS_HOME"
  fi
  rm -rf "$SYNUS_HOME"

  if id -u "$LINK_USER" >/dev/null 2>&1; then
    userdel "$LINK_USER" >/dev/null 2>&1 || true
  fi

  if [ "$PURGE" -eq 1 ]; then
    log "purging ${SYNUS_WORKDIR} and the ${SYNUS_USER} user"
    rm -rf "$SYNUS_WORKDIR"
    if id -u "$SYNUS_USER" >/dev/null 2>&1; then
      userdel --remove "$SYNUS_USER" >/dev/null 2>&1 || userdel "$SYNUS_USER" || true
      rm -rf "$SYNUS_HOME_DIR"
    fi
    getent group "$SPOOL_GROUP" >/dev/null && groupdel "$SPOOL_GROUP" >/dev/null 2>&1 || true
  else
    log "kept ${SYNUS_WORKDIR} (use --purge to delete it)"
  fi

  log "done. Remove the server from the Synus app too if you have not already."
}

main "$@"
