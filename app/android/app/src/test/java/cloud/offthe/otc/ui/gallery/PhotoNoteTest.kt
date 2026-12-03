// SPDX-License-Identifier: AGPL-3.0-or-later
package cloud.offthe.otc.ui.gallery

import cloud.offthe.otc.data.SmartSearchModelState
import cloud.offthe.otc.data.SmartSearchSupport
import cloud.offthe.otc.i18n.S
import cloud.offthe.otc.i18n.UiText
import cloud.offthe.otc.i18n.appPhotosViewerNoteFailed
import cloud.offthe.otc.proto.File
import cloud.offthe.otc.proto.ListOfFiles
import cloud.offthe.otc.proto.PhotoNote
import cloud.offthe.otc.proto.ReqEnvelope
import cloud.offthe.otc.proto.RespEnvelope
import cloud.offthe.otc.proto.RespPhotoDateBuckets
import cloud.offthe.otc.proto.Settings
import cloud.offthe.otc.ui.common.LoadProblem
import cloud.offthe.otc.ui.common.TestThumbStore
import cloud.offthe.otc.ui.common.hx
import com.google.protobuf.Timestamp
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.IOException
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.Executors

// Notes (device release 185): the search's text always offered on a device
// with notes, the note asked for as a photo shows (once, a late answer
// dropped, none on a device before notes), what Info's block shows, and
// its Save - the device's answer shown, a refusal in its own words, what
// was typed kept. iOS's PhotoNoteTests has the same rules.
class PhotoNoteTest {
    private val executor = Executors.newSingleThreadExecutor()
    private val dispatcher = executor.asCoroutineDispatcher()
    private val scope = CoroutineScope(SupervisorJob() + dispatcher)
    @get:Rule val tmp = TemporaryFolder()
    private val thumbs by lazy { TestThumbStore(tmp.newFolder()) }

    @After fun tearDown() {
        scope.cancel()
        executor.shutdownNow()
        SmartSearchSupport.reset()
    }

    private fun file(path: String, at: String): File {
        val t = java.time.Instant.parse(at)
        return File.newBuilder().setPath(path).setHash(hx(path)).setMime("image/jpeg").setCreated(Timestamp.newBuilder().setSeconds(t.epochSecond)).build()
    }
    private val members = listOf(file("a", "2026-10-03T10:00:00Z"), file("b", "2026-10-02T10:00:00Z"))

    // The device's notes by path; GetPhotoNote answers once its path's gate
    // opens ([failing] paths get no answer), SetPhotoNote keeps the note
    // trimmed - or answers [refusal], or nothing ([setFails]) - once
    // [setGate] opens.
    private val notes = ConcurrentHashMap<String, String>()
    private val gates = ConcurrentHashMap<String, CompletableDeferred<Unit>>()
    private val failing = ConcurrentHashMap.newKeySet<String>()
    private val gets = CopyOnWriteArrayList<String>()
    private val sets = CopyOnWriteArrayList<Pair<String, String>>()
    @Volatile private var setGate: CompletableDeferred<Unit>? = null
    @Volatile private var refusal: String? = null
    @Volatile private var setFails = false

    private val send: GalleryRequest = { _, _, build ->
        val req = ReqEnvelope.newBuilder().also(build).build()
        when (req.payloadCase) {
            ReqEnvelope.PayloadCase.REQ_PHOTO_DATE_BUCKETS -> RespEnvelope.newBuilder().setRespPhotoDateBuckets(RespPhotoDateBuckets.getDefaultInstance()).build()
            ReqEnvelope.PayloadCase.REQ_GET_THUMBNAILS -> RespEnvelope.newBuilder().setRespListOfFiles(ListOfFiles.getDefaultInstance()).build()
            ReqEnvelope.PayloadCase.REQ_SEARCH_PHOTOS -> RespEnvelope.newBuilder().setRespListOfFiles(ListOfFiles.newBuilder().addAllFiles(members)).build()
            ReqEnvelope.PayloadCase.REQ_GET_PHOTO_NOTE -> {
                val path = req.reqGetPhotoNote.path
                gets += path
                gates[path]?.await()
                if (path in failing) throw IOException("no answer")
                RespEnvelope.newBuilder().setRespPhotoNote(PhotoNote.newBuilder().setNote(notes[path].orEmpty())).build()
            }
            ReqEnvelope.PayloadCase.REQ_SET_PHOTO_NOTE -> {
                val set = req.reqSetPhotoNote
                sets += set.path to set.note
                setGate?.await()
                if (setFails) throw IOException("no answer")
                val words = refusal
                if (words != null) RespEnvelope.newBuilder().setError(true).setErrorCode("demo").setErrorMessage(words).build()
                else {
                    val kept = set.note.trim()
                    notes[set.path] = kept
                    RespEnvelope.newBuilder().setRespPhotoNote(PhotoNote.newBuilder().setNote(kept)).build()
                }
            }
            else -> throw IOException("not answered")
        }
    }

