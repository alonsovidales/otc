// SPDX-License-Identifier: AGPL-3.0-or-later

import Combine
import Foundation
import Testing
@testable import OffTheCloud

/// Notes (PhotoNotes.swift, device release 185): the search's free-text row
/// offered on every device with notes, what is sent as a note, what the
/// caption and Info's block show, the viewer asking for the open item's
/// note once, and what a Save comes to. The web's photoNote tests and
/// Android's have the same rules.

@MainActor
private func waitFor(_ seconds: Double = 3, _ done: () -> Bool) async {
    let end = Date() + seconds
    while !done() && Date() < end {
        try? await Task.sleep(nanoseconds: 10_000_000)
    }
}

private func item(_ path: String, mime: String = "image/jpeg", local: Bool = false) -> PhotoGalleryVM.Item {
    PhotoGalleryVM.Item(id: path, path: path, mime: mime, size: 1, thumbData: nil, localURL: nil,
                        isLocalOnly: local, hash: "h\(path)")
}

/// Settings of a device with notes (`notes` true), or before them (nil).
@MainActor
private func settings(notes: Bool? = nil, smart: Bool? = nil, text: Bool? = nil) -> Msg_Settings {
    var s = Msg_Settings()
    if let notes { s.photoNotes = notes }
    if let smart { s.smartSearchEnabled = smart }
    if let text { s.textInPhotosEnabled = text }
    return s
}

/// The device, for the notes' requests: the note each path holds, what it
/// was asked, and how it answers.
@MainActor
private final class NotesDevice {
    var notes: [String: String] = [:]
    var gets: [String] = []
    var sets: [Msg_SetPhotoNote] = []
    /// How GetPhotoNote / SetPhotoNote are refused: nil is answered.
    var getRefusal: (code: String, message: String)?
    var setRefusal: (code: String, message: String)?
    /// No answer at all.
    var getThrows = false
    var setThrows = false
    /// GetPhotoNote answers, read when asked, held until `releaseGets`.
    var holdGets = false
    private var heldGets: [CheckedContinuation<Void, Never>] = []

    var getsHeld: Int { heldGets.count }

    func releaseGets() {
        let held = heldGets
        heldGets = []
        held.forEach { $0.resume() }
    }

    private func refusal(_ r: (code: String, message: String)) -> Msg_RespEnvelope {
        var e = Msg_RespEnvelope()
        e.error = true
        e.errorCode = r.code
        e.errorMessage = r.message
        return e
    }

    private func answer(_ note: String) -> Msg_RespEnvelope {
        var n = Msg_PhotoNote()
        n.note = note
        var e = Msg_RespEnvelope()
        e.payload = .respPhotoNote(n)
        return e
    }

    func attach(_ model: PhotoNotesModel) {
        model.request = { [weak self] payload in
            guard let self else { throw CancellationError() }
            switch payload {
            case .reqGetPhotoNote(let g):
                self.gets.append(g.path)
                if self.getThrows { throw CancellationError() }
                if let r = self.getRefusal { return self.refusal(r) }
                // Read now, answered once let go: the device read it before
                // whatever was saved meanwhile.
                let note = self.notes[g.path] ?? ""
                if self.holdGets {
                    await withCheckedContinuation { self.heldGets.append($0) }
                }
                return self.answer(note)
            case .reqSetPhotoNote(let s):
                self.sets.append(s)
                if self.setThrows { throw CancellationError() }
                if let r = self.setRefusal { return self.refusal(r) }
                // As the device keeps it: trimmed ("" removes it).
                let kept = s.note.trimmingCharacters(in: .whitespacesAndNewlines)
                self.notes[s.path] = kept.isEmpty ? nil : kept
                return self.answer(kept)
            default:
                throw CancellationError()
            }
        }
    }
}

