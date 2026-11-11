---
name: server-hardening-checklist
description: "Audit and harden the user's own VPS (ufw, fail2ban, SSH, unattended-upgrades). Use on a new server or when asked to lock a box down."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [security, hardening, ufw, fail2ban, ssh, unattended-upgrades, vps]
    related_skills: [vps-deploy-caddy, monitoring, backups, secrets-hygiene-audit]
---

# Server hardening checklist (defensive only)

Use when the user asks to secure their VPS, after first setup, or after a suspicious login. Only the server you run on (or another server the user says they own). Never scan or probe anyone else.

Audit first, report, then change things only with approval. Firewall, SSH, and user changes are always "ask first" (SYNUS.md section 7), whatever the permission rules say.

## Inputs to ask for
- Which ports must stay reachable (SSH port, 80/443, anything else and why).
- How the user logs in: SSH key or password? From fixed IPs? Do they have provider console / rescue access if SSH breaks?
- Is anything else running on the box that you must not disturb?

## 1. Audit (read-only, no sudo needed for most)
```bash
mkdir -p ~/synus/outputs/hardening && cd ~/synus/outputs/hardening
. /etc/os-release; echo "$PRETTY_NAME"; uname -r; uptime
sudo -n true 2>/dev/null && echo "sudo: yes" || echo "sudo: limited"
ss -tulpn 2>/dev/null | awk 'NR==1 || $5 !~ /^(127\.|\[::1\])/'   # listeners not on loopback
sudo -n ufw status verbose 2>&1 | head -20
systemctl is-active fail2ban unattended-upgrades ssh sshd 2>/dev/null
sudo -n sshd -T 2>/dev/null | grep -Ei '^(port|permitrootlogin|passwordauthentication|kbdinteractiveauthentication|pubkeyauthentication|maxauthtries|x11forwarding|allowusers)\b'
apt list --upgradable 2>/dev/null | tail -n +2 | wc -l          # pending updates
[ -f /var/run/reboot-required ] && echo "reboot required"
awk -F: '$3==0{print "uid0:",$1}' /etc/passwd
last -n 10 2>/dev/null; sudo -n journalctl -u ssh -u sshd --since -1d 2>/dev/null | grep -c 'Failed password'
```
Write findings to `report.md`: each item = status (ok / risk / unknown), evidence line, proposed fix, impact. Send the summary and the exact proposed commands to the user; wait for approval.

## 2. Fixes (after approval, needs sudo)
Before touching SSH or the firewall: keep the current session open, confirm the user can log in with a key, and know the SSH port (`sshd -T | grep ^port`).

**Updates + unattended security upgrades**
```bash
sudo apt-get update && sudo apt-get -y upgrade
sudo apt-get install -y unattended-upgrades apt-listchanges
sudo dpkg-reconfigure -f noninteractive unattended-upgrades
cat /etc/apt/apt.conf.d/20auto-upgrades     # both lines should be "1"
sudo unattended-upgrade --dry-run -d 2>&1 | tail -5
```
Ask before any reboot; it takes down every service on the box.

**Firewall (ufw)**. Allow SSH before enabling, or you lock everyone out.
```bash
sudo apt-get install -y ufw
sudo ufw default deny incoming && sudo ufw default allow outgoing
sudo ufw allow 22/tcp            # use the real SSH port; or: sudo ufw limit 22/tcp
sudo ufw allow 80/tcp && sudo ufw allow 443/tcp   # only if serving web
sudo ufw --force enable && sudo ufw status numbered
```
Docker note: published container ports bypass ufw. Bind containers to `127.0.0.1:<port>:<port>` and expose through the reverse proxy.

**fail2ban**
```bash
sudo apt-get install -y fail2ban python3-systemd   # python3-systemd needed for backend = systemd
sudo tee /etc/fail2ban/jail.local >/dev/null <<'EOF'
[DEFAULT]
bantime = 1h
findtime = 10m
maxretry = 5
backend = systemd
[sshd]
enabled = true
EOF
sudo systemctl enable --now fail2ban && sudo fail2ban-client status sshd
```
Add the user's own static IP to `ignoreip` if they have one.

**SSH**. Use a drop-in, never rewrite the main file:
```bash
sudo tee /etc/ssh/sshd_config.d/10-synus-hardening.conf >/dev/null <<'EOF'
PermitRootLogin no
PasswordAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes
MaxAuthTries 3
X11Forwarding no
EOF
sudo sshd -t && { sudo systemctl reload ssh 2>/dev/null || sudo systemctl reload sshd; }
sudo sshd -T | grep -Ei '^(permitrootlogin|passwordauthentication|kbdinteractiveauthentication)'   # confirm effective values
```
sshd uses the FIRST value it reads, and drop-ins load in name order. Ubuntu cloud images ship `50-cloud-init.conf` with `PasswordAuthentication yes`, so the Synus file is named `10-...` to load first. Check `ls /etc/ssh/sshd_config.d/` for other files that set the same keys.
Only disable password auth after confirming a working key login for every account that needs access (`~/.ssh/authorized_keys` non-empty). Ask the user to open a NEW SSH session and confirm it works before you close anything. Changing the SSH port is optional obscurity; if done, open the new port in ufw first.

## 3. Verify
```bash
sudo ufw status verbose; sudo fail2ban-client status sshd
sudo sshd -T | grep -Ei '^(permitrootlogin|passwordauthentication)'
systemctl is-enabled unattended-upgrades
```
From outside (user's machine or a host they own): `ssh -o PreferredAuthentications=password -o PubkeyAuthentication=no user@host` must be refused; only intended ports answer.

## Definition of done
- `report.md` in `~/synus/outputs/hardening/` with before/after per item and every command run.
- Firewall active with only approved ports; no database/admin/debug ports public.
- fail2ban running with sshd jail; unattended security upgrades enabled.
- Root login and password SSH off (if approved), user confirmed a fresh login works.
- Rollback noted: `sudo rm /etc/ssh/sshd_config.d/10-synus-hardening.conf && sudo systemctl reload ssh`; for ufw, `sudo ufw status numbered` then `sudo ufw delete <n>` / `sudo ufw allow <port>/tcp` to correct rules. Do not disable the firewall (SYNUS.md section 7); only the user may decide that.

## Pitfalls
- Locking out SSH: enabling ufw without the SSH rule, or disabling passwords before keys work. Provider console is the only recovery.
- Cloud providers may also have a network firewall/security group; ufw does not change it. Tell the user.
- `sshd -t`/`sshd -T` failing with "Missing privilege separation directory: /run/sshd" (socket-activated ssh on 24.04): `sudo mkdir -p /run/sshd` and rerun.
- `ssh.socket` activation (Ubuntu 22.10+): port changes need `systemctl daemon-reload && systemctl restart ssh.socket`.
- Do not install heavy IDS/AV suites unasked; they cost RAM on small VPSes.

## Safety
- Defensive only on the user's own machine. No port scans of other hosts, no exploit tools.
- Ask first for every firewall, SSH, user-account, or reboot action. If `sudo -n` is refused, hand off the exact commands instead.
- Never paste private keys, passwords, or vault values into reports or chat.
