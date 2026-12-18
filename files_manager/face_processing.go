// SPDX-License-Identifier: AGPL-3.0-or-later

package filesmanager

import (
	"image"

	"github.com/alonsovidales/otc/dao"
	facerecognition "github.com/alonsovidales/otc/face_recognition"
	"github.com/alonsovidales/otc/log"
	pb "github.com/alonsovidales/otc/proto/generated"
	"github.com/alonsovidales/otc/session"
	"github.com/google/uuid"
)

// processFaces runs face detection+recognition on a newly uploaded photo
// (issue #52), called from UploadFile's background goroutine right after
// its thumbnail is written. Gated by the face_recognition_enabled setting
// checked *right now*, not later - enabling the feature only ever affects
// photos uploaded from that point on. A photo uploaded while this was off
// is never revisited just because the setting gets turned on afterward:
// there's no backfill job, and deliberately so - the owner always knows
// exactly which photos were scanned purely from when they were uploaded
// relative to the toggle, never a surprise retroactive sweep of a library
// that might be years old. See db.sql's `faces` table doc comment for the
// storage side of the same reasoning. The photos sent while it was off are
// looked at only when the owner asks, with Reprocess Media (reprocess.go),
// which looks only at the photos never looked at (face_scans).
//
// One more model pass on top of the RAM++ tagger's own (see the tagging
// block just above this call in UploadFile) - not free, which is exactly
// why this stays off by default.
//
// Matching runs against the in-memory reference set (issue #173, see
// face_refs.go and loadFaceRefsLocked), not every stored face: this used
// to read and decrypt the whole faces table for every photo and recompute
// a person's medoid over all of their faces after every face, which made
// a full-library Reprocess take hours.
func (mg *Manager) processFaces(ses *session.Session, file *pb.File, img image.Image) {
	if mg.faceRecognizer == nil {
		return // [faces] not configured on this device - see Init
	}
	enabled, err := mg.dao.GetFaceRecognitionEnabled()
	if err != nil {
		log.Error("error checking face_recognition_enabled, skipping face detection:", err)
		return
	}
	if !enabled {
		return
	}
	// Faces are keyed by content, like tags and thumbnails, and looked for
	// once: a second pass on the same content (a backfill, a reprocess,
	// two uploads of it at once) stored a second set of rows for the same
	// faces, and brought back the people the owner deleted. A content
	// looked at is one with a person's face found in it, or a face_scans
	// row (dao.FacesLookedFor): one where none was found, or whose faces
	// went with a deleted person.
	if mg.facesLookedFor(file.Hash) {
		return
	}

	detections, err := mg.faceRecognizer.DetectFaces(img)
	if err != nil {
		log.Error("error detecting faces:", err)
		return
	}
	if len(detections) == 0 {
		mg.setFacesLookedFor(file.Hash)
		return
	}

	// Detection above runs unlocked (it's the expensive model pass, and
	// independent per photo); matching and storing is serialized on the
	// shared reference set.
	mg.faceRefsMu.Lock()
	defer mg.faceRefsMu.Unlock()
	// Again under the lock: another analysis of the same content may have
	// stored its faces while this one was detecting.
	if mg.facesLookedFor(file.Hash) {
		return
	}

	refs, err := mg.loadFaceRefsLocked(ses)
	if err != nil {
		log.Error("error listing existing face embeddings:", err)
		return
	}

	// Recorded as looked at only once every face is stored: a content none
	// of whose faces could be is looked at again (a Reprocess).
	stored := 0
	for _, det := range detections {
		personID := matchOrNewPerson(det.Embedding, refs)
		if personID == "" {
			personID = uuid.New().String()
			if err := mg.dao.CreatePerson(personID); err != nil {
				log.Error("error creating person for a newly detected face:", err)
				continue
			}
		}

		encoded := facerecognition.EncodeEmbedding(det.Embedding)
		faceID := uuid.New().String()
		quality := faceQuality(det.Thumbnail, det.W, det.H)
		if err := mg.dao.AddFace(faceID, file.Hash, personID, det.X, det.Y, det.W, det.H, ses.Encrypt(encoded), ses.Encrypt(det.Thumbnail), quality); err != nil {
			log.Error("error storing a detected face:", err)
			continue
		}
		stored++

		// So a second face in this same photo (or a later photo) can also
		// match this person through this face - subject to the reference
		// rule (issue #173, see personFaceRefs.add). The face row above is
		// stored either way; the person's face is chosen again when the
		// references changed or this one looks better than theirs
		// (face_covers.go).
		kept := refs.add(personID, faceID, det.Embedding)
		if p := refs[personID]; coverMayChange(p, kept, quality) {
			mg.chooseCoverLocked(ses, personID, p)
		}
	}
	if stored == len(detections) {
		mg.setFacesLookedFor(file.Hash)
	}
}

