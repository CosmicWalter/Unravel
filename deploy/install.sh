#!/bin/sh
# Install after unpacking the release. OpenCode and dws are separate downloads.
set -eu
cd "$(dirname "$0")"
if [ "$(uname -s)" = Darwin ]; then
  mkdir -p "$HOME/.local/bin"
  install -m 0755 ../unravel "$HOME/.local/bin/unravel"
  echo 'Installed for this user. Run ~/.local/bin/unravel -demo'
  exit 0
fi
if [ "$(id -u)" != 0 ]; then
  echo 'Linux system service installation requires root.' >&2
  exit 1
fi
base=${UNRAVEL_ROOT:-/srv/unravel}
case "$base" in /*) ;; *) echo 'An absolute path is required' >&2; exit 1;; esac
case "$base" in *[!a-zA-Z0-9_./-]*|/|*/../*|*/..) echo 'Invalid service root' >&2; exit 1;; esac
host=${UNRAVEL_HOST:-localhost}
case "$host" in *[!a-zA-Z0-9.-]*) echo 'Invalid host' >&2; exit 1;; esac
install -d -m 0755 "$base" "$base/bin"
for account in unravel unravel-agent; do
  id "$account" >/dev/null 2>&1 || useradd --system --user-group --no-create-home --home-dir "$base/$account" --shell /usr/sbin/nologin "$account"
done
install -d -m 0700 -o unravel -g unravel "$base/state"
install -d -m 0700 -o unravel-agent -g unravel-agent "$base/agent"
install -d -m 0750 -o unravel -g unravel-agent "$base/sources"
install -d -m 0700 "$base/secrets"
if [ -f ../unravel ]; then
  install -m 0755 ../unravel "$base/bin/unravel.new"
  mv "$base/bin/unravel.new" "$base/bin/unravel"
fi
test -x "$base/bin/unravel"
if [ ! -x "$base/bin/opencode" ]; then
  command -v opencode >/dev/null || { echo 'Install OpenCode in bin/opencode first.' >&2; exit 1; }
  ln -s "$(command -v opencode)" "$base/bin/opencode"
fi
umask 077
if [ ! -f "$base/secrets/app.env" ]; then
  echo "UNRAVEL_PASSWORD=$(openssl rand -hex 14)" > "$base/secrets/app.env"
  echo "OPENCODE_SERVER_PASSWORD=$(openssl rand -hex 24)" >> "$base/secrets/app.env"
  echo "UNRAVEL_RELAY_KEY=$(openssl rand -hex 24)" >> "$base/secrets/app.env"
fi
. "$base/secrets/app.env"
echo "OPENCODE_SERVER_PASSWORD=$OPENCODE_SERVER_PASSWORD" > "$base/secrets/agent.env"
if [ ! -s "$base/state/https.crt" ]; then
  san="DNS:$host"
  case "$host" in [0-9]*.[0-9]*.[0-9]*.[0-9]*) san="IP:$host";; esac
  openssl req -x509 -newkey rsa:3072 -nodes -days 365 -subj "/CN=$host" -addext "subjectAltName=$san,DNS:localhost,IP:127.0.0.1" -keyout "$base/state/https.key" -out "$base/state/https.crt" 2>/dev/null
  chown unravel:unravel "$base/state/https."*
fi
sed "s/@LOCAL_TOKEN@/$UNRAVEL_RELAY_KEY/g" opencode.json > "$base/agent/opencode.json"
chown unravel-agent:unravel-agent "$base/agent/opencode.json"
umask 022
for unit in unravel-agent unravel; do
  sed "s|@ROOT@|$base|g" "$unit.service" > "/etc/systemd/system/$unit.service"
done
systemctl daemon-reload
systemctl enable unravel-agent.service unravel.service
systemctl restart unravel-agent.service unravel.service
echo "https://$host:8765 · see $base/secrets/app.env for UNRAVEL_PASSWORD"