    private fun vm(notesOn: Boolean = true) = PhotoGalleryViewModel(
        "test", send = send, pause = {}, online = { true }, problemOf = { _, _ -> LoadProblem.FAILED },
        thumbs = thumbs, fullPhotos = thumbs, scope = scope, signIns = { 1 }, notesOn = { notesOn },
    )

    private fun <T> on(block: suspend () -> T): T = runBlocking(dispatcher) { block() }

    private fun await(what: String, cond: () -> Boolean) {
        val until = System.nanoTime() + 5_000_000_000L
        while (!cond()) {
            if (System.nanoTime() > until) throw AssertionError("timed out waiting for $what")
            Thread.sleep(2)
        }
    }

    /** Everything launched so far has run as far as it can. */
    private fun settle() {
        Thread.sleep(100)
        on { }
    }

    private fun library(notesOn: Boolean = true): PhotoGalleryViewModel {
        val vm = vm(notesOn)
        on { vm.resetAndLoadFirstPage() }
        await("the photos") { vm.state.value.items.map { it.path } == listOf("a", "b") && !vm.state.value.loading }
        return vm
    }

    // ---- The search's text ----

    @Test fun aDeviceWithNotesAlwaysOffersTheSearchText() {
        // Notes alone: Smart search off, or its model missing, and Text in photos off.
        assertTrue(SmartSearchSupport.searchable(false, SmartSearchModelState.Ready, false, true))
        assertTrue(SmartSearchSupport.searchable(null, SmartSearchModelState.Missing, null, true))
        assertTrue(SmartSearchSupport.searchable(true, SmartSearchModelState.Downloading(5), false, true))
        // A device before notes (false) or one that hasn't said (null): as before.
        assertFalse(SmartSearchSupport.searchable(false, SmartSearchModelState.Ready, false, false))
        assertFalse(SmartSearchSupport.searchable(false, SmartSearchModelState.Ready, false, null))
        assertTrue(SmartSearchSupport.searchable(true, SmartSearchModelState.Ready, false, false))
        assertTrue(SmartSearchSupport.searchable(false, SmartSearchModelState.Ready, true, false))
    }

    @Test fun settingsSayWhetherTheDeviceHasNotes() {
        assertFalse(SmartSearchSupport.notesVerdict(Settings.getDefaultInstance()))
        assertTrue(SmartSearchSupport.notesVerdict(Settings.newBuilder().setPhotoNotes(true).build()))
        assertFalse(SmartSearchSupport.notesVerdict(Settings.newBuilder().setPhotoNotes(false).build()))

        assertNull(SmartSearchSupport.photoNotes.value)
        SmartSearchSupport.deviceSaid(Settings.newBuilder().setSmartSearchEnabled(false).setTextInPhotosEnabled(false).setPhotoNotes(true).build())
        assertEquals(true, SmartSearchSupport.photoNotes.value)
        assertTrue(SmartSearchSupport.searchable)
        assertTrue(runBlocking { SmartSearchSupport.searchableFlow.first() })
        // A refusal of a text takes Text in photos off, never the notes.
        SmartSearchSupport.textRefused()
        assertTrue(SmartSearchSupport.searchable)
        // An older device signed in to next: no notes, no text.
        SmartSearchSupport.deviceSaid(Settings.newBuilder().setSmartSearchEnabled(false).build())
        assertEquals(false, SmartSearchSupport.photoNotes.value)
        assertFalse(SmartSearchSupport.searchable)
        assertFalse(runBlocking { SmartSearchSupport.searchableFlow.first() })
        // Log Out: the next device says for itself.
        SmartSearchSupport.setPhotoNotes(true)
        SmartSearchSupport.reset()
        assertNull(SmartSearchSupport.photoNotes.value)
        assertFalse(SmartSearchSupport.searchable)
    }

