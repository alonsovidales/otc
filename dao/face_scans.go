// SPDX-License-Identifier: AGPL-3.0-or-later

package dao

import (
	"database/sql"
	"errors"
	"time"
)

// The photos looked at for faces (release 186, db.sql's face_scans). A
// content's faces are looked for once (files_manager.processFaces): a
// person's face found in it says so, and a face_scans row says it for the
// rest - a photo where none was found, and one whose faces went with a
// person the owner deleted (DeletePerson), who would otherwise be found
// again. Reprocess Media keeps every person and looks only at the photos
// never looked at, so nobody the owner deleted comes back and no name or
// correction is lost.
//
// A database whose release 186 script hasn't run (a per-user one it
// skipped) has no such table: a photo is then looked at when it has no
// face, as before the table, and nothing is recorded.

// FacesLookedFor is whether faces were already looked for in the content
// hash: a person's face found in it (HashHasFaces), or its face_scans row.
func (dao *Dao) FacesLookedFor(hash string) (bool, error) {
	if has, err := dao.HashHasFaces(hash); has || err != nil {
		return has, err
	}
	var one int
	err := dao.db.QueryRow("select 1 from `face_scans` where `hash` = ?", hash).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) || isNoSuchTable(err) {
		return false, nil
	}
	return err == nil, err
}

// SetFacesLookedFor records that faces were looked for in the content
// hash, whatever was found. Without the table there is nowhere to record
// it.
func (dao *Dao) SetFacesLookedFor(hash string) error {
	_, err := dao.db.Exec("insert ignore into `face_scans` (`hash`, `made`) values (?, ?)", hash, time.Now().UTC())
	if isNoSuchTable(err) {
		return nil
	}
	return err
}

// DelFaceScans forgets that hashes were looked at for faces: content
// nothing uses any more, or kept out of Images (whose faces went too:
// shown again, it is looked at again). Without the table there is nothing
// to forget.
func (dao *Dao) DelFaceScans(hashes ...string) error {
	for _, chunk := range hashChunks(hashes) {
		ph, args := inPlaceholders(chunk)
		_, err := dao.db.Exec("delete from `face_scans` where `hash` in ("+ph+")", args...)
		if isNoSuchTable(err) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// keepLookedFor records, in tx, that the contents of personID's faces were
// looked at, before DeletePerson deletes those faces: the photos stay
// looked at, so the person deleted isn't found in them again. A person's
// faces only (kind 0): a pet's photos stay looked at through pet_scans.
func keepLookedFor(tx *sql.Tx, personID string) error {
	_, err := tx.Exec("insert ignore into `face_scans` (`hash`, `made`)"+
		" select distinct `hash`, ? from `faces` where `person_id` = ? and `kind` = 0",
		time.Now().UTC(), personID)
	if isNoSuchTable(err) {
		return nil
	}
	return err
}
