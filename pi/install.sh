#!/bin/sh
# Installs Label Press on a Raspberry Pi (or any Linux computer that uses systemd), or updates it.
# From the label-press folder:
#
#     sudo sh pi/install.sh
#
# It builds the program, installs it as a service that starts with the computer, and prints the
# address to open. Designs, settings and the Shopify connection are kept in /var/lib/label-press
# and are never touched by an update.
#
# For your own network only. Do not run this on a web host or anything the internet can reach.
set -eu

BIN=/usr/local/bin/label-press
DATA=/var/lib/label-press
UNIT=/etc/systemd/system/label-press.service
RUN_AS=label-press

stop() { echo "$1" >&2; exit 1; }

[ "$(id -u)" = 0 ] || stop "Run this with sudo:  sudo sh pi/install.sh"
command -v systemctl >/dev/null 2>&1 || stop "This needs a Linux system that uses systemd, such as Raspberry Pi OS."
cd "$(dirname "$0")/.."
[ -f main.go ] && [ -f index.html ] || stop "Run this from the label-press folder:  sudo sh pi/install.sh"

# Go builds the program. It is only needed here, not to run it.
if ! command -v go >/dev/null 2>&1; then
  command -v apt-get >/dev/null 2>&1 || stop "Go is not installed. Install Go 1.24 or later, then run this again."
  echo "Installing Go, which builds Label Press. This can take a few minutes."
  apt-get update -qq
  apt-get install -y -qq --no-install-recommends golang-go >/dev/null
fi
minor=$(go env GOVERSION | sed -n 's/^go1\.\([0-9][0-9]*\).*/\1/p')
if [ -z "$minor" ] || [ "$minor" -lt 24 ]; then
  stop "Label Press needs Go 1.24 or later and this computer has $(go env GOVERSION). Update Raspberry Pi OS to its current release, then run this again."
fi

echo "Building Label Press."
built=$(mktemp)
trap 'rm -f "$built"' EXIT
CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags "-s -w" -o "$built" .

# Its own user, which owns nothing but its data.
if ! id "$RUN_AS" >/dev/null 2>&1; then
  useradd --system --home-dir "$DATA" --shell /usr/sbin/nologin "$RUN_AS"
fi
mkdir -p "$DATA"
chown -R "$RUN_AS": "$DATA"
chmod 750 "$DATA"
install -m 0755 "$built" "$BIN"

# The names and addresses people will type. Anything else is refused.
name=$(hostname)
hosts="$name.local,$name"
for ip in $(hostname -I 2>/dev/null || true); do
  case "$ip" in *:*) ;; *) hosts="$hosts,$ip" ;; esac
done

# A service file that is already there is kept, so settings changed by hand survive an update.
if [ -f "$UNIT" ]; then
  echo "Keeping the settings in $UNIT."
else
  cat > "$UNIT" <<EOF
[Unit]
Description=Label Press
After=network-online.target
Wants=network-online.target

[Service]
User=$RUN_AS
Environment=LABEL_PRESS_DATA=$DATA
Environment=LABEL_PRESS_PORT=80
Environment=LABEL_PRESS_BIND=::
Environment=LABEL_PRESS_HOSTS=$hosts
AmbientCapabilities=CAP_NET_BIND_SERVICE
ExecStart=$BIN
Restart=always
RestartSec=2

[Install]
WantedBy=multi-user.target
EOF
fi

systemctl daemon-reload
systemctl enable label-press >/dev/null 2>&1
systemctl restart label-press
sleep 2
if ! systemctl is-active --quiet label-press; then
  stop "Label Press did not start. See why with:  journalctl -u label-press -n 20
If something else is already using port 80 on this computer, that is the usual reason."
fi

echo
echo "Label Press is running. From any computer on your network, open:"
echo
echo "    http://$name.local"
echo
echo "Then set a password under Setup."