// facesLookedFor is dao.FacesLookedFor, false when it can't be answered
// (the faces are then detected, as they always were).
func (mg *Manager) facesLookedFor(hash string) bool {
	done, err := mg.dao.FacesLookedFor(hash)
	if err != nil {
		log.Error("could not check whether faces were looked for in", hash, ":", err)
		return false
	}
	return done
}

// setFacesLookedFor is dao.SetFacesLookedFor, logged when it fails: the
// content is then looked at again by the next Reprocess, and a face found
// in it already says it was.
func (mg *Manager) setFacesLookedFor(hash string) {
	if err := mg.dao.SetFacesLookedFor(hash); err != nil {
		log.Error("could not record that faces were looked for in", hash, ":", err)
	}
}

// forgetFaceScans is dao.DelFaceScans, logged when it fails (pets.go's
// forgetPetScans, for faces): content nothing uses any more, or kept out
// of Images.
func (mg *Manager) forgetFaceScans(hashes ...string) {
	if len(hashes) == 0 {
		return
	}
	if err := mg.dao.DelFaceScans(hashes...); err != nil {
		log.Error("could not forget that", len(hashes), "content(s) were looked at for faces:", err)
	}
}

// loadFaceRefsLocked returns the cached reference set, building it on
// first use (issue #173): every stored embedding is read and decrypted
// once per process (or once after InvalidateFaceRefs) instead of once per
// photo, and each person's references are picked with the same rule
// processFaces applies incrementally (personFaceRefs.add), offering faces
// in the database's row order. A person a delete took a reference from
// (faceRefsStale) is rebuilt the same way from their own faces only. The
// caller must hold faceRefsMu.
func (mg *Manager) loadFaceRefsLocked(ses *session.Session) (faceRefs, error) {
	if mg.faceRefs != nil {
		for personID := range mg.faceRefsStale {
			if personID == "" {
				continue // no one: never in the set
			}
			faces, err := mg.dao.ListPersonFaceEmbeddings(personID)
			if err != nil {
				log.Error("error listing a person's face embeddings, reading everyone's:", err)
				mg.faceRefs, mg.petRefs = nil, nil
				break
			}
			// Built afresh: with no face left (the person went too, or
			// kept only a name) they stay out, as a full build leaves them.
			delete(mg.faceRefs, personID)
			mg.faceRefs.addStored(ses, faces)
		}
		mg.faceRefsStale = nil
	}
	if mg.faceRefs != nil {
		return mg.faceRefs, nil
	}
	existing, err := mg.dao.ListFaceEmbeddings()
	if err != nil {
		return nil, err
	}
	refs := faceRefs{}
	refs.addStored(ses, existing)
	mg.faceRefs, mg.faceRefsStale = refs, nil
	return refs, nil
}

// addStored offers stored faces to their people's references, in order.
func (fr faceRefs) addStored(ses *session.Session, faces []dao.FaceEmbedding) {
	for _, e := range faces {
		if e.PersonID == "" {
			continue // no one's (faceRefs.add): not even decrypted
		}
		// Everything under faces.* is derived straight from the owner's
		// own photos - a face crop is as much "file content" as the photo
		// it was cut from, and an embedding is a biometric fingerprint of
		// it - so both get the same at-rest encryption as thumbnails/
		// originals elsewhere in files_manager (see GetThumbnail's
		// session.Decrypt). Only the decrypted references stay in this
		// process's memory, never on disk.
		plain, err := ses.Decrypt(e.Embedding)
		if err != nil {
			log.Error("error decrypting a stored face embedding, skipping it:", err)
			continue
		}
		fr.add(e.PersonID, e.ID, facerecognition.DecodeEmbedding(plain))
	}
}

// InvalidateFaceRefs drops the cached matching set (issue #173) so the
// next processFaces rebuilds it from the database. Called after anything
// outside processFaces changes faces or people - deleting or merging
// people - since the cache would otherwise
// keep matching against faces or person ids that no longer exist.
// Rebuilding lazily is simpler and safer than patching the cache in place,
// and those operations are rare. Safe on a nil Manager, for callers
// wired up without files_manager.
func (mg *Manager) InvalidateFaceRefs() {
	if mg == nil {
		return
	}
	mg.faceRefsMu.Lock()
	mg.faceRefs, mg.petRefs = nil, nil
	mg.faceRefsMu.Unlock()
}

