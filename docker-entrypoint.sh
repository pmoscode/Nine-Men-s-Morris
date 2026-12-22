#!/bin/sh
# Starts the app as an unprivileged user. Volumes created by older images belong
# to root, so ownership of the database is handed over first.
set -e

if [ "$(id -u)" = "0" ]; then
  db="${DB_PATH:-/app/database/muehle.db}"
  dir="$(dirname "$db")"
  mkdir -p "$dir"
  chown app:app "$dir"
  for f in "$db" "$db-wal" "$db-shm"; do
    if [ -e "$f" ]; then chown app:app "$f"; fi
  done
  exec su-exec app "$@"
fi

exec "$@"
