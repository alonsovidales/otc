#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Release 186.
#
# Each change below is a section of its own, headed "# --- <area>: <what>
# ---", and each one is idempotent and safe on every older release (this
# script runs on a device after every release before it, in order). set -e
# is off on purpose: each section says what its failure means - exit 1
# stops the update here, to be run again by the next one; a warning lets
# the rest go on.
#
# Run as root by scripts/update.sh.
set -uo pipefail

# --- dev-api: the photos looked at for faces ----------------------------------
#
# Reprocess Media no longer deletes the people, their names and the owner's
# corrections: it works the tags out again and looks for faces only in the
# photos never looked at - those sent while face recognition was off. So a
# photo's faces are looked for once, and face_scans remembers the photos
# looked at (see db.sql): one where nothing was found, and one whose faces
# went with a person deleted, who would otherwise come back. Only the table
# is made here. The same statement as scripts/install.sh's (updater/
# release186_test.go). Without it the device takes a photo with a face as
# looked at, as before. A failure stops the update here: it runs again with
# the next one. Run on the primary database and on every per-user database
# (issue #82), each of which carries its own schema.

dev_face_scans_to() {
    local db="$1"
    if ! mysql "$db" <<'SQL'
CREATE TABLE IF NOT EXISTS face_scans (`hash` VARCHAR(64) NOT NULL, `made` DATETIME NOT NULL, PRIMARY KEY (`hash`)) ENGINE=InnoDB;
SQL
    then
        echo "release 186: could not add face_scans to ${db}" >&2
        return 1
    fi
}

dev_face_scans() {
    local tables dbs db found
    dev_face_scans_to otc || return 1
    if ! tables="$(mysql -N -B -e "SHOW TABLES LIKE 'users'" otc)"; then
        echo "release 186: could not read this device's tables" >&2
        return 1
    fi
    # A device from before additional users has no users table at all.
    [ -n "$tables" ] || return 0
    if ! dbs="$(mysql -N -B -e "SELECT db_name FROM users" otc)"; then
        echo "release 186: could not read this device's users" >&2
        return 1
    fi
    for db in $dbs; do
        # The otc service can write this table: only a name the device
        # itself generates (dao checkGenerated, install.sh) reaches root's
        # mysql command line, where anything starting with - would be an
        # option.
        if ! [[ "$db" =~ ^otc_[0-9a-f]{32}$ ]]; then
            echo "skipping a users row whose db_name this device did not generate"
            continue
        fi
        if ! found="$(mysql -N -B -e "SHOW DATABASES LIKE '$db'")"; then
            echo "release 186: could not ask the database whether $db exists" >&2
            return 1
        fi
        if ! grep -qxF -- "$db" <<<"$found"; then
            echo "skipping $db: no such database"
            continue
        fi
        dev_face_scans_to "$db" || return 1
    done
}

dev_face_scans || exit 1
echo "release 186: face_scans in every database"
