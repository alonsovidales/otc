// SPDX-License-Identifier: AGPL-3.0-or-later

package filesmanager

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alonsovidales/otc/dao"
	"github.com/alonsovidales/otc/log"
	"github.com/alonsovidales/otc/session"
)

// Notes (release 185): the note a user writes on a photo or video of
// their library, to remember what it is and to find it by. It belongs to
// the content, so every copy shows it; an edit or a compressed copy that
// takes the content's place keeps it (dao.moveMembershipsIfGone), and it
// goes with the content's last copy. Kept sealed with the user's key
// (photo_notes), as the text read in a photo is.
//
// A search's words find the photos whose note holds them (noteMatches),
// matched as a photo's text is (textRank) and ahead of it and of Smart
// search's - so a text is always answered, with the notes' matches alone
// while neither of those can. The notes are decrypted into memory at the
// first search and dropped after cTextIndexIdle without one.

const (
	// cMaxPhotoNote is the most characters of a note kept.
	cMaxPhotoNote = 2000
	// cNoteRank is added to a note match's text rank: over any match of
	// the text read in a photo (and so over cTextRank, as the lists need).
	cNoteRank = 1.0
)

// ErrNoSessionKey is a note asked for or written without a session to
// seal it with.
var ErrNoSessionKey = errors.New("no session key") // i18n-ignore: internal, logged

// noteState is the decrypted notes, loaded as the texts are.
type noteState struct {
	index textIndex
}

// cleanNote is a note as kept: trimmed, its line ends "\n", at most
// cMaxPhotoNote characters.
func cleanNote(note string) string {
	note = strings.ToValidUTF8(note, "")
	note = strings.ReplaceAll(strings.ReplaceAll(note, "\r\n", "\n"), "\r", "\n")
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > cMaxPhotoNote {
		note = strings.TrimSpace(string([]rune(note)[:cMaxPhotoNote]))
	}
	return note
}

// PhotoNote is the note of the photo or video at path (GetPhotoNote): ""
// when it has none, or on a database before notes.
func (mg *Manager) PhotoNote(ses *session.Session, path string) (string, error) {
	if ses == nil {
		return "", ErrNoSessionKey
	}
	file, err := mg.dao.GetFileByPath(path)
	if err != nil {
		return "", err
	}
	return mg.noteOf(ses, file.Hash)
}

func (mg *Manager) noteOf(ses *session.Session, hash string) (string, error) {
	sealed, err := mg.dao.PhotoNote(hash)
	if errors.Is(err, dao.ErrSchemaBehind) || (err == nil && sealed == nil) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	plain, err := ses.Decrypt(sealed)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// SetPhotoNote writes the note of the photo or video at path
// (SetPhotoNote), replacing the one it had; "" - or only spaces - removes
// it. Answers the note as kept (cleanNote).
func (mg *Manager) SetPhotoNote(ses *session.Session, path, note string) (string, error) {
	if ses == nil {
		return "", ErrNoSessionKey
	}
	file, err := mg.dao.GetFileByPath(path)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(file.Mime, "image") && !strings.HasPrefix(file.Mime, "video/") {
		return "", errors.New("only a photo or a video has a note") // i18n-ignore: the apps offer it on no other file
	}
	note = cleanNote(note)
	if note == "" {
		if err := mg.dao.DelPhotoNotes(file.Hash); err != nil {
			return "", err
		}
		mg.notes.index.remove(file.Hash)
		return "", nil
	}
	if err := mg.dao.SetPhotoNote(file.Hash, ses.Encrypt([]byte(note))); err != nil {
		return "", err
	}
	mg.notes.index.add(file.Hash, note)
	return note, nil
}

// forgetNote forgets the note of content nothing holds any more.
func (mg *Manager) forgetNote(hashes ...string) {
	if len(hashes) == 0 {
		return
	}
	if err := mg.dao.DelPhotoNotes(hashes...); err != nil {
		log.Error("could not forget the note of", len(hashes), "content(s):", err)
	}
	for _, h := range hashes {
		mg.notes.index.remove(h)
	}
}

// movedNote is told that from's rows went to to (an edit, a compress):
// the decrypted notes are read again at the next search.
func (mg *Manager) movedNote() {
	mg.notes.index.drop()
}

// withNotes runs fn on the notes' index, loading it first with ses's key.
func (mg *Manager) withNotes(ses *session.Session, fn func(notes map[string]foldedText)) error {
	x := &mg.notes.index
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.loaded && time.Since(x.lastUse) > cTextIndexIdle {
		x.loaded, x.texts = false, nil
	}
	if !x.loaded {
		if ses == nil {
			return ErrNoSessionKey
		}
		notes := map[string]foldedText{}
		bad := 0
		err := mg.dao.EachPhotoNote(func(hash string, sealed []byte) error {
			plain, err := ses.Decrypt(sealed)
			if err != nil {
				bad++
				return nil
			}
			notes[hash] = newFolded(string(plain))
			return nil
		})
		if err != nil && !errors.Is(err, dao.ErrSchemaBehind) {
			return err
		}
		x.texts, x.loaded = notes, true
		log.Debug("notes: read", len(notes), "note(s),", bad, "unreadable")
	}
	x.lastUse = time.Now()
	fn(x.texts)
	return nil
}

// noteMatches is the photos and videos whose note matches a search's
// text, best first (ties by hash), each ranked over any match of the text
// read in a photo: nil when nothing matches.
func (mg *Manager) noteMatches(ses *session.Session, text string) []dao.ListedHash {
	q := newFolded(text)
	if q.text == "" {
		return nil
	}
	var hits []dao.ListedHash
	err := mg.withNotes(ses, func(notes map[string]foldedText) {
		for hash, n := range notes {
			if r, ok := textRank(n, q); ok {
				hits = append(hits, dao.ListedHash{Hash: hash, Rank: [2]float64{r + cNoteRank}})
			}
		}
	})
	if err != nil {
		if !errors.Is(err, ErrNoSessionKey) {
			log.Error("notes: could not read the notes to search them:", err)
		}
		return nil
	}
	sortRanked(hits)
	return hits
}

// wordMatches is what a search's text finds by its words: the photos
// whose note holds them, then those whose own text does (Text in photos,
// while it is on), each once, best first.
func (mg *Manager) wordMatches(ses *session.Session, text string) []dao.ListedHash {
	return withTextMatches(mg.noteMatches(ses, text), mg.textMatches(ses, text))
}
