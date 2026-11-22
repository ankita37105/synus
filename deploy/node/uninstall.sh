#!/usr/bin/env bash
# Synus node uninstall. Removes the agent, the link daemon, their systemd units, the operator helpers
# (synus, synus-app, synus-uninstall), any sudoers drop-in and apt wrapper from older installs, the web
# sites the broker created (nginx synus-*.conf, then nginx is reloaded), the link state (node key,
# token) and all stored secrets. Your project files in /home/synus/synus are kept unless you pass --purge.
# Installed on the node as /usr/local/sbin/synus-uninstall (`synus uninstall`); served by the hub as /uninstall.sh.
#
#   sudo synus uninstall [--purge] [--yes]
#   curl -fsSL --proto '=https' https://HUB/uninstall.sh | sudo bash -s -- --yes [--purge]
#
#   --purge   also delete /home/synus/synus (projects, logs), the `synus` user, the Synus swapfile
#             and the install log
#   --yes     do not ask for confirmation (needed when piped)
#
# Idempotent: safe to run again after a partial uninstall. Does not remove system packages
# (git, ripgrep, uv, Docker, browser libraries, and a Node.js or ffmpeg from older installs) because
# other software may use them. Files the broker wrote under /etc/synus-managed are kept, and so are
# certificates and firewall rules it set up; delete them yourself if you no longer need them. The nginx
# sites the broker enabled (/etc/nginx/sites-enabled/synus-*.conf and the sites-available copies) ARE
# removed, because they proxy to apps that are going away; nginx is tested and reloaded afterwards.
# shellcheck disable=SC2016  # sh -c snippets are single-quoted on purpose
set -euo pipefail

SYNUS_USER="synus"
LINK_USER="synus-link"
SPOOL_GROUP="synus-spool"
SYNUS_HOME_DIR="/home/${SYNUS_USER}"
SYNUS_HOME="${SYNUS_HOME_DIR}/.synus"
SYNUS_WORKDIR="${SYNUS_HOME_DIR}/synus"
LINK_STATE="/var/lib/synus-link"
SPOOL="/var/spool/synus"
CRON_DECISIONS="/var/lib/synus-cron-decisions"
VAULT_USER="synus-vault"
VAULT_GROUP="synus-agent-vault"
VAULT_STATE="/var/lib/synus-vault"
VAULT_BROWSER_USER="synus-vault-browser"
VAULT_BROWSER_STATE="/var/lib/synus-vault-browser"
VAULT_BROWSER_DIR="/opt/synus-vault-browser"
INBOX="/var/lib/synus-inbox"
OUTBOX="/var/lib/synus-outbox"
MISSIONS="/var/lib/synus-missions"
ETC_DIR="/etc/synus"
INSTALL_LOG="/var/log/synus-install.log"
SWAPFILE="/swapfile.synus"
# Stopped first, in this order; any other /etc/systemd/system/synus-* unit (e.g. the broker's) after.
UNITS="synus-link.service synus-agent.service synus-vault-exec.socket synus-vault-exec@.service synus-vault-browser.socket synus-vault-browser@.service synus-apply.path synus-apply.service
  synus-agent-restart.path synus-agent-restart.service synus-agent-stop.path synus-agent-stop.service
  synus-link-swap.path synus-link-swap.service synus-host-update.path synus-host-update.service"

log() { printf '[synus-uninstall] %s\n' "$*"; }
die() { printf '[synus-uninstall] ERROR: %s\n' "$*" >&2; exit 1; }

usage() {
  # Printed from here, not read from $0: under `curl ... | bash -s` there is no script file.
  cat <<'USAGE'
Synus node uninstall: removes the agent, the link, their units, helpers, stored keys and logins.

  sudo synus uninstall [--purge] [--yes]
  curl -fsSL --proto '=https' https://HUB/uninstall.sh | sudo bash -s -- --yes [--purge]

  --purge   also delete /home/synus/synus (projects, logs), the synus user, the Synus swapfile and the install log
  --yes     do not ask for confirmation (needed when piped)
  -h, --help
USAGE
}