@MainActor
struct PhotoNotesSearchTests {
    @Test func aDeviceWithNotesAlwaysOffersTheWords() {
        // Smart search and Text in photos both off, or not there at all.
        #expect(SmartSearchSupport.searchable(on: false, model: .ready, text: false, notes: true))
        #expect(SmartSearchSupport.searchable(on: nil, model: .ready, text: nil, notes: true))
        #expect(SmartSearchSupport.searchable(on: true, model: .missing, text: false, notes: true))
        // A device before notes: as before.
        #expect(!SmartSearchSupport.searchable(on: false, model: .ready, text: false, notes: nil))
        #expect(!SmartSearchSupport.searchable(on: false, model: .ready, text: false, notes: false))
        #expect(SmartSearchSupport.searchable(on: true, model: .ready, text: false, notes: nil))
        #expect(SmartSearchSupport.searchable(on: false, model: .ready, text: true, notes: nil))
    }

    @Test func settingsSayWhetherTheDeviceHasNotes() {
        let s = SmartSearchSupport()
        #expect(s.notes == nil && !s.hasNotes && !s.searchable)
        s.deviceSaid(settings: settings(notes: true, smart: false, text: false))
        #expect(s.notes == true && s.hasNotes && s.searchable)
        // A refusal takes Text in photos off, never the notes.
        s.textRefused()
        s.set(false)
        #expect(s.hasNotes && s.searchable)
        // A device before notes says nothing of them.
        s.deviceSaid(settings: settings(smart: false, text: false))
        #expect(s.notes == nil && !s.hasNotes && !s.searchable)
        // Log Out: the next device says for itself.
        s.deviceSaid(settings: settings(notes: true))
        s.reset()
        #expect(s.notes == nil && !s.searchable)
    }

    @Test func theRowComesAndGoesWithTheNotes() {
        let s = SmartSearchSupport()
        var seen: [Bool] = []
        let watching = s.searchableChanges.sink { seen.append($0) }
        s.deviceSaid(settings: settings(notes: true, smart: false, text: false))
        s.deviceSaid(settings: settings(notes: true, smart: true, text: true))
        s.deviceSaid(settings: settings(smart: false, text: false))
        watching.cancel()
        #expect(seen == [false, true, false])
    }
}

struct PhotoNoteRulesTests {
    @Test func onlyAnItemTheDeviceHoldsOnADeviceWithNotes() {
        #expect(PhotoNote.offered(item("/a.jpg"), notes: true))
        #expect(PhotoNote.offered(item("/a.mp4", mime: "video/mp4"), notes: true))
        // A device before notes.
        #expect(!PhotoNote.offered(item("/a.jpg"), notes: nil))
        #expect(!PhotoNote.offered(item("/a.jpg"), notes: false))
        // Only on this phone, or nothing open.
        #expect(!PhotoNote.offered(item("/a.jpg", local: true), notes: true))
        #expect(!PhotoNote.offered(item(""), notes: true))
        #expect(!PhotoNote.offered(nil, notes: true))
    }

    @Test func aNoteIsSentTrimmedAndAtMostTheLimit() {
        #expect(PhotoNote.sent("  Grandma's 80th \n") == "Grandma's 80th")
        #expect(PhotoNote.sent("one\ntwo") == "one\ntwo")
        #expect(PhotoNote.sent(" \n\t ") == "")
        #expect(PhotoNote.sent("") == "")
        let long = String(repeating: "a", count: PhotoNote.limit + 50)
        #expect(PhotoNote.sent(long).count == PhotoNote.limit)
        #expect(PhotoNote.sent(String(repeating: "a", count: PhotoNote.limit)).count == PhotoNote.limit)
        // Cut at a space: trimmed again, as the device does.
        let spaced = String(repeating: "a", count: PhotoNote.limit - 1) + " b"
        #expect(PhotoNote.sent(spaced) == String(repeating: "a", count: PhotoNote.limit - 1))
        // Counted as the device counts: code points, not what the eye
        // sees as one (a flag is two).
        let flags = String(repeating: "🇪🇸", count: PhotoNote.limit)
        #expect(PhotoNote.sent(flags).unicodeScalars.count == PhotoNote.limit)
    }

