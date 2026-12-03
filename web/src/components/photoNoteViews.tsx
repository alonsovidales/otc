// SPDX-License-Identifier: AGPL-3.0-or-later

// A photo's note in the viewer (photoNote.ts): its caption over the photo,
// and Info's Note block.

import { useEffect, useId, useRef, useState } from "react";
import { useT } from "../i18n";
import { refuseOnDemo } from "../net/demo";
import { cMaxNote, type NoteSaved } from "./photoNote";

/** The note under the photo (over a video's top, clear of its controls):
 *  two lines of it; pressing it opens Info, which shows it whole. */
export function PhotoNoteCaption({ note, video, onOpen }: { note: string; video: boolean; onOpen: () => void }) {
  if (!note) return null;
  return (
    <button type="button" className={"pg-note-caption" + (video ? " top" : "")} dir="auto"
      onClick={(e) => { e.stopPropagation(); onOpen(); }}>
      <span className="pg-note-caption-text">{note}</span>
    </button>
  );
}

/** Info's Note block, its first: the note with Edit, or Add a note; either
 *  opens a text field with Save and Cancel. Saving it empty removes the
 *  note. What was typed stays when the device didn't save it. Keyed by the
 *  item, so a draft never follows the viewer to another photo. */
export function PhotoNoteBlock({ note, save }: { note: string; save: (text: string) => Promise<NoteSaved> }) {
  const t = useT();
  const titleId = useId();
  const hintId = useId();
  const [draft, setDraft] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState<string | null>(null);
  const live = useRef(true);
  useEffect(() => () => { live.current = false; }, []);
  const open = () => {
    if (refuseOnDemo()) return;
    setFailed(null);
    setDraft(note);
  };
  const submit = async () => {
    if (draft == null || saving) return;
    setSaving(true);
    setFailed(null);
    const done = await save(draft);
    if (!live.current) return;
    setSaving(false);
    if (done.ok) setDraft(null);
    else setFailed(done.said || t("web.images.viewer.note_failed"));
  };
  if (draft != null) {
    return (
      <section className="pg-info-note-block" aria-labelledby={titleId}>
        <h3 id={titleId} className="pg-info-label pg-info-text-title">{t("web.images.viewer.note_title")}</h3>
        <textarea
          className="pg-info-note-field"
          dir="auto"
          autoFocus
          rows={4}
          maxLength={cMaxNote}
          value={draft}
          placeholder={t("web.images.viewer.note_placeholder")}
          aria-label={t("web.images.viewer.note_placeholder")}
          aria-describedby={hintId}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            // Escape leaves the field, not the viewer (whose own keys
            // already keep out of a text box).
            if (e.key === "Escape") {
              e.stopPropagation();
              if (!saving) { setDraft(null); setFailed(null); }
            }
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) void submit();
          }}
        />
        <p id={hintId} className="pg-info-note-hint">{t("web.images.viewer.note_hint")}</p>
        {failed && <p className="pg-info-note-failed" role="alert">{failed}</p>}
        <div className="pg-info-note-actions">
          <button type="button" className="pg-btn outline small" disabled={saving} onClick={() => { setDraft(null); setFailed(null); }}>{t("common.cancel")}</button>
          <button type="button" className="pg-btn small" disabled={saving} onClick={() => void submit()}>{t("common.save")}</button>
        </div>
      </section>
    );
  }
  if (!note) {
    return (
      <section className="pg-info-note-block">
        <button type="button" className="pg-btn outline small pg-info-note-add" onClick={open}>{t("web.images.viewer.note_add")}</button>
      </section>
    );
  }
  return (
    <section className="pg-info-note-block" aria-labelledby={titleId}>
      <div className="pg-info-text-head">
        <h3 id={titleId} className="pg-info-label pg-info-text-title">{t("web.images.viewer.note_title")}</h3>
        <button type="button" className="pg-btn outline small pg-info-text-copy" aria-describedby={titleId} onClick={open}>{t("web.images.viewer.note_edit")}</button>
      </div>
      <p className="pg-info-text-body" dir="auto">{note}</p>
    </section>
  );
}
