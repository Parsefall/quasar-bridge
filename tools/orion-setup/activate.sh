#!/bin/sh
# Only run after the owner has logged in. Use the existing supported
# endpoint backup and restore logic; never overwrite an active installation.
set -eu
umask 077
cd /data/opt/quasar-bridge
test -f orion-fresh/profile.sh
test -s chatgpt-auth.json
test ! -e endpoint-backup.json
model=${1:-}
case "$model" in *[!A-Za-z0-9._-]*|"") exit 2 ;; gpt-*) ;; *) exit 2 ;; esac
if test ! -f runtime.env;then
 {
  echo '# Orion fresh setup'
  echo QUASAR_MODE=hybrid
  echo QUASAR_LLM_API=chatgpt
  echo QUASAR_LLM_BASE_URL=https://api.openai.com/v1
  echo "QUASAR_LLM_MODEL=$model"
  echo QUASAR_LLM_CHATGPT_AUTH_FILE=/data/opt/quasar-bridge/chatgpt-auth.json
 } >orion-fresh/new.env
 mv orion-fresh/new.env runtime.env
fi
grep -qx '# Orion fresh setup' runtime.env
sh app/control.sh check-backends
if test ! -d orion-fresh/previous; then
 ORION_PC=0 sh orion-fresh/profile.sh prepare
 sh orion-fresh/profile.sh enable
fi
sh app/control.sh status
sh app/control.sh apply
echo activated