    @Test func theFieldKeepsAtMostTheLimit() {
        #expect(PhotoNote.limited("hello") == "hello")
        // Spaces and line ends stay while typing: only Save trims.
        #expect(PhotoNote.limited(" a \n") == " a \n")
        let exact = String(repeating: "a", count: PhotoNote.limit)
        #expect(PhotoNote.limited(exact) == exact)
        #expect(PhotoNote.limited(exact + "bcd") == exact)
        // Never half an emoji: the family of seven code points that
        // doesn't fit goes whole.
        let family = "👨‍👩‍👧‍👦"
        let nearly = String(repeating: "a", count: PhotoNote.limit - 3)
        #expect(PhotoNote.limited(nearly + family) == nearly)
        #expect(PhotoNote.limited(nearly + "abc" + family) == nearly + "abc")
        #expect(PhotoNote.limited(String(repeating: family, count: PhotoNote.limit)).unicodeScalars.count <= PhotoNote.limit)
    }

    @Test func theCaptionShowsOnlyANote() {
        #expect(PhotoNote.caption("At the lake") == "At the lake")
        #expect(PhotoNote.caption("one\ntwo") == "one\ntwo")
        #expect(PhotoNote.caption("") == nil)
        #expect(PhotoNote.caption("  \n") == nil)
        #expect(PhotoNote.caption(nil) == nil)
    }

    @Test func whatInfosBlockShows() {
        #expect(PhotoNote.block(note: "", editing: false) == .add)
        #expect(PhotoNote.block(note: "At the lake", editing: false) == .note("At the lake"))
        #expect(PhotoNote.block(note: "", editing: true) == .editing)
        #expect(PhotoNote.block(note: "At the lake", editing: true) == .editing)
    }

    @Test func whatASaveCameTo() {
        var n = Msg_PhotoNote()
        n.note = "At the lake"
        var kept = Msg_RespEnvelope()
        kept.payload = .respPhotoNote(n)
        #expect(PhotoNote.saved(kept) == .kept("At the lake"))
        // Removed: the device answers no note.
        var removed = Msg_RespEnvelope()
        removed.payload = .respPhotoNote(Msg_PhotoNote())
        #expect(PhotoNote.saved(removed) == .kept(""))
        // Refused in the device's words (a demo device), or without any.
        var refused = Msg_RespEnvelope()
        refused.error = true
        refused.errorCode = "demo"
        refused.errorMessage = "This is a demo: nothing can be changed"
        #expect(PhotoNote.saved(refused) == .failed("This is a demo: nothing can be changed"))
        refused.errorMessage = ""
        #expect(PhotoNote.saved(refused) == .failed(nil))
        // Another answer, or none.
        var ack = Msg_RespEnvelope()
        ack.payload = .respAck(Msg_Ack())
        #expect(PhotoNote.saved(ack) == .failed(nil))
        #expect(PhotoNote.saved(nil) == .failed(nil))
    }

    /// Compared with the key, not the English: another suite may be
    /// switching the app's language meanwhile.
    @Test func aFailureIsWordedByTheDeviceOrOurs() {
        #expect(PhotoNote.failure("Not on the demo") == "Not on the demo")
        #expect(PhotoNote.failure(nil) == S.appPhotosViewerNoteFailed)
    }
}

@MainActor
struct PhotoNotesModelTests {
    private func model() -> (PhotoNotesModel, NotesDevice) {
        let m = PhotoNotesModel()
        let d = NotesDevice()
        d.attach(m)
        return (m, d)
    }

    @Test func eachItemIsAskedOnce() async {
        let (m, d) = model()
        d.notes = ["/a.jpg": "At the lake"]
        #expect(m.note("/a.jpg") == "" && m.note(nil) == "")
        await m.shown("/a.jpg")?.value
        #expect(m.note("/a.jpg") == "At the lake")
        // Swiping back: its answer is there, nothing asked.
        await m.shown("/b.jpg")?.value
        #expect(m.shown("/a.jpg") == nil)
        #expect(m.shown("/b.jpg") == nil)
        #expect(m.note("/b.jpg") == "")
        #expect(d.gets == ["/a.jpg", "/b.jpg"])
        // No path, nothing asked.
        #expect(m.shown("") == nil)
    }

