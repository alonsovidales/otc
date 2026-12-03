// SPDX-License-Identifier: AGPL-3.0-or-later

//
//  PhotoNotes.swift
//  OffTheCloud
//
//  Notes (device release 185): the note a user writes on a photo or video
//  of their own library, to remember what it is and to find it by - the
//  search finds a photo by the words of its note (SearchPhotos.text,
//  SmartSearch.swift). The device keeps it with the photo's content,
//  encrypted with the user's key (GetPhotoNote, SetPhotoNote), so every
//  copy shows it and no shared link or post carries it. The web
//  (photoNote.tsx) and Android follow the same rules:
//    - Only on a device that has notes (Settings.photo_notes; absent = a
//      device before them: no caption, no block, nothing asked), and only
//      for an item the device holds, in the viewer of the user's own
//      library (ImageModal: Images, Files, the map, a memory) - the items
//      that have a heart.
//    - The viewer asks for the note of the item it shows, each path once
//      while it is open; an answer for an item it has left is only kept
//      for coming back to it. No answer: no note shown, and asked again
//      the next time the item or its Info is opened.
//    - The caption: the note over the bottom of the photo, two lines of it;
//      a tap opens Info, which shows it whole. A video's is a line above
//      the player instead, clear of the player's own controls.
//    - Info's first block, there as soon as Info opens: the note under
//      "Note" with Edit, or Add a note; either opens a text field with
//      Save and Cancel. Saving it empty removes the note. The block and
//      the caption then show the note as the device kept it; what was
//      typed stays when the device didn't save it, under its own words
//      for why (a demo device refuses) or "Couldn't save the note".
//

import SwiftUI

/// The rules of a photo's or video's note.
enum PhotoNote {
    /// The most characters of a note the device keeps (cMaxPhotoNote),
    /// counted as it counts them: Unicode code points.
    static let limit = 2000

    /// Whether the viewer has a note for `item`: one the device holds
    /// (never a photo only on this phone), on a device with notes
    /// (`notes`: Settings.photo_notes, nil for a device before them).
    static func offered(_ item: PhotoGalleryVM.Item?, notes: Bool?) -> Bool {
        guard let item, notes == true else { return false }
        return FavouriteAsk.eligible(item)
    }

    /// A note as it is sent: trimmed, at most `limit` characters - the
    /// device's own rule (cleanNote), so what it answers is what was sent.
    /// "" removes the note.
    static func sent(_ typed: String) -> String {
        let trimmed = typed.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.unicodeScalars.count > limit else { return trimmed }
        var cut = String.UnicodeScalarView()
        cut.append(contentsOf: trimmed.unicodeScalars.prefix(limit))
        return String(cut).trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// What the text field keeps of what was typed or pasted into it: at
    /// most `limit` characters as the device counts them, never half of
    /// what the user sees as one (an emoji of several code points goes
    /// whole).
    static func limited(_ typed: String) -> String {
        guard typed.unicodeScalars.count > limit else { return typed }
        var kept = ""
        var count = 0
        for ch in typed {
            count += ch.unicodeScalars.count
            if count > limit { break }
            kept.append(ch)
        }
        return kept
    }

    /// What the caption over the photo says: the note - nil when there is
    /// none (not asked, not answered yet, or the photo has none).
    static func caption(_ note: String?) -> String? {
        guard let note, !note.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return nil }
        return note
    }

    /// What saving a note came to.
    enum Saved: Equatable {
        /// The note as the device kept it ("" once removed).
        case kept(String)
        /// Not saved: the device's words for why, nil when it gave none or
        /// didn't answer.
        case failed(String?)
    }

    /// The answer to SetPhotoNote, read; nil is no answer.
    static func saved(_ resp: Msg_RespEnvelope?) -> Saved {
        guard let resp else { return .failed(nil) }
        if !resp.error, case .respPhotoNote(let n) = resp.payload { return .kept(n.note) }
        return .failed(resp.errorMessage.isEmpty ? nil : resp.errorMessage)
    }

