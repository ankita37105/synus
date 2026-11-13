#!/usr/bin/env bash
# One-time (idempotent) preparation of the WSL Ubuntu-24.04 distro for the real-install smoke test.
# Runs INSIDE WSL as root; run-wsl.sh calls it:   wsl -d Ubuntu-24.04 -u root -- bash tests/vps/setup-wsl.sh
#
# Installs: build-essential (CGO for the hub), Go (pinned, sha256-checked from dl.google.com),
# openssh-server (configured for port 2222, NOT started here: run-wsl.sh starts it in the distro that
# hosts node 2), shellcheck, rsync, jq, python3-venv + a driver venv (/opt/synus-vps/venv: PyNaCl,
# websockets, cryptography), and the test sudo user `vpsadmin` (random password, root-only file).
# Makes sure /etc/wsl.conf has systemd=true (prints RESTART_NEEDED if it had to change it).
set -euo pipefail

GO_VERSION="${VPS_GO_VERSION:-1.27.3}"
STATE=/opt/synus-vps
SSH_USER=vpsadmin
SSH_PORT=2222

log() { printf '[vps-setup] %s\n' "$*"; }
[ "$(id -u)" -eq 0 ] || { echo "setup-wsl.sh must run as root" >&2; exit 2; }
mkdir -p "$STATE"
chmod 755 "$STATE"

# ---- systemd in WSL
if ! grep -Eq '^[[:space:]]*systemd[[:space:]]*=[[:space:]]*true' /etc/wsl.conf 2>/dev/null; then
  if grep -q '^\[boot\]' /etc/wsl.conf 2>/dev/null; then
    sed -i '/^\[boot\]/a systemd=true' /etc/wsl.conf
  else
    printf '[boot]\nsystemd=true\n' >> /etc/wsl.conf
  fi
  log "wrote systemd=true to /etc/wsl.conf"
  echo RESTART_NEEDED
fi
if [ "$(ps -p 1 -o comm= 2>/dev/null)" != systemd ]; then
  log "PID 1 is not systemd yet: run 'wsl --terminate Ubuntu-24.04' and start again"
  echo RESTART_NEEDED
fi

# ---- packages
export DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=a
want=(build-essential openssh-server shellcheck rsync jq python3-venv python3-pip ca-certificates curl git openssl sudo)
missing=()
for p in "${want[@]}"; do dpkg-query -W -f='${Status}' "$p" 2>/dev/null | grep -q 'install ok installed' || missing+=("$p"); done
if [ "${#missing[@]}" -gt 0 ]; then
  log "apt install ${missing[*]}"
  apt-get -o DPkg::Lock::Timeout=600 update -qq
  apt-get -o DPkg::Lock::Timeout=600 install -y -qq "${missing[@]}" >/dev/null
fi

# ---- Go
if [ "$(/usr/local/go/bin/go version 2>/dev/null | awk '{print $3}')" != "go${GO_VERSION}" ]; then
  tgz="go${GO_VERSION}.linux-amd64.tar.gz"
  dl="$(mktemp -d)"
  log "downloading $tgz"
  curl -fsSL --proto '=https' -o "$dl/$tgz" "https://dl.google.com/go/$tgz"
  want_sha="$(curl -fsSL --proto '=https' "https://dl.google.com/go/$tgz.sha256" | tr -d '[:space:]')"
  got_sha="$(sha256sum "$dl/$tgz" | cut -d' ' -f1)"
  [ -n "$want_sha" ] && [ "$want_sha" = "$got_sha" ] || { echo "Go tarball sha256 mismatch ($got_sha != $want_sha)" >&2; exit 1; }
  rm -rf /usr/local/go
  tar -C /usr/local -xzf "$dl/$tgz"
  rm -rf "$dl"
fi
ln -sf /usr/local/go/bin/go /usr/local/bin/go
ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt
log "$(go version)"

# ---- driver venv
if ! "$STATE/venv/bin/python" -c 'import nacl, websockets, cryptography' 2>/dev/null; then
  log "creating driver venv $STATE/venv"
  python3 -m venv "$STATE/venv"
  "$STATE/venv/bin/pip" install -q --upgrade pip
  "$STATE/venv/bin/pip" install -q pynacl websockets cryptography
fi

# ---- test sudo user for SSH provisioning (non-root, password login, full sudo with password)
if ! id "$SSH_USER" >/dev/null 2>&1; then
  useradd -m -s /bin/bash "$SSH_USER"
  usermod -aG sudo "$SSH_USER"
  log "created user $SSH_USER (member of sudo)"
fi
if [ ! -s "$STATE/ssh-user.pw" ]; then
  ( umask 077; head -c 18 /dev/urandom | base64 | tr -d '/+=' > "$STATE/ssh-user.pw" )
fi
chmod 600 "$STATE/ssh-user.pw"
echo "${SSH_USER}:$(cat "$STATE/ssh-user.pw")" | chpasswd

# ---- sshd on 2222 (configured, not started: only one distro may listen on 2222, WSL distros share
#      the network namespace)
cat > /etc/ssh/sshd_config.d/50-synus-vps-test.conf <<EOF
# synus tests/vps: real sshd for the SSH-provisioning step
Port ${SSH_PORT}
PasswordAuthentication yes
KbdInteractiveAuthentication no
PermitRootLogin no
EOF
ssh-keygen -A >/dev/null 2>&1 || true
# Ubuntu 24.04 uses socket activation; the generator picks the port up from sshd_config.
systemctl daemon-reload || true
systemctl disable --now ssh.socket ssh.service >/dev/null 2>&1 || true

log "done"