    @Test func aQuestionOnItsWayIsNotAskedAgain() async {
        let (m, d) = model()
        d.notes = ["/a.jpg": "At the lake"]
        d.holdGets = true
        let first = m.shown("/a.jpg")
        await waitFor { d.getsHeld == 1 }
        #expect(m.shown("/a.jpg") == nil)
        // The viewer moved on meanwhile: the answer is kept for coming
        // back, under its own path only.
        let second = m.shown("/b.jpg")
        await waitFor { d.getsHeld == 2 }
        #expect(m.note("/a.jpg") == "" && m.note("/b.jpg") == "")
        d.releaseGets()
        await first?.value
        await second?.value
        #expect(m.note("/a.jpg") == "At the lake")
        #expect(m.note("/b.jpg") == "")
        #expect(d.gets == ["/a.jpg", "/b.jpg"])
    }

    @Test func noAnswerShowsNoNoteAndIsAskedAgain() async {
        let (m, d) = model()
        d.notes = ["/a.jpg": "At the lake"]
        d.getThrows = true
        await m.shown("/a.jpg")?.value
        #expect(m.note("/a.jpg") == "" && m.known.isEmpty)
        d.getThrows = false
        d.getRefusal = ("", "error checking device state")
        await m.shown("/a.jpg")?.value
        #expect(m.known.isEmpty)
        d.getRefusal = nil
        await m.shown("/a.jpg")?.value
        #expect(m.note("/a.jpg") == "At the lake")
        #expect(d.gets == ["/a.jpg", "/a.jpg", "/a.jpg"])
    }

    @Test func saveShowsWhatTheDeviceKept() async {
        let (m, d) = model()
        await m.shown("/a.jpg")?.value
        #expect(await m.save("/a.jpg", "  At the lake \n") == .kept("At the lake"))
        #expect(d.sets.map(\.path) == ["/a.jpg"] && d.sets.map(\.note) == ["At the lake"])
        #expect(m.note("/a.jpg") == "At the lake")
        // Saved empty: removed.
        #expect(await m.save("/a.jpg", "   ") == .kept(""))
        #expect(d.sets.last?.note == "")
        #expect(m.note("/a.jpg") == "" && d.notes["/a.jpg"] == nil)
    }

    @Test func aRefusedSaveKeepsTheNoteAsItWas() async {
        let (m, d) = model()
        d.notes = ["/a.jpg": "At the lake"]
        await m.shown("/a.jpg")?.value
        d.setRefusal = ("demo", "This is a demo: nothing can be changed")
        #expect(await m.save("/a.jpg", "Other") == .failed("This is a demo: nothing can be changed"))
        #expect(m.note("/a.jpg") == "At the lake")
        d.setRefusal = ("", "")
        #expect(await m.save("/a.jpg", "Other") == .failed(nil))
        d.setRefusal = nil
        d.setThrows = true
        #expect(await m.save("/a.jpg", "Other") == .failed(nil))
        #expect(m.note("/a.jpg") == "At the lake")
        #expect(d.sets.count == 3)
    }

    /// The question read the note before the Save and answers after it:
    /// the saved one stays.
    @Test func aLateAnswerNeverReplacesASavedNote() async {
        let (m, d) = model()
        d.notes = ["/a.jpg": "Old"]
        d.holdGets = true
        let asked = m.shown("/a.jpg")
        await waitFor { d.getsHeld == 1 }
        #expect(await m.save("/a.jpg", "New") == .kept("New"))
        d.releaseGets()
        await asked?.value
        #expect(m.note("/a.jpg") == "New")
    }

    @Test func aClosedViewerForgetsAndDropsWhatComesLate() async {
        let (m, d) = model()
        d.notes = ["/a.jpg": "At the lake", "/b.jpg": "Home"]
        await m.shown("/a.jpg")?.value
        d.holdGets = true
        let late = m.shown("/b.jpg")
        await waitFor { d.getsHeld == 1 }
        m.closed()
        #expect(m.known.isEmpty)
        d.releaseGets()
        await late?.value
        #expect(m.known.isEmpty)
        // The next viewer asks for itself.
        d.holdGets = false
        await m.shown("/a.jpg")?.value
        #expect(m.note("/a.jpg") == "At the lake")
        #expect(d.gets == ["/a.jpg", "/b.jpg", "/a.jpg"])
    }
}