    /// What Info says under the field when the note wasn't saved: the
    /// device's words, or the app's own.
    static func failure(_ words: String?) -> String {
        words ?? S.appPhotosViewerNoteFailed
    }

    /// What Info's block shows.
    enum Block: Equatable {
        /// The note, whole, under its heading with Edit.
        case note(String)
        /// No note: Add a note alone.
        case add
        /// The text field, with Save and Cancel.
        case editing
    }

    /// Info's block for `note` (what the device answered, "" for none or
    /// not yet) while `editing` or not.
    static func block(note: String, editing: Bool) -> Block {
        if editing { return .editing }
        return caption(note).map(Block.note) ?? .add
    }
}

/// The notes of the items a viewer showed, as the device answered them:
/// one per viewer (PhotoGalleryVM.notes), emptied when it closes.
@MainActor
final class PhotoNotesModel: ObservableObject {
    /// What the device answered, by path: "" for an item without a note.
    @Published private(set) var known: [String: String] = [:]
    /// The paths whose question is on its way.
    private var asking: Set<String> = []
    /// Each opening of the viewer: an answer for the one before is dropped.
    private var opening = 0

    /// Sends the question. Tests answer in the device's place.
    var request: @MainActor (Msg_ReqEnvelope.OneOf_Payload) async throws -> Msg_RespEnvelope = { payload in
        try await OTCConnection.shared.request { $0.payload = payload }
    }

    /// The note of the item at `path`: "" until the device answers, and
    /// when it has none.
    func note(_ path: String?) -> String {
        path.flatMap { known[$0] } ?? ""
    }

    /// The viewer shows the item at `path`: its note is asked for, once -
    /// not again while the question is on its way or once it is answered.
    /// An error, or no answer, shows no note and leaves it to be asked
    /// again. The question on its way, or nil when none was asked.
    @discardableResult
    func shown(_ path: String) -> Task<Void, Never>? {
        guard !path.isEmpty, known[path] == nil, !asking.contains(path) else { return nil }
        asking.insert(path)
        let mine = opening
        return Task { [weak self] in
            var g = Msg_GetPhotoNote()
            g.path = path
            let resp = try? await self?.request(.reqGetPhotoNote(g))
            guard let self, mine == self.opening else { return }
            self.asking.remove(path)
            guard let resp, !resp.error, case .respPhotoNote(let n) = resp.payload else { return }
            // Not over a note saved while the question was on its way.
            if self.known[path] == nil { self.known[path] = n.note }
        }
    }

    /// Info's Save: `typed` becomes the note of the item at `path` ("" or
    /// only spaces removes it). Kept, the caption and the block show what
    /// the device answered.
    func save(_ path: String, _ typed: String) async -> PhotoNote.Saved {
        var set = Msg_SetPhotoNote()
        set.path = path
        set.note = PhotoNote.sent(typed)
        let mine = opening
        let done = PhotoNote.saved(try? await request(.reqSetPhotoNote(set)))
        if case .kept(let note) = done, mine == opening { known[path] = note }
        return done
    }

    /// The viewer closed: the next one asks for itself (a note may have
    /// been changed on another app meanwhile).
    func closed() {
        opening &+= 1
        asking = []
        if !known.isEmpty { known = [:] }
    }
}

extension PhotoGalleryVM {
    /// The viewer has a note for the open item: the caption when it has
    /// one, and Info's block.
    var noteOffered: Bool {
        PhotoNote.offered(openItem, notes: hasNotes())
    }

    /// Asks for the open item's note, if the viewer has one for it.
    func askNote() {
        guard noteOffered, let path = openPath else { return }
        notes.shown(path)
    }
}

/// The open item's note over the viewer: two lines of it on a dark band,
/// readable on any photo. A tap opens Info, which shows it whole and
/// edits it. Nothing at all without a note.
struct PhotoNoteCaption: View {
    @ObservedObject var vm: PhotoGalleryVM
    @ObservedObject var notes: PhotoNotesModel
    /// The item this caption is for: only the open one has it.
    let path: String

