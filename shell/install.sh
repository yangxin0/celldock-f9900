#!/bin/sh
# Installs CellDock on the phone, or removes it. Run as root from the folder
# that holds it. Texts, calls, recordings and the key stay in
# /var/lib/celldock-f9900 either way.
set -eu
cd "$(dirname "$0")"
auto=/etc/xdg/autostart/celldock-f9900.desktop
app=/usr/local/share/applications/celldock-f9900.desktop
if [ "${1:-}" = remove ]; then
	systemctl disable --now celldock-f9900.service || true
	rm -f /etc/systemd/system/celldock-f9900.service "$auto" "$app" /usr/local/bin/celldock-f9900 /usr/local/lib/celldock-f9900/window.py
	rmdir /usr/local/lib/celldock-f9900 2>/dev/null || true
	systemctl daemon-reload
	exit
fi
python3 -c 'import gi; gi.require_version("WebKit", "6.0")' 2>/dev/null || apt-get install -y --no-install-recommends gir1.2-webkit-6.0
install -D -m 755 celldock-f9900 /usr/local/bin/celldock-f9900
install -D -m 755 window.py /usr/local/lib/celldock-f9900/window.py
install -D -m 644 celldock-f9900.desktop "$app"
sed 's/window.py$/window.py --background/' celldock-f9900.desktop | install -D -m 644 /dev/stdin "$auto"
install -D -m 644 celldock-f9900.service /etc/systemd/system/celldock-f9900.service
systemctl daemon-reload
systemctl enable celldock-f9900.service
systemctl restart celldock-f9900.service
