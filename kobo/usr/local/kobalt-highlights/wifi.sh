#!/bin/sh
# Runs when Wi-Fi turns on, and sends new highlights in the background.

# udev stops scripts that take long, so carry on in a session of our own.
if [ "$SETSID" != "1" ]; then
    SETSID=1 setsid "$0" "$@" >/dev/null 2>&1 &
    exit 0
fi

ONBOARD=/mnt/onboard
HOME_DIR=$ONBOARD/.adds/kobalt-highlights

# At startup, Wi-Fi can come up before the storage does.
tries=0
while [ ! -d "$ONBOARD/.kobo" ]; do
    tries=$((tries + 1))
    [ "$tries" -gt 30 ] && exit 0
    sleep 2
done

if [ -e "$HOME_DIR/uninstall" ]; then
    rm -f /etc/udev/rules.d/98-kobalt-highlights.rules "$ONBOARD/.adds/nm/kobalt-highlights"
    rm -rf "$HOME_DIR" /usr/local/kobalt-highlights
    exit 0
fi

[ -f "$HOME_DIR/kobalt-highlights" ] && exec "$HOME_DIR/kobalt-highlights" auto