    var body: some View {
        if vm.openPath == path, vm.noteOffered, let note = PhotoNote.caption(notes.note(path)) {
            Button { vm.openInfo() } label: {
                Text(note)
                    .font(.subheadline)
                    .foregroundStyle(.white)
                    .lineLimit(2)
                    .truncationMode(.tail)
                    .multilineTextAlignment(.leading)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.vertical, 10)
                    .background(.black.opacity(0.6))
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            // VoiceOver: "Note", then its words; the tap is Info's.
            .accessibilityLabel(S.appPhotosViewerNoteTitle)
            .accessibilityValue(note)
            .accessibilityHint(S.appPhotosViewerMoreInfo)
        }
    }
}

/// Info's Note block, its first: the note with Edit beside the heading,
/// or Add a note; either opens a text field with Save and Cancel. Saving
/// it empty removes the note. What was typed stays when the device didn't
/// save it. One per item (Info closes as the viewer moves on), so a draft
/// never follows the viewer to another photo.
struct PhotoNoteSection: View {
    /// The note as the device answered it: "" for none, or not yet.
    let note: String
    /// Sends what was typed, and says what came of it.
    let save: (String) async -> PhotoNote.Saved

    /// What is being typed; nil while the field is closed.
    @State private var draft: String?
    /// SetPhotoNote is on its way: Save and Cancel wait.
    @State private var saving = false
    /// Why the last Save didn't save, until the next one or Cancel.
    @State private var failed: String?
    @FocusState private var typing: Bool

    var body: some View {
        let block = PhotoNote.block(note: note, editing: draft != nil)
        Section {
            switch block {
            case .editing:
                editor
            case .add:
                Button(S.appPhotosViewerNoteAdd, action: open)
            case .note(let text):
                Text(text)
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .fixedSize(horizontal: false, vertical: true)
            }
        } header: {
            // Add a note stands alone: the button says what it is.
            if block != .add {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    Text(S.appPhotosViewerNoteTitle)
                        .accessibilityAddTraits(.isHeader)
                    Spacer(minLength: 0)
                    if block != .editing {
                        Button(S.appPhotosViewerNoteEdit, action: open)
                            .buttonStyle(.borderless)
                            .font(.subheadline)
                            .textCase(nil)
                            .fixedSize()
                    }
                }
            }
        }
    }

    /// The field, the hint under it, why it wasn't saved, and Cancel and
    /// Save: one row, so nothing of it is a row to tap by itself.
    private var editor: some View {
        VStack(alignment: .leading, spacing: 10) {
            TextField(
                S.appPhotosViewerNotePlaceholder,
                text: Binding(
                    get: { draft ?? "" },
                    set: { draft = PhotoNote.limited($0) }
                ),
                axis: .vertical
            )
            .lineLimit(3...10)
            .focused($typing)
            .onAppear { typing = true }
            Text(S.appPhotosViewerNoteHint)
                .font(.footnote)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            if let failed {
                Text(failed)
                    .font(.footnote)
                    .foregroundStyle(.red)
                    .fixedSize(horizontal: false, vertical: true)
            }
            HStack(spacing: 12) {
                Spacer(minLength: 0)
                Button(S.commonCancel, action: cancel)
                    .buttonStyle(.bordered)
                Button(S.commonSave, action: submit)
                    .buttonStyle(.borderedProminent)
            }
            .disabled(saving)
        }
        .padding(.vertical, 4)
    }

    private func open() {
        failed = nil
        draft = note
    }

    private func cancel() {
        failed = nil
        draft = nil
    }

    private func submit() {
        guard let typed = draft, !saving else { return }
        saving = true
        failed = nil
        Task {
            let done = await save(typed)
            saving = false
            switch done {
            case .kept:
                draft = nil
            case .failed(let words):
                let why = PhotoNote.failure(words)
                failed = why
                Announce.polite(why)
            }
        }
    }
}
