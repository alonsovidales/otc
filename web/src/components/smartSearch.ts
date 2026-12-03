// SPDX-License-Identifier: AGPL-3.0-or-later

// Smart search (beta): finding photos by describing them ("kids in the
// snow", "un perro en la playa"), on the device's own model. On by default
// since release 152 (off by default in 151), each user turning it off or on
// again in Settings (Settings.smart_search_enabled: while it is on the
// device describes each photo and keeps that encrypted; turning it off
// deletes it). A device before it doesn't say, and then there is neither
// the switch nor the free-text search (SearchPhotos.text: an older device
// would ignore it and answer the whole library).
//
// The model (about 400 MB) is on the device only once it was asked for:
// from release 152 the device downloads it when Smart search is first
// turned on (Settings.smart_search_model; a device before that doesn't
// say, and had it or refuses: taken as ready). Until it is ready the search
// doesn't offer the description, and Settings shows the download. (How far
// the device is in describing the photos is Settings' Background work,
// from Status.background_tasks.)
//
// The device is asked once per sign-in (watchSmartSearch, from App);
// Settings' switch and a search told "smart_search_off" (turned off on
// another app) set it at once. Until the device has answered, the answer
// this browser had last time stands in (otc_smart_search), as places.ts
// does. While it isn't on, the search has no free text (photoFilter.ts) -
// unless Text in photos answers it (below). While it is on and the model
// is downloading, Settings asks the device again every 3 s
// (followSmartSearch); elsewhere the state is what the last answer said
// (sign-in, Settings, a refused search), and the search field asks once as
// it gets the focus while the model isn't there (smartSearchFocused, at
// most every 5 s), as on the phones.
//
// Text in photos (release 180, Settings.text_in_photos_enabled) is kept
// here too, its switch asked with Smart search's, remembered for the next
// load (otc_text_in_photos) and set by Settings' switch as Smart search's
// is: while it is on the device reads the text in the photos, and
// SearchPhotos.text answers the photos whose text holds the words first,
// then Smart search's - or those alone while Smart search is off or its
// model isn't there. So the search offers the free text while either can
// answer it (offersSearchText), and the free text goes once neither can. A
// device before it doesn't say: the search is Smart search's alone, as
// before.
//
// Notes (release 185, Settings.photo_notes) are kept here as well: a device
// that has them finds photos by the words of their notes, so it always
// answers the free text - with the notes' matches first, alone while
// neither of the others can - and the search always offers it there
// (remembered as otc_photo_notes). The viewer shows and edits a photo's
// note only on such a device (photoNote.ts).

import { useSyncExternalStore } from "react";
import { useWS } from "../net/useWS";
import type { RespEnvelope, Settings, SmartSearchModel } from "../proto/messages";
import { clearText } from "./photoFilter";

const cKey = "otc_smart_search";
const cTextKey = "otc_text_in_photos";
const cNotesKey = "otc_photo_notes";

function remembered(key: string): boolean | null {
  try {
    const v = localStorage.getItem(key);
    return v === "1" ? true : v === "0" ? false : null;
  } catch {
    return null;
  }
}

function remember(key: string, v: boolean) {
  try { localStorage.setItem(key, v ? "1" : "0"); } catch { /* private mode */ }
}

// ---- the model's state, and what follows from it (pure) ----------------------

/** Where Smart search's model is, as the device last said. */
export type SmartModel = { ready: boolean; downloading: boolean; percent: number; problem: string };

/** A device that doesn't say (before release 152), or not asked yet. */
export const cModelReady: SmartModel = Object.freeze({ ready: true, downloading: false, percent: 100, problem: "" });

/** The device's Settings.smart_search_model; absent = ready. */
export function modelFrom(m: SmartSearchModel | undefined): SmartModel {
  if (!m) return cModelReady;
  const percent = Number.isFinite(m.percent) ? Math.max(0, Math.min(100, Math.round(m.percent))) : 0;
  return { ready: m.ready, downloading: !m.ready && m.downloading, percent, problem: m.ready ? "" : (m.problem ?? "").trim() };
}

const sameModel = (a: SmartModel, b: SmartModel) =>
  a.ready === b.ready && a.downloading === b.downloading && a.percent === b.percent && a.problem === b.problem;

/** Whether Smart search can answer "Search photos for …": on, with the
 *  model there. */
export const offersSmartSearch = (isOn: boolean | null, m: SmartModel) => isOn === true && m.ready;

