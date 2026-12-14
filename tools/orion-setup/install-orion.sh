#!/bin/sh
# Fresh installations only. Never replace an existing bridge or its credentials.
set -eu
umask 077
state=/data/opt/quasar-bridge
audio=/data/orion-audio-v1
test "$(id -u)" = 0
test "$(uname -m)" = aarch64
case "$(tr -d '\000' </proc/device-tree/model)" in
 "Yandex Orion"|"Yandex Orion "*) ;;
 *) exit 11 ;;
esac
test -r /system/vendor/quasar/quasar.cfg
test -d /etc/init.d
for p in jq sha256sum wget gzip tar mktemp; do command -v "$p" >/dev/null; done
for path in "$state" "$audio" /etc/init.d/S96quasar-bridge /data/quazar/yam/data/plugins/quasar-bridge; do
 if test -e "$path" || test -L "$path"; then echo conflict; exit 12; fi
done
if test "${1:-}" = preflight; then echo compatible; exit 0; fi
test -x bridge/bin/quasar-bridge
test -x audio/ffmpeg
test -f audio/py/public_audio.py
test -f audio/py/timeline.py
test -d audio/py/modules/yt_dlp
test -f audio/py/js/yt_dlp_ejs/yt/solver/lib.min.js
# The staging parent is root-only. Public runtime code must remain readable
# by the isolated Python/FFmpeg processes when moved out of it.
chown -R 0:0 audio
chmod -R u=rwX,go=rX audio
mkdir -m 700 audio/py/js/temp
chown 65534:65534 audio/py/js/temp
mkdir -m 755 audio/cache
test ! -e "$state"
sh bridge/install.sh
mv audio "$audio"
mkdir -m 700 "$state/orion-fresh"
cp profile.sh activate.sh "$state/orion-fresh/"
chmod 700 "$state/orion-fresh/"*.sh
ln "$state/app/bin/quasar-bridge" "$state/orion-fresh/quasar-bridge"
sh "$state/app/control.sh" status
echo installed
