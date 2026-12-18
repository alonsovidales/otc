// SPDX-License-Identifier: AGPL-3.0-or-later

package filesmanager

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	facerecognition "github.com/alonsovidales/otc/face_recognition"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The people in the test photos, by the axis of their embedding.
const (
	cAna       = 1
	cStranger  = 2
	cBob       = 3
	cMostlyAna = 4
)

// widthDetector finds the faces each test photo holds, told apart by its
// width: one embedding a person, the same for each of their faces.
type widthDetector struct {
	mu     sync.Mutex
	faces  map[int][]int // width -> the people in it, by axis
	calls  map[int]int   // width -> model passes
	crop   []byte
	vector func(axis int) []float32
}

func newWidthDetector(t *testing.T, faces map[int][]int) *widthDetector {
	var crop bytes.Buffer
	if err := jpeg.Encode(&crop, quadrants(16, 16), nil); err != nil {
		t.Fatal(err)
	}
	return &widthDetector{faces: faces, calls: map[int]int{}, crop: crop.Bytes(), vector: func(axis int) []float32 {
		emb := make([]float32, 128)
		if axis == cMostlyAna {
			// Mostly Ana's, a little Bob's - under the same-person
			// threshold, so Bob's face never matches Ana through it:
			// matched to Ana, and once given to Bob, Ana's own faces
			// still match her better.
			emb[cAna], emb[cBob] = 0.95, 0.3
			return emb
		}
		emb[axis] = 1
		return emb
	}}
}

func (d *widthDetector) DetectFaces(img image.Image) ([]facerecognition.FaceDetection, error) {
	w := img.Bounds().Dx()
	d.mu.Lock()
	d.calls[w]++
	d.mu.Unlock()
	var out []facerecognition.FaceDetection
	for i, axis := range d.faces[w] {
		out = append(out, facerecognition.FaceDetection{X: 2 + 14*i, Y: 2, W: 12, H: 12, Score: 0.9, Embedding: d.vector(axis), Thumbnail: d.crop})
	}
	return out, nil
}

func (d *widthDetector) passes() map[int]int {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[int]int{}
	for w, n := range d.calls {
		out[w] = n
	}
	d.calls = map[int]int{}
	return out
}

// uniqueJPEG is cameraJPEG with a comment of its own, so its content is
// new to the storage folder every test shares (galleryTestEnv): the same
// bytes found a blob and thumbnails an earlier test left, and weren't
// analysed again.
func uniqueJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	b := cameraJPEG(t, w, h, 1)
	note := []byte(fmt.Sprintf("test %d %d", w, time.Now().UnixNano()))
	com := append([]byte{0xFF, 0xFE, byte((len(note) + 2) >> 8), byte(len(note) + 2)}, note...)
	return append(append(append([]byte{}, b[:2]...), com...), b[2:]...)
}

