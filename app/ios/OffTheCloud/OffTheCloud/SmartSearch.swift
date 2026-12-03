// SPDX-License-Identifier: AGPL-3.0-or-later

//
//  SmartSearch.swift
//  OffTheCloud
//
//  Smart search (beta, device release 151): photos found by describing
//  them ("kids in the snow", "un perro en la playa"), worked out on the
//  device (SigLIP 2) and kept encrypted there. Android follows the same
//  rules:
//    - Only while it is on for the user (Settings.smart_search_enabled: off
//      by default in release 151, on by default since 152 - the app never
//      assumes either, it shows what the device says; absent = a device
//      before it: neither the switch nor the free-text search, the search
//      exactly as before).
//    - Settings: a "Smart search" switch with a Beta badge after On this
//      day; turning it off asks first (it deletes what the device learned);
//      a device without the model refuses turning it on
//      (smart_search_unavailable) in its own words.
//    - The search: typing works as before (tags and people become chips);
//      while it is on, the panel's first row is "Search photos for “…”",
//      and the Search key takes it unless the words are exactly a tag or a
//      person. It becomes a chip of its own, and Images shows the device's
//      ranking (SearchPhotos.text) within the other chips - no months, no
//      date scrubber, as a tag search. While the device is still describing
//      the photos it held (ListOfFiles.smart_search_reading) a quiet note
//      says so. smart_search_off (turned off on another app) and
//      smart_search_unavailable drop the words with the device's words, or
//      app.photos.search.smart_failed.
//    - Its model (device release 152): downloaded, about 400 MB, only once
//      Smart search is first turned on (Settings.smart_search_model; absent
//      = an older device, which had it: everything as before). Until it is
//      there Settings says so under the switch - the download note while
//      the switch is off, or a progress bar asked about again every 3 s
//      while it is on and Settings shows - and the search offers no row; Images' search field
//      taking the focus asks where it is (at most every 5 s), so the row
//      comes without a visit to Settings. A search told
//      smart_search_downloading drops the words as smart_search_unavailable
//      does, keeps the switch on and asks where the model is.
//    - Text in photos (device release 180, Settings.text_in_photos_enabled;
//      absent = a device before it): while it is on the device answers the
//      words with the photos whose text holds them first, then Smart
//      search's - those photos alone with Smart search off or its model not
//      there yet - so the row is offered while either can answer
//      (TextInPhotos.swift). A refusal says neither can: Text in photos is
//      off there too.
//    - Notes (device release 185, Settings.photo_notes; absent = a device
//      before them): a device with notes always answers the words, by the
//      photos' and videos' notes first, with Smart search and Text in
//      photos both off too - so the row is always offered there
//      (PhotoNotes.swift).
//

import Combine
import SwiftUI

/// Where Smart search's model is, as the device's Settings say
/// (Settings.smart_search_model). Since release 152 the device downloads it,
/// about 400 MB, only once Smart search is first turned on. A device before
/// that says nothing - it had the model, or refuses turning Smart search on
/// - and is `ready`: everything as before.
enum SmartSearchModelState: Equatable {
    /// On the device: Smart search works.
    case ready
    /// Not on the device, and nothing asked for it: turning Smart search on
    /// downloads it.
    case missing
    /// Being downloaded, `percent` 0-100 - or waiting to try again, with
    /// `problem` saying why in the device's words (it tries again by itself).
    case downloading(percent: Int, problem: String?)

    init(_ s: Msg_Settings) {
        guard s.hasSmartSearchModel else {
            self = .ready
            return
        }
        let m = s.smartSearchModel
        if m.ready {
            self = .ready
        } else if m.downloading {
            let problem = m.problem.trimmingCharacters(in: .whitespacesAndNewlines)
            self = .downloading(percent: min(max(Int(m.percent), 0), 100), problem: problem.isEmpty ? nil : problem)
        } else {
            self = .missing
        }
    }

    var isDownloading: Bool {
        if case .downloading = self { return true }
        return false
    }

    /// What Settings' section says under its footer, with the switch `on`
    /// or off: the download note while the model isn't there and the switch
    /// is off (on - by default since release 152 - the device is about to
    /// fetch it, and "Turning it on the first time…" would be wrong: nothing
    /// until it says it is downloading); how far the download is - or the
    /// device's words for why it waits - while it comes; nothing once it is
    /// there. Android's rule.
    func words(on: Bool) -> String? {
        switch self {
        case .ready: return nil
        case .missing: return on ? nil : S.appSettingsSmartSearchDownloadNote
        case .downloading(let percent, let problem): return problem ?? S.appSettingsSmartSearchDownloading(percent: percent)
        }
    }

    /// The progress bar's share (0-1) while downloading; nil: no bar.
    var progress: Double? {
        if case .downloading(let percent, _) = self { return Double(percent) / 100 }
        return nil
    }

