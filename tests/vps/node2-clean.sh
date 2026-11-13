#!/usr/bin/env bash
# Run inside the node-2 clone distro by run-wsl.sh: remove what the clone inherited from node 1.
# It boots with node 1's hub/TLS/stub units and shares localhost with the main distro, so a stale hub there
# would answer on :8443 / :18642 instead of the real one.
[ -x /usr/local/sbin/synus-uninstall ] && /usr/local/sbin/synus-uninstall --yes >/dev/null 2>&1
for u in $(systemctl list-units --all --plain --no-legend 'synus-vps-*' 'vpstest-*' | awk '{print $1}'); do
  systemctl disable --now "$u" >/dev/null 2>&1
done
rm -f /etc/systemd/system/synus-vps-* /etc/systemd/system/vpstest-* \
  /etc/systemd/system/multi-user.target.wants/synus-vps-* /etc/systemd/system/multi-user.target.wants/vpstest-*
systemctl daemon-reload
exit 0