# Run a command as an account if it exists (file work inside a directory an account controls
# is done as that account: shred and friends follow symlinks).
as_user() {
  local u="$1"; shift
  id -u "$u" >/dev/null 2>&1 || return 0
  runuser -u "$u" -- env -i "PATH=/usr/bin:/bin" "$@"
}

# Every unit file the installer (or the broker section) created: /etc/systemd/system/synus-*.
all_units() {
  local u f
  for u in $UNITS; do printf '%s\n' "$u"; done
  for f in /etc/systemd/system/synus-*.service /etc/systemd/system/synus-*.path \
           /etc/systemd/system/synus-*.socket /etc/systemd/system/synus-*.timer; do
    [ -e "$f" ] || continue
    u="$(basename "$f")"
    case " $(printf '%s' "$UNITS" | tr '\n' ' ') " in *" $u "*) ;; *) printf '%s\n' "$u" ;; esac
  done
}

# Sites the broker wrote (nginx.site verb): synus-<name>.conf in sites-available and the enabled link.
# Reload only when something was removed and the remaining config is valid.
remove_nginx_sites() {
  local dir="${SYNUS_NGINX_DIR:-/etc/nginx}" f removed=0
  for f in "$dir"/sites-enabled/synus-*.conf "$dir"/sites-available/synus-*.conf; do
    [ -e "$f" ] || [ -L "$f" ] || continue
    rm -f -- "$f"
    removed=1
  done
  [ "$removed" -eq 1 ] || return 0
  log "removed the nginx sites Synus created"
  if command -v nginx >/dev/null 2>&1; then
    if nginx -t >/dev/null 2>&1; then
      systemctl reload nginx >/dev/null 2>&1 || log "could not reload nginx; run: systemctl reload nginx"
    else
      log "nginx -t fails after removing the sites; fix the remaining config, then reload nginx"
    fi
  fi
}