    /// What VoiceOver is told as Settings' section changes from `before` to
    /// `now`: when the download starts (or starts again after a problem),
    /// runs into a problem, and is done (as 100%) - never at every percent.
    /// nil: nothing new to say. The section's first view isn't announced.
    /// Android's and the web's announcement().
    static func announcement(before: SmartSearchModelState, now: SmartSearchModelState) -> SmartSearchAnnouncement? {
        if case .downloading(let percent, let problem) = now {
            let was: String?? = {
                if case .downloading(_, let p) = before { return .some(p) }
                return nil
            }()
            if let problem { return was == .some(problem) ? nil : .problem(problem) }
            return was == .some(nil) ? nil : .progress(percent)
        }
        if now == .ready, before.isDownloading { return .progress(100) }
        return nil
    }
}

/// What Settings' Smart search section has VoiceOver say
/// (SmartSearchModelState.announcement).
enum SmartSearchAnnouncement: Equatable {
    /// The download started (again) at this percent, or is done (100).
    case progress(Int)
    /// Why the download waits, in the device's words.
    case problem(String)

    var text: String {
        switch self {
        case .progress(let percent): return S.appSettingsSmartSearchDownloading(percent: percent)
        case .problem(let words): return words
        }
    }
}

/// Whether the signed-in device has Smart search and it is on, from its
/// Settings: asked with every connection's Settings (PlacesSupport) and
/// Settings' load, set at once by the switch and by a search told
/// smart_search_off. nil: not known yet, or a device before it. With it,
/// where its model is (`model`), from the same answers.
@MainActor
final class SmartSearchSupport: ObservableObject {
    static let shared = SmartSearchSupport()

    @Published private(set) var enabled: Bool?
    /// Where the model is: `ready` for a device before release 152, and
    /// after Log Out.
    @Published private(set) var model: SmartSearchModelState = .ready
    /// Text in photos' switch (release 180), from the same answers and set
    /// at once by its own switch in Settings: while it is on the device
    /// answers the words too, by the text it read in the photos. nil: not
    /// known yet, or a device before it.
    @Published private(set) var textInPhotos: Bool?
    /// The device keeps notes (release 185, Settings.photo_notes), from the
    /// same answers: the viewer shows a photo's note and Info edits it
    /// (PhotoNotes.swift), and the device answers the words by the notes
    /// whatever the switches say. No switch: true on every device that has
    /// them. nil: not known yet, or a device before them.
    @Published private(set) var notes: Bool?

    /// The switch is on.
    var isOn: Bool { enabled == true }

    /// The device has notes: the viewer asks for them.
    var hasNotes: Bool { notes == true }

    /// The free-text search is offered: on, with the model there - or Text
    /// in photos on, or on a device with notes.
    var searchable: Bool { Self.searchable(on: enabled, model: model, text: textInPhotos, notes: notes) }

    /// Smart search on with its model there, Text in photos on (`text`), or
    /// a device with notes (`notes`), which always answers the words: any
    /// of them does. Android's searchable().
    static func searchable(on: Bool?, model: SmartSearchModelState, text: Bool? = nil, notes: Bool? = nil) -> Bool {
        (on == true && model == .ready) || text == true || notes == true
    }

    /// `searchable` as it changes, for a view that doesn't observe the rest.
    var searchableChanges: AnyPublisher<Bool, Never> {
        Publishers.CombineLatest4($enabled, $model, $textInPhotos, $notes)
            .map { Self.searchable(on: $0, model: $1, text: $2, notes: $3) }
            .removeDuplicates()
            .eraseToAnyPublisher()
    }

    /// Images' search field asks where the model is at most this often.
    static let focusAskEvery: TimeInterval = 5
    private var focusAsked: Date?

    /// Images' search field took the focus: while Smart search is on and its
    /// model isn't there, the device is asked where it is (at most every
    /// `focusAskEvery`), so the row comes once it is there without a visit to
    /// Settings. The question on its way, or nil when none was asked.
    @discardableResult
    func searchFocused(now: Date = Date()) -> Task<Void, Never>? {
        guard isOn, model != .ready else { return nil }
        if let asked = focusAsked, now.timeIntervalSince(asked) < Self.focusAskEvery { return nil }
        focusAsked = now
        return Task { await self.refresh() }
    }

    /// How often Settings asks where the model is while it downloads.
    static let pollEvery: Duration = .seconds(3)

    /// Settings asks again (every `pollEvery`) while the switch is on and the
    /// model is on its way: not once it is there, nor with the switch off.
    static func polls(on: Bool?, model: SmartSearchModelState) -> Bool {
        on == true && model.isDownloading
    }

    /// Sends the question. Tests answer in the device's place.
    var request: @MainActor (Msg_ReqEnvelope.OneOf_Payload) async throws -> Msg_RespEnvelope = { payload in
        try await OTCConnection.shared.request { $0.payload = payload }
    }