    // ---- The pure rules ----

    @Test fun theLimitCountsCharactersAsTheDeviceDoes() {
        assertEquals("", photoNoteLimited(""))
        assertEquals("Grandma's 80th\nin Cadaqués", photoNoteLimited("Grandma's 80th\nin Cadaqués"))
        val full = "x".repeat(PHOTO_NOTE_MAX)
        assertEquals(full, photoNoteLimited(full))
        assertEquals(full, photoNoteLimited(full + "y"))
        // An emoji is one character, two chars: 2000 of them stay whole, and the cut never splits one.
        val emoji = "😀"
        val faces = emoji.repeat(PHOTO_NOTE_MAX)
        assertEquals(faces, photoNoteLimited(faces))
        assertEquals(faces, photoNoteLimited(faces + emoji))
        val cut = photoNoteLimited("x".repeat(PHOTO_NOTE_MAX - 1) + emoji + emoji)
        assertEquals("x".repeat(PHOTO_NOTE_MAX - 1) + emoji, cut)
        assertEquals(PHOTO_NOTE_MAX, cut.codePointCount(0, cut.length))
    }

    @Test fun whatInfosBlockShows() {
        // A device without notes, or one that hasn't said: nothing, whatever is known.
        assertNull(photoNoteBlock(false, "a note", editing = false))
        assertNull(photoNoteBlock(null, "a note", editing = true))
        // The note not known yet: nothing to show, and nothing to write over.
        assertNull(photoNoteBlock(true, null, editing = false))
        assertNull(photoNoteBlock(true, null, editing = true))
        assertEquals(NoteBlock.Add, photoNoteBlock(true, "", editing = false))
        assertEquals(NoteBlock.Shown("line one\nline two"), photoNoteBlock(true, "line one\nline two", editing = false))
        assertEquals(NoteBlock.Editing(""), photoNoteBlock(true, "", editing = true))
        assertEquals(NoteBlock.Editing("a note"), photoNoteBlock(true, "a note", editing = true))
    }

    @Test fun theCaptionShowsOnlyANoteOnADeviceWithNotes() {
        assertEquals("a note", photoNoteCaption(true, "a note"))
        assertNull(photoNoteCaption(true, ""))
        assertNull(photoNoteCaption(true, null))
        assertNull(photoNoteCaption(false, "a note"))
        assertNull(photoNoteCaption(null, "a note"))
    }

    @Test fun aRefusalSaysTheDevicesWordsElseOurs() {
        assertNull(photoNoteRefusal(RespEnvelope.newBuilder().setRespPhotoNote(PhotoNote.newBuilder().setNote("kept")).build()))
        // Removed: an empty note back is an answer too.
        assertNull(photoNoteRefusal(RespEnvelope.newBuilder().setRespPhotoNote(PhotoNote.getDefaultInstance()).build()))
        assertEquals(UiText.Raw("The demo keeps nothing."), photoNoteRefusal(RespEnvelope.newBuilder().setError(true).setErrorCode("demo").setErrorMessage("The demo keeps nothing.").build()))
        assertEquals(S.appPhotosViewerNoteFailed(), photoNoteRefusal(RespEnvelope.newBuilder().setError(true).build()))
        assertEquals(S.appPhotosViewerNoteFailed(), photoNoteRefusal(null))
        assertEquals(S.appPhotosViewerNoteFailed(), photoNoteRefusal(RespEnvelope.getDefaultInstance()))
    }

    // ---- The viewer ----