/** Whether the search offers "Search photos for …" (and Enter takes it):
 *  Smart search can answer it, or Text in photos is on (release 180: the
 *  device answers the photos whose text holds the words, alone while Smart
 *  search can't). textOn null (not known yet) or false (off, or a device
 *  before it): as Smart search alone. A device with notes (notesOn true,
 *  release 185) always answers it, by the photos' notes. */
export const offersSearchText = (isOn: boolean | null, m: SmartModel, textOn: boolean | null, notesOn: boolean | null = null) =>
  offersSmartSearch(isOn, m) || textOn === true || notesOn === true;

/** What Settings' section says under its hint:
 *  - ready: nothing (the model is there, or the device doesn't say);
 *  - note: off, without the model - turning it on downloads it (Smart
 *    search is on by default since release 152, so this is only said
 *    while it is off);
 *  - idle: on, the model neither there nor on its way yet - nothing;
 *  - downloading: its percent, or the device's words while a try failed
 *    (it tries again by itself). */
export type ModelView =
  | { kind: "ready" }
  | { kind: "note" }
  | { kind: "idle" }
  | { kind: "downloading"; percent: number; problem: string };

export function modelView(isOn: boolean | null, m: SmartModel): ModelView {
  if (m.ready) return { kind: "ready" };
  if (m.downloading) return { kind: "downloading", percent: m.percent, problem: m.problem };
  return isOn === true ? { kind: "idle" } : { kind: "note" };
}

/** What a screen reader is told as the section changes - only when the
 *  download starts (or starts again after a problem), runs into a problem
 *  and is done (as 100%), never at every percent; null: nothing new to
 *  say. `before` is null for the first view, which isn't announced. */
export type Announcement = { kind: "progress"; percent: number } | { kind: "problem"; text: string };

export function announcement(before: ModelView | null, now: ModelView): Announcement | null {
  if (!before) return null;
  if (now.kind === "downloading") {
    if (now.problem) return before.kind === "downloading" && before.problem === now.problem ? null : { kind: "problem", text: now.problem };
    return before.kind === "downloading" && !before.problem ? null : { kind: "progress", percent: now.percent };
  }
  if (now.kind === "ready" && before.kind === "downloading") return { kind: "progress", percent: 100 };
  return null;
}

// ---- the store ------------------------------------------------------------------

let on: boolean | null = remembered(cKey);
let textOn: boolean | null = remembered(cTextKey);
let notes: boolean | null = remembered(cNotesKey);
let model: SmartModel = cModelReady;
const listeners = new Set<() => void>();
const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => { listeners.delete(l); };
};
const changed = () => {
  listeners.forEach((l) => l());
  follow();
};
/** true while on; false while off or on a device before it; null: not
 *  known yet. */
export const getSmartSearchOn = () => on;
export const useSmartSearchOn = () => useSyncExternalStore(subscribe, getSmartSearchOn);
/** Text in photos' switch, likewise: true while on; false while off or on
 *  a device before it; null: not known yet. */
export const getTextInPhotosOn = () => textOn;
export const useTextInPhotosOn = () => useSyncExternalStore(subscribe, getTextInPhotosOn);
export const getSmartSearchModel = () => model;
export const useSmartSearchModel = () => useSyncExternalStore(subscribe, getSmartSearchModel);
/** Whether the search offers the free text now (offersSearchText). */
export const useSearchTextOffered = () =>
  useSyncExternalStore(subscribe, () => offersSearchText(on, model, textOn, notes));
/** Whether the device keeps notes for photos (Settings.photo_notes): true
 *  on one that does; false on a device before them; null: not known yet. */
export const getPhotoNotes = () => notes;
export const usePhotoNotes = () => useSyncExternalStore(subscribe, getPhotoNotes);

// What the device said, or a change the app made: the parts given, each
// switch remembered for the next load, all at once (no moment with only
// one of them). Once neither Smart search nor Text in photos can answer
// the free text, it goes - not while the other one still does.
function apply(next: { on?: boolean; textOn?: boolean; notes?: boolean; model?: SmartModel }) {
  let moved = false;
  if (next.on !== undefined) {
    remember(cKey, next.on);
    if (next.on !== on) { on = next.on; moved = true; }
  }
  if (next.textOn !== undefined) {
    remember(cTextKey, next.textOn);
    if (next.textOn !== textOn) { textOn = next.textOn; moved = true; }
  }
  if (next.notes !== undefined) {
    remember(cNotesKey, next.notes);
    if (next.notes !== notes) { notes = next.notes; moved = true; }
  }
  if (next.model && !sameModel(next.model, model)) { model = next.model; moved = true; }
  if (!offersSearchText(on, model, textOn, notes)) clearText();
  if (moved) changed();
}

