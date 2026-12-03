// SPDX-License-Identifier: AGPL-3.0-or-later

package filesmanager

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/alonsovidales/otc/dao"
	pb "github.com/alonsovidales/otc/proto/generated"
)

// A note is kept trimmed, with plain line ends, and no longer than the
// limit - counted in characters, not bytes.
func TestCleanNote(t *testing.T) {
	for in, want := range map[string]string{
		"  Grandma's 80th \n":       "Grandma's 80th",
		"line one\r\nline two\rend": "line one\nline two\nend",
		" \n\t ":                    "",
		"bad \xff byte":             "bad  byte",
	} {
		if got := cleanNote(in); got != want {
			t.Errorf("cleanNote(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("ñ", cMaxPhotoNote+50)
	if got := []rune(cleanNote(long)); len(got) != cMaxPhotoNote {
		t.Errorf("a long note kept %d characters, want %d", len(got), cMaxPhotoNote)
	}
}

// notesManager is textManager with these notes already in memory.
func notesManager(notes, texts map[string]string) *Manager {
	mg := textManager(texts)
	mg.notes.index.loaded = true
	mg.notes.index.texts = map[string]foldedText{}
	for h, n := range notes {
		mg.notes.index.texts[h] = newFolded(n)
	}
	mg.notes.index.lastUse = time.Now()
	return mg
}

// A search's words find the notes first, then the text read in the photos,
// each photo once; with Text in photos off, the notes still answer.
func TestWordMatchesPutNotesFirst(t *testing.T) {
	mg := notesManager(
		map[string]string{"party": "Grandma's birthday in Lisbon", "both": "the Lisbon tram", "other": "nothing"},
		map[string]string{"sign": "LISBON 12 km", "both": "Lisbon"},
	)
	var got []string
	for _, h := range mg.wordMatches(nil, "lisbon") {
		if h.Rank[0] < cTextRank {
			t.Errorf("%s ranked %v, under a text match's", h.Hash, h.Rank[0])
		}
		got = append(got, h.Hash)
	}
	if strings.Join(got, " ") != "both party sign" {
		t.Errorf("matches = %v, want the notes (both, party) then the text (sign)", got)
	}
	mg.texts.on.Store(false)
	got = nil
	for _, h := range mg.wordMatches(nil, "LISBON") {
		got = append(got, h.Hash)
	}
	if strings.Join(got, " ") != "both party" {
		t.Errorf("with Text in photos off: %v, want the notes alone", got)
	}
	if hits := mg.wordMatches(nil, "  "); hits != nil {
		t.Errorf("no words answered %v", hits)
	}
}

// With neither Smart search nor Text in photos, a text search is answered
// with the notes' matches alone, in the order the filters listed them.
func TestRankByTextWithNotesAlone(t *testing.T) {
	mg := notesManager(map[string]string{"cake": "Grandma's birthday", "clip": "birthday speech"}, nil)
	mg.texts.on.Store(false)
	mg.smart.loaded.Store(true) // Smart search off
	files := []*pb.File{{Hash: "beach"}, {Hash: "clip"}, {Hash: "cake"}}
	out, err := mg.rankByText(nil, "birthday", files)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range out {
		got = append(got, f.Hash)
	}
	if strings.Join(got, " ") != "cake clip" {
		t.Errorf("rankByText = %v, want the two with the note", got)
	}
}

// A note is written sealed, read back, found by a search at once, and ""
// takes it off.
func TestSetPhotoNote(t *testing.T) {
	ses := faceTestSession(t)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mg := notesManager(nil, nil)
	mg.dao = dao.NewWithDB(db)
	now := time.Now()
	fileRow := func(mime string) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"hash", "mime", "created", "modified", "path", "size"}).AddRow("h1", mime, now, now, "/Photos/a.jpg", 10)
	}

	var sealed []byte
	mock.ExpectQuery("from `files` where `path` = \\?").WithArgs("/Photos/a.jpg").WillReturnRows(fileRow("image/jpeg"))
	mock.ExpectExec("insert into `photo_notes`").WithArgs("h1", sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	kept, err := mg.SetPhotoNote(ses, "/Photos/a.jpg", "  Grandma's 80th  ")
	if err != nil || kept != "Grandma's 80th" {
		t.Fatalf("SetPhotoNote = %q, %v", kept, err)
	}
	if hits := mg.noteMatches(ses, "grandma"); len(hits) != 1 || hits[0].Hash != "h1" {
		t.Errorf("the new note isn't found: %v", hits)
	}

	sealed = ses.Encrypt([]byte("Grandma's 80th"))
	if strings.Contains(string(sealed), "Grandma") {
		t.Error("a sealed note reads in the clear")
	}
	mock.ExpectQuery("from `files` where `path` = \\?").WillReturnRows(fileRow("image/jpeg"))
	mock.ExpectQuery("select `note` from `photo_notes` where `hash` = \\?").WithArgs("h1").WillReturnRows(sqlmock.NewRows([]string{"note"}).AddRow(sealed))
	if note, err := mg.PhotoNote(ses, "/Photos/a.jpg"); err != nil || note != "Grandma's 80th" {
		t.Errorf("PhotoNote = %q, %v", note, err)
	}

	// None: "" and no error.
	mock.ExpectQuery("from `files` where `path` = \\?").WillReturnRows(fileRow("image/jpeg"))
	mock.ExpectQuery("select `note` from `photo_notes`").WillReturnError(sql.ErrNoRows)
	if note, err := mg.PhotoNote(ses, "/Photos/a.jpg"); err != nil || note != "" {
		t.Errorf("PhotoNote without one = %q, %v", note, err)
	}

	// Only spaces take it off, and the search no longer finds it.
	mock.ExpectQuery("from `files` where `path` = \\?").WillReturnRows(fileRow("image/jpeg"))
	mock.ExpectExec("delete from `photo_notes` where `hash` in \\(\\?\\)").WithArgs("h1").WillReturnResult(sqlmock.NewResult(0, 1))
	if kept, err := mg.SetPhotoNote(ses, "/Photos/a.jpg", " \n "); err != nil || kept != "" {
		t.Errorf("taking it off = %q, %v", kept, err)
	}
	if hits := mg.noteMatches(ses, "grandma"); hits != nil {
		t.Errorf("a removed note is still found: %v", hits)
	}

	// Not a photo or a video: refused, nothing written.
	mock.ExpectQuery("from `files` where `path` = \\?").WillReturnRows(fileRow("application/pdf"))
	if _, err := mg.SetPhotoNote(ses, "/Photos/a.jpg", "x"); err == nil {
		t.Error("a document took a note")
	}
	// No session: nothing read.
	if _, err := mg.SetPhotoNote(nil, "/Photos/a.jpg", "x"); err == nil {
		t.Error("a note was written without a key")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
}
