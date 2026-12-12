#!/bin/sh
# Local echo gate only. No changes to the station LEDs.
set -eu
umask 077
cd /tmp/alisa-standalone
last=
while IFS= read -r line; do
    case "$line" in
        'F 0 0 0 0 0 0 0 0 0') state=listen ;;
        *) state=block ;;
    esac
    if [ "$state" != "$last" ]; then
        printf '%s\n' "$state" > orion-output
        last=$state
    fi
done
printf 'block\n' > orion-output