// Bumped by every change made here (a switch the device acknowledged, a
// search it refused): a Settings answer to a question asked before it is
// older than what the app knows, and is dropped.
let changes = 0;

/** A change the device acknowledged (Settings' switch), or a search it
 *  told "smart_search_off". Off: the free text goes, unless Text in photos
 *  answers it. */
export function setSmartSearchOn(next: boolean) {
  changes++;
  apply({ on: next });
}

/** Text in photos' switch as the device acknowledged it (Settings), or off
 *  for a search whose text it refused (which it answers while Text in
 *  photos is on). Off: the free text goes, unless Smart search answers
 *  it. */
export function setTextInPhotosOn(next: boolean) {
  changes++;
  apply({ textOn: next });
}

/** A Settings answer's switches and model (absent: a device before them). */
export function applySmartSearchSettings(s: Settings) {
  apply({ on: s.smartSearchEnabled === true, textOn: s.textInPhotosEnabled === true, notes: s.photoNotes === true, model: modelFrom(s.smartSearchModel) });
}

// A sign-in's answers only: one that comes after a sign-out or another
// sign-in is dropped.
let generation = 0;
// The question on its way, and the changes made before it was asked.
let asking: { answer: Promise<boolean>; changes: number } | null = null;

/** Asks the device's Settings once and applies Smart search's parts; a
 *  caller while a question is on its way shares its answer, unless the
 *  app changed something since it was asked. true once applied. */
export function refreshSmartSearch(): Promise<boolean> {
  if (asking && asking.changes === changes) return asking.answer;
  const gen = generation;
  const seen = changes;
  const answer = (async () => {
    try {
      const resp: RespEnvelope = await useWS.request((e) => {
        e.payload = { $case: "reqGetSettings", reqGetSettings: {} };
      });
      if (gen !== generation || seen !== changes || resp.payload?.$case !== "respSettings") return false;
      applySmartSearchSettings(resp.payload.respSettings);
      return true;
    } catch {
      return false;
    }
  })();
  const mine = { answer, changes: seen };
  asking = mine;
  void answer.finally(() => {
    if (asking === mine) asking = null;
    follow();
  });
  return answer;
}

// ---- following a download ----------------------------------------------------

export const cFollowMs = 3000;
let followers = 0;
let followTimer: ReturnType<typeof setTimeout> | undefined;

// While Settings shows the download (on, downloading), the next question
// is on its way, 3 s after the last answer.
function follow() {
  const want = followers > 0 && on === true && model.downloading;
  if (!want && followTimer !== undefined) {
    clearTimeout(followTimer);
    followTimer = undefined;
  }
  if (!want || followTimer !== undefined || asking) return;
  followTimer = setTimeout(() => {
    followTimer = undefined;
    void refreshSmartSearch();
  }, cFollowMs);
}

/** Settings shows the download: the device is asked every 3 s while Smart
 *  search is on and the model downloading - until it is ready, it is
 *  turned off or this stops (Settings left). Returns the stop. */
export function followSmartSearch(): () => void {
  followers++;
  follow();
  let stopped = false;
  return () => {
    if (stopped) return;
    stopped = true;
    followers--;
    follow();
  };
}

// ---- the search field --------------------------------------------------------------

export const cFocusAskMs = 5000;
let focusAskedAt = Number.NEGATIVE_INFINITY;

/** The top search field got the focus: while Smart search is on and its
 *  model isn't there, where it is is asked once (at most every 5 s), so
 *  the search offers descriptions once it is - whether or not Settings
 *  was watching. true when it asked. */
export function smartSearchFocused(now = Date.now()): boolean {
  if (on !== true || model.ready || now - focusAskedAt < cFocusAskMs) return false;
  focusAskedAt = now;
  void refreshSmartSearch();
  return true;
}

// ---- at sign-in ---------------------------------------------------------------

const cRetryFirstMs = 1000;
const cRetryMaxMs = 30_000;

/** Asks the device while signed in whether Smart search (and Text in
 *  photos) is on: at once, then again after a failure (1 s doubling to
 *  30 s) until it answers. Returns the stop. */
export function watchSmartSearch(): () => void {
  const gen = ++generation;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let fails = 0;
  const ask = async () => {
    const done = await refreshSmartSearch();
    if (done || gen !== generation) return;
    timer = setTimeout(() => void ask(), Math.min(cRetryFirstMs * 2 ** fails++, cRetryMaxMs));
  };
  void ask();
  return () => {
    clearTimeout(timer);
    if (gen !== generation) return;
    generation++;
    // Another sign-in may be another user's library, with its own switch.
    clearText();
  };
}
