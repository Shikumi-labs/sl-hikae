#!/bin/sh
set -eu
umask 077
mkdir -p /var/lib/hikae /run/hikae-secrets
chown 70:70 /var/lib/hikae /run/hikae-secrets
if [ -d /run/secrets ]; then
  for secret in /run/secrets/*; do
    [ -f "$secret" ] || continue
    name=${secret##*/}
    install -o 70 -g 70 -m 0400 "$secret" "/run/hikae-secrets/$name"
  done
fi
exec su-exec 70:70 /usr/local/bin/hikae "$@"
