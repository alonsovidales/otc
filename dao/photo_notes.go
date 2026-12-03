// SPDX-License-Identifier: AGPL-3.0-or-later

package dao

import (
	"database/sql"
	"errors"
	"time"
)

// Notes (release 185): the note a user wrote on a photo or video
// (files_manager/photo_notes.go), by content, kept sealed with the user's
// key. A photo without a note has no row. A note goes to the content that
// takes its content's place (moveMembershipsIfGone, edited.go). See
// db.sql's photo_notes.

// SetPhotoNote keeps hash's note, sealed, replacing any it had.
// ErrSchemaBehind without the table (the release's script hasn't run).
func (dao *Dao) SetPhotoNote(hash string, sealed []byte) error {
	_, err := dao.db.Exec("insert into `photo_notes` (`hash`, `note`, `modified`) values (?, ?, ?)"+
		" on duplicate key update `note` = values(`note`), `modified` = values(`modified`)",
		hash, sealed, time.Now().UTC())
	return schemaBehindTable(err)
}

// PhotoNote is hash's sealed note, nil when it has none. ErrSchemaBehind
// without the table.
func (dao *Dao) PhotoNote(hash string) (sealed []byte, err error) {
	err = dao.db.QueryRow("select `note` from `photo_notes` where `hash` = ?", hash).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, schemaBehindTable(err)
	}
	return sealed, nil
}

// DelPhotoNotes forgets the notes of these contents: taken off by their
// user, or nothing holds the content any more. Without the table there is
// nothing to forget.
func (dao *Dao) DelPhotoNotes(hashes ...string) error {
	for _, chunk := range hashChunks(hashes) {
		ph, args := inPlaceholders(chunk)
		_, err := dao.db.Exec("delete from `photo_notes` where `hash` in ("+ph+")", args...)
		if isNoSuchTable(err) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// EachPhotoNote calls fn with every note, sealed, in no particular order;
// fn's error stops it and is returned. ErrSchemaBehind without the table.
func (dao *Dao) EachPhotoNote(fn func(hash string, sealed []byte) error) error {
	rows, err := dao.db.Query("select `hash`, `note` from `photo_notes`")
	if err != nil {
		return schemaBehindTable(err)
	}
	defer rows.Close()
	for rows.Next() {
		var hash string
		var sealed []byte
		if err := rows.Scan(&hash, &sealed); err != nil {
			return err
		}
		if err := fn(hash, sealed); err != nil {
			return err
		}
	}
	return rows.Err()
}
