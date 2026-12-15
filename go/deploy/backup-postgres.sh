#!/bin/bash
set -Eeuo pipefail
umask 077

container=${MUMU_PG_CONTAINER:-mumu-cloud-go-postgres}
db=${MUMU_PG_DATABASE:-mumu}
user=${MUMU_PG_USER:-mumu}
dest=${MUMU_BACKUP_DIR:-/var/backups/mumu-cloud/postgres}
state=${MUMU_BACKUP_STATE:-/var/lib/mumu-cloud-backup}
days=${MUMU_BACKUP_DAYS:-14}
[[ "$state" == /* && "$state" != / ]] || exit 2
if [[ ! -d "$state" ]]; then install -d -m 0755 "$state"; fi
[[ ! -L "$state" && $(stat -c "%u:%a" "$state") == "$UID:755" ]] || exit 2
exec 9>"$state/lock"
flock -n 9 || { echo 'Backup already running' >&2; exit 1; }
tmp=''
finish() {
  rc=$?
  trap - EXIT
  if [[ -n "$tmp" ]]; then rm -f -- "$tmp"; fi
  status=failed
  if ((rc == 0)); then status=ok; fi
  marker=$(mktemp "$state/.status-XXXXXX")
  printf '%s\n' "$status" >"$marker"
  chmod 0644 "$marker"
  mv -fT -- "$marker" "$state/status"
  exit "$rc"
}
trap finish EXIT
[[ "$days" =~ ^[1-9][0-9]{0,3}$ && "$dest" == /* && "$dest" != / && "$dest" != "$state" ]] || exit 2
[[ "$container" =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]] || exit 2
if [[ ! -d "$dest" ]]; then install -d -m 0700 "$dest"; fi
[[ ! -L "$dest" && $(stat -c '%u:%a' "$dest") == "$UID:700" ]] || { echo 'Backup directory must be private (0700)' >&2; exit 2; }
tmp=$(mktemp "$dest/.pending-XXXXXXXX")
docker exec "$container" pg_dump --no-password -U "$user" -d "$db" -Fc --exclude-table-data=public.sessions >"$tmp"
# Read the entire archive, including compressed table data, before publication.
docker exec -i "$container" pg_restore --file=/dev/null <"$tmp"
archive="$dest/mumu-$(date -u +%Y%m%dT%H%M%SZ)-${tmp##*-}.dump"
mv -T -- "$tmp" "$archive"
tmp=''
find "$dest" -maxdepth 1 -type f -name 'mumu-????????T??????Z-????????.dump' ! -samefile "$archive" -mmin "+$((days * 1440))" -delete
printf 'Backup complete: %s\n' "$archive"