// dropFacesOfHash removes the faces found in content nothing uses any
// more (its last file or version is gone), with what goes with them - see
// dao.DelFacesByHash - and takes them out of the matching set. Under
// faceRefsMu, which processFaces holds from matching to storing, so it
// can't add a face to a person deleted here, or have one of its faces
// deleted mid-way. Callers hold the hash's lock (the order is always the
// hash's lock, then faceRefsMu: processFaces takes no hash lock). A
// failure is only logged: the delete that got here has already happened.
func (mg *Manager) dropFacesOfHash(hash string) {
	// Nor that it was looked at: should the same content come again, its
	// faces are looked for.
	mg.forgetFaceScans(hash)
	mg.faceRefsMu.Lock()
	defer mg.faceRefsMu.Unlock()
	gone, err := mg.dao.DelFacesByHash(hash)
	if err != nil {
		// Whether the faces went is unknown: build the set again from
		// what is stored.
		mg.faceRefs, mg.petRefs = nil, nil
		log.Error("could not remove the faces of deleted content", hash, ":", err)
		return
	}
	if len(gone) > 0 {
		mg.forgetFacesLocked(gone)
		log.Debug("removed", len(gone), "face(s) of deleted content", hash)
	}
}

// forgetFacesLocked takes deleted faces out of the matching set. Dropping
// the whole set instead made the next photo with faces read and decrypt
// every stored embedding again - issue #173's per-photo cost, once per
// deleted photo while a folder went and photos were being analysed, all
// under faceRefsMu, which removeBlobIfUnused waits for holding a blob
// lock. A person who lost one of their references is marked stale and
// rebuilt from their own faces before the next match, as a full build
// would have done: that refills their set from the faces they have left,
// and leaves them out when there are none. A face that wasn't a reference
// changes nothing. Faces are added only under faceRefsMu, held here, so
// gone is every face that went. The caller holds faceRefsMu.
func (mg *Manager) forgetFacesLocked(gone []dao.DeletedFace) {
	// The pets' set is built again at the next pet (pets.go): they are
	// few, and a delete may have taken one of their faces.
	mg.petRefs = nil
	if mg.faceRefs == nil {
		return // built when next needed, from what is left
	}
	for _, f := range gone {
		p := mg.faceRefs[f.PersonID]
		if p == nil {
			continue
		}
		for i, r := range p.refs {
			if r.id == f.ID {
				p.remove(i)
				if mg.faceRefsStale == nil {
					mg.faceRefsStale = map[string]bool{}
				}
				mg.faceRefsStale[f.PersonID] = true
				break
			}
		}
	}
}

// sweepOrphanFaces removes, once per start, the faces of content deleted
// before they went with it (or whose removal failed), each under its
// hash's lock and only if nothing uses the content now.
func (mg *Manager) sweepOrphanFaces() {
	hashes, err := mg.dao.OrphanFaceHashes()
	if err != nil {
		log.Error("could not look for the faces of deleted content:", err)
		return
	}
	for _, h := range hashes {
		unlock := lockBlob(h)
		if referenced, err := mg.dao.HashReferenced(h); err == nil && !referenced {
			mg.dropFacesOfHash(h)
		}
		unlock()
	}
	if len(hashes) > 0 {
		log.Info("removed the faces of", len(hashes), "deleted photo(s)")
	}
}

// matchOrNewPerson returns the person id of whichever reference face is
// the closest match above face_recognition's same-person threshold, or ""
// if none clears it - the caller creates a new person in that case. It
// never answers with a face taken off its person (person_id "", see
// dao.RemoveFromPerson): those are no one's, and never references. Only
// each person's references are compared (issue #173), not every face ever
// stored. Pure logic, deliberately separate from processFaces' DB/model
// plumbing so it's directly unit-testable without a real database or the
// actual models.
func matchOrNewPerson(embedding []float32, refs faceRefs) string {
	return matchIn(embedding, refs, facerecognition.IsSamePersonScore)
}

// matchIn is matchOrNewPerson against refs with same's threshold: the
// people's, or the pets' (pets.go).
func matchIn(embedding []float32, refs faceRefs, same func(float32) bool) string {
	bestPersonID := ""
	var bestScore float32
	for personID, p := range refs {
		if personID == "" {
			// No one's faces are never references (faceRefs.add); and ""
			// here means "no match" - never "the person no one".
			continue
		}
		for _, r := range p.refs {
			score := facerecognition.CosineSimilarity(embedding, r.emb)
			if score > bestScore {
				bestScore = score
				bestPersonID = personID
			}
		}
	}
	if bestPersonID != "" && same(bestScore) {
		return bestPersonID
	}
	return ""
}
