// SPDX-License-Identifier: AGPL-3.0-or-later

// Notes (release 185): the note a user writes on a photo or video of their
// own library, to remember what it is and to find it by - the search finds
// a photo by the words of its note (SearchPhotos.text). The device keeps
// it with the photo's content, encrypted with the user's key
// (GetPhotoNote, SetPhotoNote), so every copy shows it and no shared link
// or post carries it.
//
// The viewer asks for the note of the item on screen (usePhotoNote) only
// on a device that has notes (Settings.photo_notes, smartSearch.ts) and
// only in the user's own library: it shows under the photo as a caption
// (PhotoNoteCaption), and Info's first block shows it whole and edits it
// (PhotoNoteBlock; both in photoNoteViews.tsx). The phones do the same: change them together.

import { useCallback, useEffect, useRef, useState } from "react";
import { useWS } from "../net/useWS";
import type { ReqEnvelope, RespEnvelope } from "../proto/messages";

/** The most characters of a note the device keeps (cMaxPhotoNote). */
export const cMaxNote = 2000;

/** A note as it is sent: trimmed, at most cMaxNote characters. */
export function sentNote(text: string): string {
  const trimmed = text.trim();
  const chars = Array.from(trimmed);
  return chars.length > cMaxNote ? chars.slice(0, cMaxNote).join("").trim() : trimmed;
}

/** What saving a note came to: the note as the device kept it, or its
 *  words for why not ("" when it gave none, or didn't answer). */
export type NoteSaved = { ok: true; note: string } | { ok: false; said: string };

/** The answer to SetPhotoNote, read. */
export function noteSaved(resp: Pick<RespEnvelope, "error" | "errorMessage" | "payload">): NoteSaved {
  if (!resp.error && resp.payload?.$case === "respPhotoNote") return { ok: true, note: resp.payload.respPhotoNote.note };
  return { ok: false, said: resp.errorMessage ?? "" };
}

/**
 * The note of the photo or video at `path` (null: none is asked - a device
 * before notes, an item that isn't the user's own): "" until the device
 * answers and when it has none; `known` once it has answered - Info
 * offers Add a note only then, so a note not yet seen is never written
 * over. Each path is asked once while the viewer
 * is open; an answer for an item the viewer has left is only kept for
 * coming back to it.
 */
export function usePhotoNote(path: string | null): { note: string; known: boolean; save: (text: string) => Promise<NoteSaved> } {
  const known = useRef(new Map<string, string>());
  const [, setTick] = useState(0);
  useEffect(() => {
    if (path == null || known.current.has(path)) return;
    let live = true;
    void (async () => {
      try {
        const resp: RespEnvelope = await useWS.request((e: Partial<ReqEnvelope>) => {
          e.payload = { $case: "reqGetPhotoNote", reqGetPhotoNote: { path } };
        });
        if (resp.error || resp.payload?.$case !== "respPhotoNote") return;
        // Not over a note saved while the question was on its way.
        if (!known.current.has(path)) known.current.set(path, resp.payload.respPhotoNote.note);
        if (live) setTick((n) => n + 1);
      } catch {
        // No answer: no note shown; asked again the next time it is opened.
      }
    })();
    return () => { live = false; };
  }, [path]);
  const save = useCallback(async (text: string): Promise<NoteSaved> => {
    if (path == null) return { ok: false, said: "" };
    try {
      const resp: RespEnvelope = await useWS.request((e: Partial<ReqEnvelope>) => {
        e.payload = { $case: "reqSetPhotoNote", reqSetPhotoNote: { path, note: sentNote(text) } };
      });
      const done = noteSaved(resp);
      if (done.ok) {
        known.current.set(path, done.note);
        setTick((n) => n + 1);
      }
      return done;
    } catch {
      return { ok: false, said: "" };
    }
  }, [path]);
  return { note: path == null ? "" : known.current.get(path) ?? "", known: path != null && known.current.has(path), save };
}