    @Test fun thePhotoShownIsAskedForItsNoteOnce() {
        notes["a"] = "Grandma's 80th"
        val vm = library()
        on { vm.open(0) }
        await("a's note") { vm.state.value.notes["a"] == "Grandma's 80th" }
        // b has none: known, and empty.
        on { vm.open(1) }
        await("b's note") { vm.state.value.notes["b"] == "" }
        // Back to a: its note is there, nothing asked again - nor by Info.
        on { vm.open(0) }
        assertEquals("Grandma's 80th", vm.state.value.notes["a"])
        on { vm.openInfo() }
        settle()
        assertEquals(listOf("a", "b"), gets.toList())
        // The viewer closed: forgotten, and asked for again at the next opening.
        on { vm.closeModal() }
        assertTrue(vm.state.value.notes.isEmpty())
        on { vm.open(0) }
        await("a's note again") { vm.state.value.notes["a"] == "Grandma's 80th" }
        assertEquals(listOf("a", "b", "a"), gets.toList())
    }

    @Test fun aDeviceWithoutNotesIsAskedNothing() {
        notes["a"] = "never seen"
        val vm = library(notesOn = false)
        on { vm.open(0); vm.openInfo() }
        on { vm.editNote() }
        assertNull(vm.state.value.noteEdit)
        assertNull(on { vm.saveNote("x") })
        settle()
        assertTrue(gets.isEmpty())
        assertTrue(sets.isEmpty())
        assertTrue(vm.state.value.notes.isEmpty())
    }

    @Test fun anAnswerAfterTheViewerMovedIsDropped() {
        notes["a"] = "a's note"
        val aGate = CompletableDeferred<Unit>().also { gates["a"] = it }
        val vm = library()
        on { vm.open(0) }
        await("a asked") { gets.toList() == listOf("a") }
        on { vm.open(1) }
        await("b's note") { vm.state.value.notes["b"] == "" }
        aGate.complete(Unit)
        settle()
        assertNull(vm.state.value.notes["a"])
        // Back on a: asked again, and shown.
        on { vm.open(0) }
        await("a's note") { vm.state.value.notes["a"] == "a's note" }
        assertEquals(listOf("a", "b", "a"), gets.toList())
    }

    @Test fun anAnswerAfterTheViewerClosedIsDropped() {
        notes["a"] = "a's note"
        val aGate = CompletableDeferred<Unit>().also { gates["a"] = it }
        val vm = library()
        on { vm.open(0) }
        await("a asked") { gets.size == 1 }
        // Closed and opened on a again while the first ask waits: the second one's answer counts.
        on { vm.closeModal(); vm.open(0) }
        await("a asked again") { gets.size == 2 }
        aGate.complete(Unit)
        await("a's note") { vm.state.value.notes["a"] == "a's note" }
        on { vm.closeModal() }
        settle()
        assertTrue(vm.state.value.notes.isEmpty())
    }

    @Test fun noAnswerShowsNoNoteAndInfoAsksAgain() {
        notes["a"] = "a's note"
        failing += "a"
        val vm = library()
        on { vm.open(0) }
        await("a asked") { gets.size == 1 }
        settle()
        assertNull(vm.state.value.notes["a"])
        // Not known: nothing to write over.
        on { vm.openInfo(); vm.editNote() }
        assertNull(vm.state.value.noteEdit)
        failing -= "a"
        on { vm.closeInfo(); vm.openInfo() }
        await("a's note") { vm.state.value.notes["a"] == "a's note" }
        on { vm.editNote() }
        assertEquals("a", vm.state.value.noteEdit?.path)
    }

    // ---- Info's Save ----

    @Test fun savingShowsTheNoteTheDeviceKept() {
        val vm = library()
        on { vm.open(0) }
        await("a's note") { vm.state.value.notes["a"] == "" }
        // The field opens only inside Info.
        on { vm.editNote() }
        assertNull(vm.state.value.noteEdit)
        on { vm.openInfo(); vm.editNote() }
        assertEquals("a", vm.state.value.noteEdit?.path)
        val gate = CompletableDeferred<Unit>().also { setGate = it }
        val save = on { vm.saveNote("  Grandma's 80th\nin Cadaqués  ") }
        assertTrue(vm.state.value.noteEdit?.saving == true)
        // Save waits: a second one meanwhile sends nothing.
        assertNull(on { vm.saveNote("again") })
        gate.complete(Unit)
        on { save?.join() }
        assertEquals(listOf("a" to "  Grandma's 80th\nin Cadaqués  "), sets.toList())
        // As the device kept it (trimmed), for that photo alone, and the field closed.
        assertEquals("Grandma's 80th\nin Cadaqués", vm.state.value.notes["a"])
        assertNull(vm.state.value.notes["b"])
        assertNull(vm.state.value.noteEdit)
        assertEquals(NoteBlock.Shown("Grandma's 80th\nin Cadaqués"), photoNoteBlock(true, vm.state.value.notes["a"], editing = false))
    }