    func deviceSaid(settings s: Msg_Settings) {
        // The model first: the switch coming on with it never offers the
        // row for a moment before the model says it isn't there.
        let m = SmartSearchModelState(s)
        if model != m { model = m }
        set(s.hasSmartSearchEnabled ? s.smartSearchEnabled : nil)
        setTextInPhotos(s.hasTextInPhotosEnabled ? s.textInPhotosEnabled : nil)
        setNotes(s.hasPhotoNotes ? s.photoNotes : nil)
    }

    func set(_ on: Bool?) {
        if enabled != on { enabled = on }
    }

    /// Text in photos' switch: the device's Settings, or Settings' switch
    /// acknowledged.
    func setTextInPhotos(_ on: Bool?) {
        if textInPhotos != on { textInPhotos = on }
    }

    /// Whether the device keeps notes, as its Settings say.
    func setNotes(_ has: Bool?) {
        if notes != has { notes = has }
    }

    /// The device refused a search's words (any of `Refused`): with Text in
    /// photos on it would have answered them by the photos' text, so it is
    /// off there - turned off on another app. A device before it stays as
    /// it was (nil).
    func textRefused() {
        if textInPhotos == true { textInPhotos = false }
    }

    /// Turned on where the model isn't, or a search told
    /// smart_search_downloading: on its way, until the device says more.
    func modelRequested() {
        if !model.isDownloading { model = .downloading(percent: 0, problem: nil) }
    }

    /// Asks the device's Settings again: the switch, and where the model is.
    /// Returns them, or nil when they didn't come.
    @discardableResult
    func refresh() async -> Msg_Settings? {
        guard let resp = try? await request(.reqGetSettings(Msg_GetSettings())),
              case .respSettings(let s) = resp.payload else { return nil }
        deviceSaid(settings: s)
        return s
    }

    /// Log Out: the next device may say otherwise.
    func reset() {
        enabled = nil
        model = .ready
        textInPhotos = nil
        notes = nil
        focusAsked = nil
    }

    static let off = "smart_search_off"
    static let unavailable = "smart_search_unavailable"
    static let downloading = "smart_search_downloading"

    /// Why the device refused the words.
    enum Refused: Equatable {
        /// Turned off (on another app): the switch goes off here too.
        case off
        /// The device can't search by description: the switch stays.
        case unavailable
        /// The model is still on its way (release 152): the switch stays,
        /// and the device is asked where the model is.
        case downloading
    }

    /// A SearchPhotos answer that refuses the text: the device's words (nil
    /// when it gave none), and why. nil for any other answer.
    static func refusal(_ resp: Msg_RespEnvelope?) -> (words: String?, why: Refused)? {
        guard let resp, resp.error else { return nil }
        let why: Refused
        switch resp.errorCode {
        case off: why = .off
        case unavailable: why = .unavailable
        case downloading: why = .downloading
        default: return nil
        }
        return (resp.errorMessage.isEmpty ? nil : resp.errorMessage, why)
    }

    /// The words as searched for: trimmed, nil when nothing is left.
    static func text(_ typed: String) -> String? {
        let t = typed.trimmingCharacters(in: .whitespacesAndNewlines)
        return t.isEmpty ? nil : t
    }
}

/// "Smart search  Beta": the switch's label in Settings.
struct SmartSearchLabel: View {
    var body: some View {
        HStack(spacing: 8) {
            Text(S.appSettingsSmartSearchTitle)
            Text(S.appSettingsSmartSearchBeta)
                .font(.caption2.weight(.semibold))
                .textCase(.uppercase)
                .tracking(0.4)
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                .foregroundStyle(MenuStyle.gold)
                .background(MenuStyle.activeFill, in: Capsule())
        }
        .accessibilityElement(children: .combine)
    }
}

/// Under Smart search's footer in Settings, until its model is on the
/// device: the download note while the switch is off, or a progress bar
/// with how far the download is - or, while it waits to try again, the
/// device's words for why.
/// VoiceOver reads one element with the percentage, taken in when focused;
/// the section announces only the start, a problem and the end
/// (SmartSearchModelState.announcement).
struct SmartSearchModelLine: View {
    let model: SmartSearchModelState
    /// The switch.
    let on: Bool

    var body: some View {
        if case .downloading(let percent, let problem) = model, let progress = model.progress, let words = model.words(on: on) {
            VStack(alignment: .leading, spacing: 6) {
                ProgressView(value: progress)
                    .progressViewStyle(.linear)
                Text(words)
            }
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(words)
            // The device's words carry no number: the percentage follows.
            .accessibilityValue(problem == nil ? "" : S.iosStoragePercent(percent: percent))
            .accessibilityAddTraits(.updatesFrequently)
        } else if let words = model.words(on: on) {
            Text(words)
        }
    }
}
