// SPDX-License-Identifier: AGPL-3.0-or-later

package filesmanager

import (
	"bytes"
	"image"
	"image/jpeg"
	"sync"
	"testing"
	"time"

	facerecognition "github.com/alonsovidales/otc/face_recognition"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// oneFaceDetector finds one face, the same person's, in every photo.
type oneFaceDetector struct {
	mu    sync.Mutex
	calls int
	crop  []byte
}

func (d *oneFaceDetector) DetectFaces(image.Image) ([]facerecognition.FaceDetection, error) {
	d.mu.Lock()
	d.calls++
	d.mu.Unlock()
	emb := make([]float32, 128)
	emb[0] = 1
	return []facerecognition.FaceDetection{{X: 2, Y: 2, W: 12, H: 12, Score: 0.9, Embedding: emb, Thumbnail: d.crop}}, nil
}

func newOneFaceDetector(t *testing.T) *oneFaceDetector {
	var crop bytes.Buffer
	if err := jpeg.Encode(&crop, quadrants(16, 16), nil); err != nil {
		t.Fatal(err)
	}
	return &oneFaceDetector{crop: crop.Bytes()}
}

// waitProcessed waits for the lanes to be idle and nothing to be pending.
func waitProcessed(t *testing.T, mg *Manager) {
	t.Helper()
	waitUpTo(t, 20*time.Second, "the processing lanes", func() bool {
		if mg.lanes == nil || mg.lanes.fast.busy() || mg.lanes.analysis.busy() {
			return false
		}
		pending, err := mg.dao.PendingAnalysis()
		return err == nil && len(pending) == 0
	})
}

// Photos added to a folder the computer already syncs, the ways the
// Windows app sends them: each gets its faces.
func TestFacesOfPhotosAddedToASyncedFolderMySQL(t *testing.T) {
	mg, ses, db := compressTestDB(t)
	det := newOneFaceDetector(t)
	mg.faceRecognizer = det
	if err := mg.dao.SetFaceRecognitionEnabled(true); err != nil {
		t.Fatal(err)
	}
	faces := func(hash string) int {
		return countRows(t, db, "select count(*) from `faces` where `hash` = ?", hash)
	}
	taken := timestamppb.New(time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC))

	// The folder as it was: one photo, processed.
	first := uniqueJPEG(t, 64, 48)
	if _, err := mg.UploadFile(ses, "/windows/PC/Photos/a.jpg", first, true, taken, taken, ""); err != nil {
		t.Fatal(err)
	}
	waitProcessed(t, mg)
	if n := faces(sha256Hex(first)); n != 1 {
		t.Fatalf("the first photo has %d faces", n)
	}

	// A photo added later, sent in chunks as otc-sync does.
	added := uniqueJPEG(t, 72, 48)
	hash := sha256Hex(added)
	id, _, err := mg.BeginUpload(ses, "/windows/PC/Photos/b.jpg", int64(len(added)), true, taken, taken, "", hash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mg.UploadChunk(ses, id, 0, added, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := mg.FinishUpload(ses, id, hash, "owner"); err != nil {
		t.Fatal(err)
	}
	waitProcessed(t, mg)
	if n := faces(hash); n != 1 {
		t.Errorf("the photo added in chunks has %d faces", n)
	}

	// The folder upload only (a drive imported so), then another photo.
	if err := mg.SetUploadOnly("/windows/PC/Photos/", true); err != nil {
		t.Fatal(err)
	}
	third := uniqueJPEG(t, 80, 48)
	hash3 := sha256Hex(third)
	id, _, err = mg.BeginUpload(ses, "/windows/PC/Photos/c.jpg", int64(len(third)), true, taken, taken, "", hash3, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mg.UploadChunk(ses, id, 0, third, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := mg.FinishUpload(ses, id, hash3, "owner"); err != nil {
		t.Fatal(err)
	}
	waitProcessed(t, mg)
	if n := faces(hash3); n != 1 {
		t.Errorf("the photo added to an upload-only folder has %d faces", n)
	}

	// A photo the device already had - sent from the phone while face
	// recognition was off - copied into the folder: linked, not sent, and
	// not looked at (face recognition affects what is uploaded while it is
	// on). Reprocess Media looks at it (reprocess_mysql_test.go).
	if err := mg.dao.SetFaceRecognitionEnabled(false); err != nil {
		t.Fatal(err)
	}
	phone := uniqueJPEG(t, 88, 48)
	hash4 := sha256Hex(phone)
	if _, err := mg.UploadFile(ses, "/phone/IMG_9.jpg", phone, true, taken, taken, ""); err != nil {
		t.Fatal(err)
	}
	waitProcessed(t, mg)
	if err := mg.dao.SetFaceRecognitionEnabled(true); err != nil {
		t.Fatal(err)
	}
	if has, err := mg.HasFile(hash4, ""); err != nil || !has {
		t.Fatalf("HasFile: %v %v", has, err)
	}
	if _, err := mg.LinkFile(ses, "/windows/PC/Photos/IMG_9.jpg", hash4, true, taken, taken, ""); err != nil {
		t.Fatal(err)
	}
	waitProcessed(t, mg)
	if n := faces(hash4); n != 0 {
		t.Errorf("the photo linked into the folder, processed while face recognition was off, has %d faces", n)
	}
}
