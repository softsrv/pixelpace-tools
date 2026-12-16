#!/bin/sh
# Takes one backup of the database: a pg_dump in custom format written to
# /backups, local dumps older than BACKUP_KEEP_DAYS pruned, and, when
# BACKUP_S3_BUCKET is set, the dump copied off-site and remote dumps older than
# BACKUP_REMOTE_KEEP_DAYS pruned. It connects with DATABASE_URL, the same URL
# the API uses. Exits non-zero on any failure.
#
# Run it by hand with: docker compose -f compose.production.yaml exec backup backup-once
set -eu

: "${DATABASE_URL:?DATABASE_URL must be set}"

BACKUP_DIR=/backups
: "${BACKUP_KEEP_DAYS:=14}"
: "${BACKUP_REMOTE_KEEP_DAYS:=30}"
: "${BACKUP_S3_PREFIX:=pixelpace}"

ts=$(date -u +%Y%m%dT%H%M%SZ)
out="$BACKUP_DIR/pixelpace-$ts.dump"
partial="$BACKUP_DIR/.pixelpace-$ts.dump.partial"

# Dump to a hidden partial file and rename it once complete, so a dump that
# fails halfway never looks like a usable backup.
trap 'rm -f "$partial"' EXIT
pg_dump --format=custom --file="$partial" --dbname="$DATABASE_URL"
mv "$partial" "$out"
echo "backup: wrote $out ($(du -h "$out" | cut -f1))"

find "$BACKUP_DIR" -name 'pixelpace-*.dump' -mtime +"$BACKUP_KEEP_DAYS" -print -delete
find "$BACKUP_DIR" -name '.pixelpace-*.dump.partial' -mmin +60 -delete

if [ -z "${BACKUP_S3_BUCKET:-}" ]; then
	echo "backup: WARNING: BACKUP_S3_BUCKET is not set, so this backup exists only on this machine" >&2
	exit 0
fi

# rclone's "offsite" remote, configured entirely from the environment (an
# empty RCLONE_CONFIG means no config file). The key needs no permission to
# create buckets.
export RCLONE_CONFIG=""
export RCLONE_CONFIG_OFFSITE_TYPE=s3
export RCLONE_CONFIG_OFFSITE_PROVIDER=Other
export RCLONE_CONFIG_OFFSITE_ENDPOINT="${BACKUP_S3_ENDPOINT:-}"
export RCLONE_CONFIG_OFFSITE_REGION="${BACKUP_S3_REGION:-}"
export RCLONE_CONFIG_OFFSITE_ACCESS_KEY_ID="${BACKUP_S3_ACCESS_KEY_ID:-}"
export RCLONE_CONFIG_OFFSITE_SECRET_ACCESS_KEY="${BACKUP_S3_SECRET_ACCESS_KEY:-}"
export RCLONE_CONFIG_OFFSITE_NO_CHECK_BUCKET=true

remote="offsite:$BACKUP_S3_BUCKET/$BACKUP_S3_PREFIX"
rclone copy "$out" "$remote"
echo "backup: uploaded to $remote"
rclone delete --min-age "${BACKUP_REMOTE_KEEP_DAYS}d" --include 'pixelpace-*.dump' "$remote"