main() {
  PURGE=0
  ASSUME_YES=0
  local arg
  for arg in "$@"; do
    case "$arg" in
      --purge) PURGE=1 ;;
      --yes|-y) ASSUME_YES=1 ;;
      -h|--help) usage; exit 0 ;;
      *) printf '[synus-uninstall] ERROR: unknown option: %s\n' "$arg" >&2; usage >&2; exit 2 ;;
    esac
  done

  [ "$(id -u)" -eq 0 ] || die "run as root (use sudo, or run the command as root)"
  export PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

  if [ "$ASSUME_YES" -ne 1 ]; then
    { : < /dev/tty; } 2>/dev/null || die "no terminal to confirm on; re-run with --yes"
    printf 'This removes Synus from this server (agent, link, stored keys and logins).%s Continue? [y/N] ' \
      "$([ "$PURGE" -eq 1 ] && echo ' It ALSO deletes /home/synus/synus and the synus user.')" > /dev/tty
    local answer
    read -r answer < /dev/tty
    case "$answer" in y|Y|yes|YES) ;; *) die "aborted" ;; esac
  fi

  # Private Vault first: ask the daemon to overwrite and remove every record and key while it is still up.
  if [ -S /run/synus/vault.sock ] && [ -x /usr/local/bin/synus-vaultd ]; then
    log "wiping the Private Vault on this server"
    /usr/local/bin/synus-vaultd wipe >/dev/null 2>&1 || log "the vault daemon could not wipe itself; its files are removed below"
  fi

  log "stopping and disabling services"
  local unit units
  units="$(all_units)"
  for unit in $units; do
    systemctl disable --now "$unit" >/dev/null 2>&1 || true
  done
  for unit in $units; do
    rm -f "/etc/systemd/system/${unit}"
  done
  systemctl daemon-reload || true
  systemctl reset-failed >/dev/null 2>&1 || true

  # Apps the agent started with synus-app live in synus's user manager (lingering).
  if id -u "$SYNUS_USER" >/dev/null 2>&1; then
    log "stopping apps started by the agent"
    loginctl disable-linger "$SYNUS_USER" >/dev/null 2>&1 || true
    systemctl stop "user@$(id -u "$SYNUS_USER").service" >/dev/null 2>&1 || true
  fi

  remove_nginx_sites

  log "removing sudoers entry, apt wrapper, helpers and binaries"
  rm -f /etc/sudoers.d/synus /usr/local/sbin/synus-apt-install
  rm -f /usr/local/bin/synus-link /usr/local/bin/synus-link.prev /usr/local/bin/synus-link.new \
    /usr/local/bin/synus-secrets /usr/local/bin/synus-delegate /usr/local/bin/synus-send-file /usr/local/bin/synus-priv /usr/local/bin/synus-vaultd \
    /usr/local/bin/synus /usr/local/bin/synus-app
  rm -rf /usr/local/bin/synus-link.swap.*
  rm -f /usr/local/sbin/synus-host-update /etc/synus/auto-update /run/synus-host-update.lock
  rm -rf /run/synus-host-update.??????
  # Root helpers (synus-link-swap, the broker's, and this uninstaller itself; bash has already read it).
  local f
  for f in /usr/local/sbin/synus-*; do
    [ -e "$f" ] || [ -L "$f" ] || continue
    rm -f "$f"
  done
  rm -f /etc/apt/sources.list.d/synus-universe.list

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
  log "removing the vault state (${VAULT_STATE})"
  if [ -d "$VAULT_STATE" ] && [ ! -L "$VAULT_STATE" ]; then
    as_user "$VAULT_USER" sh -c 'find "$1" -type f ! -type l -exec shred -u {} + 2>/dev/null; true' _ "$VAULT_STATE"
  fi
  rm -rf "$VAULT_STATE" /run/synus /etc/tmpfiles.d/synus-vault.conf
  # The vault's own browser: its profiles (cookies of logged-in sites) and the root-owned Chromium copy.
  pkill -u "$VAULT_BROWSER_USER" >/dev/null 2>&1 || true
  rm -rf "$VAULT_BROWSER_STATE" "$VAULT_BROWSER_DIR" "${VAULT_BROWSER_DIR}.new"
  rm -rf "$LINK_STATE" "$SPOOL" "$CRON_DECISIONS" "$INBOX" "$OUTBOX" "$MISSIONS" "$ETC_DIR"   # rm -rf never follows symlinks (also drops proxy.env)
  # The root broker's queue, grants and used-approval records (files it wrote in /etc/synus-managed stay).
  rm -rf /var/spool/synus-broker /var/lib/synus-broker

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
  if id -u "$VAULT_USER" >/dev/null 2>&1; then
    userdel "$VAULT_USER" >/dev/null 2>&1 || true
  fi
  if id -u "$VAULT_BROWSER_USER" >/dev/null 2>&1; then
    userdel "$VAULT_BROWSER_USER" >/dev/null 2>&1 || true
  fi
  if getent group "$VAULT_GROUP" >/dev/null; then groupdel "$VAULT_GROUP" >/dev/null 2>&1 || true; fi

  if [ "$PURGE" -eq 1 ]; then
    log "purging ${SYNUS_WORKDIR} and the ${SYNUS_USER} user"
    rm -rf "$SYNUS_WORKDIR"
    if id -u "$SYNUS_USER" >/dev/null 2>&1; then
      userdel --remove "$SYNUS_USER" >/dev/null 2>&1 || userdel "$SYNUS_USER" || true
      rm -rf "$SYNUS_HOME_DIR"
    fi
    if getent group "$SPOOL_GROUP" >/dev/null; then groupdel "$SPOOL_GROUP" >/dev/null 2>&1 || true; fi
    if grep -q "^${SWAPFILE} .*# synus-swap" /etc/fstab 2>/dev/null; then
      log "removing the Synus swapfile ${SWAPFILE}"
      swapoff "$SWAPFILE" >/dev/null 2>&1 || true
      sed -i "\#^${SWAPFILE} .*\# synus-swap#d" /etc/fstab
      [ -L "$SWAPFILE" ] || rm -f "$SWAPFILE"
    fi
    rm -f "$INSTALL_LOG"
  else
    log "kept ${SYNUS_WORKDIR} (use --purge to delete it)"
    if grep -q "^${SWAPFILE} " /etc/fstab 2>/dev/null; then log "kept the swapfile ${SWAPFILE} (use --purge to remove it)"; fi
  fi

  log "done. Remove the server from the Synus app too if you have not already."
}

main "$@"