    @Test fun savingItEmptyRemovesTheNote() {
        notes["a"] = "a's note"
        val vm = library()
        on { vm.open(0) }
        await("a's note") { vm.state.value.notes["a"] == "a's note" }
        on { vm.openInfo(); vm.editNote() }
        on { vm.saveNote("")?.join() }
        assertEquals(listOf("a" to ""), sets.toList())
        assertEquals("", vm.state.value.notes["a"])
        assertNull(vm.state.value.noteEdit)
        assertEquals(NoteBlock.Add, photoNoteBlock(true, vm.state.value.notes["a"], editing = false))
        assertNull(photoNoteCaption(true, vm.state.value.notes["a"]))
    }

    @Test fun aLongNoteIsSentCutToTheLimit() {
        val vm = library()
        on { vm.open(0) }
        await("a's note") { vm.state.value.notes["a"] == "" }
        on { vm.openInfo(); vm.editNote() }
        on { vm.saveNote("x".repeat(PHOTO_NOTE_MAX + 50))?.join() }
        assertEquals(PHOTO_NOTE_MAX, sets.single().second.length)
    }

    @Test fun aRefusedSaveKeepsTheFieldAndSaysTheDevicesWords() {
        notes["a"] = "before"
        val vm = library()
        on { vm.open(0) }
        await("a's note") { vm.state.value.notes["a"] == "before" }
        on { vm.openInfo(); vm.editNote() }
        refusal = "This is a demo: nothing is saved."
        on { vm.saveNote("after")?.join() }
        val edit = vm.state.value.noteEdit
        assertEquals("a", edit?.path)
        assertEquals(false, edit?.saving)
        assertEquals(UiText.Raw("This is a demo: nothing is saved."), edit?.error)
        assertEquals("before", vm.state.value.notes["a"])
        // No answer at all: our own words; then it goes through, and the error with it.
        refusal = null
        setFails = true
        on { vm.saveNote("after")?.join() }
        assertEquals(S.appPhotosViewerNoteFailed(), vm.state.value.noteEdit?.error)
        assertEquals(false, vm.state.value.noteEdit?.saving)
        setFails = false
        on { vm.saveNote("after")?.join() }
        assertNull(vm.state.value.noteEdit)
        assertEquals("after", vm.state.value.notes["a"])
    }

    @Test fun cancelClosesTheFieldAndASaveOnItsWayStillLands() {
        val vm = library()
        on { vm.open(0) }
        await("a's note") { vm.state.value.notes["a"] == "" }
        on { vm.openInfo(); vm.editNote() }
        on { vm.cancelNote() }
        assertNull(vm.state.value.noteEdit)
        assertTrue(sets.isEmpty())
        // Saved, cancelled and opened again before the answer: that field stays open, and the note is the device's.
        on { vm.editNote() }
        val gate = CompletableDeferred<Unit>().also { setGate = it }
        val save = on { vm.saveNote("kept") }
        on { vm.cancelNote(); vm.editNote() }
        val second = vm.state.value.noteEdit
        gate.complete(Unit)
        on { save?.join() }
        assertEquals("kept", vm.state.value.notes["a"])
        assertEquals(second, vm.state.value.noteEdit)
    }

    @Test fun aSaveRefusedAfterTheViewerMovedIsSaidInAnAlert() {
        val vm = library()
        on { vm.open(0) }
        await("a's note") { vm.state.value.notes["a"] == "" }
        on { vm.openInfo(); vm.editNote() }
        val gate = CompletableDeferred<Unit>().also { setGate = it }
        refusal = "Refused."
        val save = on { vm.saveNote("x") }
        on { vm.open(1) }
        assertNull(vm.state.value.noteEdit)
        gate.complete(Unit)
        on { save?.join() }
        assertEquals(UiText.Raw("Refused."), vm.state.value.alert)
        assertNull(vm.state.value.noteEdit)
    }
}
