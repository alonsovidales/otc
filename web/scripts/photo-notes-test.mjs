// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Tests for Notes on the web (release 185, Settings.photo_notes): that the
// top bar's search always offers "Search photos for …" on a device that
// keeps notes (src/components/smartSearch.ts' offersSearchText: it finds
// photos by the words of their notes, whatever Smart search and Text in
// photos are), how that is kept (asked with their switches at sign-in,
// remembered for the next load), and what the viewer sends and reads of a
// note (src/components/photoNote.ts). Loaded through Vite's SSR loader in
// Node, as text-in-photos-test.mjs:
//
//   node web/scripts/photo-notes-test.mjs        (needs web/node_modules)
//
// The rules are the phones' too: change them together.
import { after, before, beforeEach, describe, test } from "node:test";
import assert from "node:assert/strict";
import { dirname, join, resolve } from "node:path";
import { tmpdir } from "node:os";
import { fileURLToPath } from "node:url";

const WEB = resolve(dirname(fileURLToPath(import.meta.url)), "..");

const store = new Map();
globalThis.localStorage = {
  getItem: (k) => (store.has(k) ? store.get(k) : null),
  setItem: (k, v) => store.set(k, String(v)),
  removeItem: (k) => store.delete(k),
};
globalThis.window = {
  localStorage: globalThis.localStorage,
  addEventListener() {},
  setTimeout: (fn, ms) => setTimeout(fn, ms),
  clearTimeout: (t) => clearTimeout(t),
};
Object.defineProperty(globalThis, "navigator", { value: { languages: ["en"], language: "en" }, configurable: true, writable: true });

let server;
let smart, filter, note, ws;
// What the test's device answers each request with.
let answer = () => ({});
const asked = [];
before(async () => {
  const { createServer } = await import(join(WEB, "node_modules/vite/dist/node/index.js"));
  server = await createServer({
    configFile: false,
    root: WEB,
    cacheDir: join(tmpdir(), "otc-photo-notes-test-vite"),
    logLevel: "error",
    appType: "custom",
    server: { middlewareMode: true, hmr: false, ws: false },
  });
  ws = await server.ssrLoadModule("/src/net/useWS.ts");
  ws.useWS.request = async (build) => {
    const env = {};
    build(env);
    asked.push(env.payload?.$case);
    return answer(env);
  };
  smart = await server.ssrLoadModule("/src/components/smartSearch.ts");
  filter = await server.ssrLoadModule("/src/components/photoFilter.ts");
  note = await server.ssrLoadModule("/src/components/photoNote.ts");
});
after(() => server?.close());
beforeEach(() => { asked.length = 0; });

const settings = (photoNotes, textInPhotosEnabled = false, smartSearchEnabled = false) =>
  ({ payload: { $case: "respSettings", respSettings: { smartSearchEnabled, textInPhotosEnabled, photoNotes } } });

describe("the search's words on a device with notes", () => {
  test("offered whatever Smart search and Text in photos are", () => {
    const neither = smart.modelFrom({ ready: false, downloading: false, percent: 0, problem: "" });
    for (const on of [true, false, null]) {
      for (const textOn of [true, false, null]) {
        assert.equal(smart.offersSearchText(on, neither, textOn, true), true, `Smart search ${on}, Text in photos ${textOn}`);
      }
    }
    // A device before notes (false), or not known yet (null): as before.
    assert.equal(smart.offersSearchText(false, smart.cModelReady, false, false), false);
    assert.equal(smart.offersSearchText(false, smart.cModelReady, false, null), false);
    assert.equal(smart.offersSearchText(false, smart.cModelReady, false), false, "three arguments, as the older callers");
    assert.equal(smart.offersSearchText(true, smart.cModelReady, false, false), true);
  });

  test("not known before the device says; then remembered for the next load", async () => {
    assert.equal(smart.getPhotoNotes(), null);
    answer = () => settings(true);
    assert.equal(await smart.refreshSmartSearch(), true);
    assert.equal(smart.getPhotoNotes(), true);
    assert.equal(store.get("otc_photo_notes"), "1");
    // Both switches off: the words stay, the notes answer them.
    filter.searchText("grandma");
    smart.setSmartSearchOn(false);
    smart.setTextInPhotosOn(false);
    assert.equal(filter.getPhotoFilter().text, "grandma");
  });

  test("a device before notes doesn't say: none, and the words go with the switches", async () => {
    answer = () => settings(undefined, true);
    assert.equal(await smart.refreshSmartSearch(), true);
    assert.equal(smart.getPhotoNotes(), false);
    assert.equal(store.get("otc_photo_notes"), "0");
    filter.searchText("receipt");
    assert.equal(filter.getPhotoFilter().text, "receipt");
    smart.setTextInPhotosOn(false);
    assert.equal(filter.getPhotoFilter().text, "");
  });
});

describe("a note as the viewer sends and reads it", () => {
  test("trimmed, its inner lines kept, at most 2000 characters", () => {
    assert.equal(note.sentNote("  Grandma's 80th \n"), "Grandma's 80th");
    assert.equal(note.sentNote("one\n\ntwo"), "one\n\ntwo");
    assert.equal(note.sentNote(" \n\t "), "", "only spaces removes the note");
    assert.equal(Array.from(note.sentNote("ñ".repeat(2050))).length, 2000);
    assert.equal(Array.from(note.sentNote("😀".repeat(2001))).length, 2000, "counted in characters, not UTF-16 units");
  });

  test("saved: the note as the device kept it", () => {
    assert.deepEqual(note.noteSaved({ error: false, errorMessage: "", payload: { $case: "respPhotoNote", respPhotoNote: { note: "kept" } } }), { ok: true, note: "kept" });
    assert.deepEqual(note.noteSaved({ error: false, errorMessage: "", payload: { $case: "respPhotoNote", respPhotoNote: { note: "" } } }), { ok: true, note: "" });
  });

  test("refused, or no such answer (a device before notes): the device's words, if any", () => {
    assert.deepEqual(note.noteSaved({ error: true, errorMessage: "Changes are turned off on this demo.", payload: undefined }), { ok: false, said: "Changes are turned off on this demo." });
    assert.deepEqual(note.noteSaved({ error: true, errorMessage: "", payload: undefined }), { ok: false, said: "" });
    assert.deepEqual(note.noteSaved({ error: false, errorMessage: "", payload: { $case: "respAck", respAck: { ok: true } } }), { ok: false, said: "" });
  });
});
