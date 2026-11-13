#!/bin/bash
# Prints the "# --- broker (U21) ---" section for deploy/node/install.sh, with synus-broker and its
# units embedded verbatim (install.sh is served as one file, so it cannot fetch them separately).
# The whole section is install_broker(); install.sh calls it between install_units and start_services.
#   bash deploy/node/broker/render-install-section.sh > section.txt
# test-broker.sh fails when the copy inside install.sh is out of date with this directory.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
if grep -qx 'SYNUS_BROKER_EOF' "$HERE/synus-broker"; then echo "synus-broker contains the heredoc marker" >&2; exit 1; fi

cat <<'HEAD'
# --- broker (U21) ---
# Privileged operations broker (decision 1: scoped root broker, mandatory approval, no full-sudo option).
# /usr/local/sbin/synus-broker is the only root path for system changes the agent asks for. It runs from
# synus-broker.path, accepts only requests synus-link queued after the user approved that exact request
# in chat (single-use grant bound to the request's sha256), and only a fixed verb allowlist (apt,
# allowlisted systemctl units, nginx sites, certbot, ufw, files under /etc/synus-managed).
# Generated from deploy/node/broker/ by render-install-section.sh: edit those files, not this block.
# Idempotent; does not start the agent. Uninstall removes synus-* units and /usr/local/sbin/synus-*.
install_broker() {
  STEP_CODE="broker_failed"
  local spool="/var/spool/synus-broker" state="/var/lib/synus-broker" managed="/etc/synus-managed"
  no_symlink "$spool" "$spool/new" "$spool/requests" "$spool/approvals" "$spool/responses" \
    "$state" "$managed" "$managed/systemd" /usr/local/sbin/synus-broker
  install -d -m 0750 -o root -g "$LINK_USER" "$spool" || fail broker_failed "cannot create $spool"
  install -d -m 0700 -o "$LINK_USER" -g "$LINK_USER" "$spool/new"
  install -d -m 0730 -o root -g "$LINK_USER" "$spool/requests" "$spool/approvals"
  install -d -m 0750 -o root -g "$LINK_USER" "$spool/responses"
  install -d -m 0700 -o root -g root "$state"
  install -d -m 0755 -o root -g root "$managed" "$managed/systemd"

  cat > "$TMP/synus-broker" <<'SYNUS_BROKER_EOF'
HEAD
cat "$HERE/synus-broker"
cat <<'MID'
SYNUS_BROKER_EOF
  bash -n "$TMP/synus-broker" || fail broker_failed "the broker script failed its syntax check"
  install -m 0755 -o root -g root "$TMP/synus-broker" /usr/local/sbin/synus-broker

  cat > /etc/systemd/system/synus-broker.path <<'SYNUS_BROKER_EOF'
MID
cat "$HERE/synus-broker.path"
cat <<'MID'
SYNUS_BROKER_EOF
  cat > /etc/systemd/system/synus-broker.service <<'SYNUS_BROKER_EOF'
MID
cat "$HERE/synus-broker.service"
cat <<'TAIL'
SYNUS_BROKER_EOF
  chmod 644 /etc/systemd/system/synus-broker.path /etc/systemd/system/synus-broker.service
  # start_services reloads systemd later; the path unit has to be known now so it is watching the queue
  # before the first agent run.
  systemctl daemon-reload
  systemctl enable --now synus-broker.path >/dev/null || fail broker_failed "could not start synus-broker.path"
}
# --- end broker (U21) ---
TAIL