/// The viewer: the open item's note asked for as it shows, only on a
/// device with notes and only for an item the device holds.
@MainActor
struct PhotoNotesViewerTests {
    private func viewer(notes: Bool) -> (PhotoGalleryVM, NotesDevice) {
        let vm = PhotoGalleryVM()
        // Nothing of the viewer's own goes to the shared connection.
        vm.photoRequest = { _, _ in throw CancellationError() }
        vm.peopleRequest = { _, _ in throw CancellationError() }
        let hearts = FavouritesModel()
        hearts.request = { _ in throw CancellationError() }
        vm.favourites = hearts
        vm.hasNotes = { notes }
        let d = NotesDevice()
        d.attach(vm.notes)
        return (vm, d)
    }

    @Test func theOpenItemsNoteIsAskedAsItShows() async {
        let (vm, d) = viewer(notes: true)
        d.notes = ["/p/0.jpg": "At the lake", "/p/2.jpg": "First steps"]
        // Photos only: a video's own download isn't the test's to answer.
        vm.showFiles([item("/p/0.jpg"), item("/p/1.jpg"), item("/p/2.jpg")], startAt: 0)
        #expect(vm.noteOffered)
        await waitFor { vm.notes.note("/p/0.jpg") == "At the lake" }
        #expect(PhotoNote.caption(vm.notes.note(vm.openPath)) == "At the lake")
        vm.next()
        await waitFor { d.gets.count == 2 && vm.notes.known["/p/1.jpg"] != nil }
        #expect(PhotoNote.caption(vm.notes.note(vm.openPath)) == nil)
        vm.next()
        await waitFor { vm.notes.note("/p/2.jpg") == "First steps" }
        // Back: nothing asked again, Info's opening included.
        vm.prev()
        vm.prev()
        vm.openInfo()
        #expect(vm.notes.note(vm.openPath) == "At the lake")
        #expect(d.gets == ["/p/0.jpg", "/p/1.jpg", "/p/2.jpg"])
        // Closed: the next opening asks again.
        vm.closeModal()
        #expect(vm.notes.known.isEmpty && !vm.noteOffered)
        vm.showFiles([item("/p/0.jpg")], startAt: 0)
        await waitFor { d.gets.count == 4 }
        #expect(d.gets.last == "/p/0.jpg")
        vm.closeModal()
    }

    @Test func infoAsksAgainWhenTheViewerGotNoAnswer() async {
        let (vm, d) = viewer(notes: true)
        d.notes = ["/p/0.jpg": "At the lake"]
        d.getThrows = true
        vm.showFiles([item("/p/0.jpg")], startAt: 0)
        await waitFor { d.gets.count == 1 }
        // Let the failed question end before Info asks.
        await waitFor(0.2) { false }
        d.getThrows = false
        vm.openInfo()
        await waitFor { vm.notes.note("/p/0.jpg") == "At the lake" }
        #expect(d.gets == ["/p/0.jpg", "/p/0.jpg"])
        vm.closeModal()
    }

    @Test func nothingIsAskedOfADeviceBeforeNotes() async {
        let (vm, d) = viewer(notes: false)
        vm.showFiles([item("/p/0.jpg"), item("/p/1.jpg")], startAt: 0)
        #expect(!vm.noteOffered)
        vm.next()
        vm.openInfo()
        await waitFor(0.2) { !d.gets.isEmpty }
        #expect(d.gets.isEmpty && d.sets.isEmpty)
        vm.closeModal()
    }

    @Test func nothingIsAskedForAPhotoOnlyOnThisPhone() async {
        let (vm, d) = viewer(notes: true)
        vm.showFiles([item("/p/0.jpg", local: true)], startAt: 0)
        #expect(!vm.noteOffered)
        vm.openInfo()
        await waitFor(0.2) { !d.gets.isEmpty }
        #expect(d.gets.isEmpty)
        vm.closeModal()
    }
}