// Reprocess Media keeps what the owner did and fills in what is missing
// (release 186; it used to delete every tag, face and person first): the
// named people, a face given to someone else, a face taken off its
// person, a person deleted (not found again), a tag and a person added by
// hand all stay; the photos sent while face recognition was off get their
// faces, filed under the people there are; and no photo looked at already
// goes through the model again - one with faces, one where none was found,
// one whose faces went with the person deleted.
func TestReprocessKeepsPeopleAndFindsMissingFacesMySQL(t *testing.T) {
	mg, ses, db := compressTestDB(t)
	det := newWidthDetector(t, map[int][]int{
		64:  {cAna},       // named Ana
		72:  {cStranger},  // a person the owner deletes
		80:  {cMostlyAna}, // matched to Ana, given to Bob ("Someone else...")
		88:  {cBob},       // named Bob
		96:  {cAna, cBob}, // sent while face recognition was off
		104: {},           // no face
		112: {cAna},       // taken off Ana ("Not this person")
		120: {cBob},       // sent while off, Bob added by hand
	})
	mg.faceRecognizer = det
	taken := timestamppb.New(time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC))
	upload := func(path string, w int) string {
		t.Helper()
		b := uniqueJPEG(t, w, 48)
		if _, err := mg.UploadFile(ses, path, b, true, taken, taken, ""); err != nil {
			t.Fatal(err)
		}
		waitProcessed(t, mg)
		return sha256Hex(b)
	}
	faces := func(hash string) string {
		t.Helper()
		rows, err := db.Query("select coalesce(`p`.`name`, if(`f`.`person_id` = '', '(no one)', '(unnamed)'))"+
			" from `faces` as `f` left join `people` as `p` on `p`.`id` = `f`.`person_id`"+
			" where `f`.`hash` = ? and `f`.`kind` = 0", hash)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var names []string
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n == "" {
				n = "(unnamed)"
			}
			names = append(names, n)
		}
		sort.Strings(names)
		return strings.Join(names, " ")
	}
	personIn := func(hash string) string {
		t.Helper()
		var id string
		if err := db.QueryRow("select `person_id` from `faces` where `hash` = ? and `kind` = 0", hash).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	setFaces := func(on bool) {
		t.Helper()
		if err := mg.dao.SetFaceRecognitionEnabled(on); err != nil {
			t.Fatal(err)
		}
	}

	setFaces(true)
	hAna := upload("/phone/ana.jpg", 64)
	anaID := personIn(hAna)
	if err := mg.dao.RenamePerson(anaID, "Ana"); err != nil {
		t.Fatal(err)
	}
	hStranger := upload("/phone/stranger.jpg", 72)
	hGiven := upload("/phone/given.jpg", 80)
	hBob := upload("/phone/bob.jpg", 88)
	bobID := personIn(hBob)
	if err := mg.dao.RenamePerson(bobID, "Bob"); err != nil {
		t.Fatal(err)
	}
	hNone := upload("/phone/landscape.jpg", 104)
	hTakenOff := upload("/phone/taken-off.jpg", 112)
	if got := faces(hGiven) + "|" + faces(hTakenOff); got != "Ana|Ana" {
		t.Fatalf("before the corrections: %s", got)
	}

	// The owner's work: a face given to someone else, one taken off, a
	// person deleted, a tag.
	if err := mg.RemoveFromPerson(ses, anaID, []string{hGiven}, bobID); err != nil {
		t.Fatal(err)
	}
	if err := mg.RemoveFromPerson(ses, anaID, []string{hTakenOff}, ""); err != nil {
		t.Fatal(err)
	}
	// Found before release 186, as on every device that updates: no
	// face_scans row of its own, only its face's.
	if _, err := db.Exec("delete from `face_scans` where `hash` = ?", hStranger); err != nil {
		t.Fatal(err)
	}
	if err := mg.dao.DeletePerson(personIn(hStranger)); err != nil {
		t.Fatal(err)
	}
	mg.InvalidateFaceRefs()
	if _, err := db.Exec("insert into `file_tags` (`hash`, `tag`, `score`) values (?, 'beach', 0.9)", hAna); err != nil {
		t.Fatal(err)
	}

	// Sent while face recognition was off: not looked at.
	setFaces(false)
	hGroup := upload("/windows/PC/Photos/group.jpg", 96)
	hByHand := upload("/windows/PC/Photos/bob-by-hand.jpg", 120)
	setFaces(true)
	if err := mg.AddToPerson(bobID, []string{hByHand}); err != nil {
		t.Fatal(err)
	}
	if got := faces(hGroup) + "|" + faces(hByHand); got != "|" {
		t.Fatalf("faces found while face recognition was off: %s", got)
	}
	det.passes()

	if err := mg.Reprocess(ses, false); err != nil {
		t.Fatal(err)
	}
	waitUpTo(t, 30*time.Second, "the reprocess", func() bool {
		status, _, _, err := mg.ReprocessStatus()
		return err == nil && status == "completed"
	})

	for _, c := range []struct{ what, hash, want string }{
		{"Ana's photo", hAna, "Ana"},
		{"the deleted person's photo", hStranger, ""},
		{"the face given to Bob", hGiven, "Bob"},
		{"Bob's photo", hBob, "Bob"},
		{"the photo with no face", hNone, ""},
		{"the face taken off", hTakenOff, "(no one)"},
		{"the photo sent while off", hGroup, "Ana Bob"},
		{"the photo Bob was added to by hand", hByHand, "Bob"},
	} {
		if got := faces(c.hash); got != c.want {
			t.Errorf("%s: faces %q, want %q", c.what, got, c.want)
		}
	}
	if got := countRows(t, db, "select count(*) from `people`"); got != 2 {
		t.Errorf("%d people, want Ana and Bob alone: the person deleted came back, or a face found anew wasn't filed under them", got)
	}
	if got := countRows(t, db, "select count(*) from `people` where (`id` = ? and `name` = 'Ana') or (`id` = ? and `name` = 'Bob')", anaID, bobID); got != 2 {
		t.Errorf("Ana and Bob: %d of them kept with their names", got)
	}
	if got := countRows(t, db, "select count(*) from `people_by_hand`"); got != 0 {
		t.Errorf("%d people by hand: the face found takes the place of Bob's row", got)
	}
	if got := countRows(t, db, "select count(*) from `file_tags` where `hash` = ? and `tag` = 'beach'", hAna); got != 1 {
		t.Error("the tag went")
	}
	passes := det.passes()
	if len(passes) != 2 || passes[96] != 1 || passes[120] != 1 {
		t.Errorf("model passes by photo width %v, want one each for the two photos sent while off (96, 120)", passes)
	}

	// Again: nothing left to look at, nothing changed.
	if err := mg.Reprocess(ses, false); err != nil {
		t.Fatal(err)
	}
	waitUpTo(t, 30*time.Second, "the second reprocess", func() bool {
		status, _, processed, err := mg.ReprocessStatus()
		return err == nil && status == "completed" && processed > 0
	})
	if passes := det.passes(); len(passes) != 0 {
		t.Errorf("a second Reprocess looked again: %v", passes)
	}
	if got := countRows(t, db, "select count(*) from `faces` where `kind` = 0"); got != 7 {
		t.Errorf("%d faces after a second Reprocess, want 7", got)
	}
}
