// SPDX-License-Identifier: AGPL-3.0-or-later
package cloud.offthe.otc.ui.gallery

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import cloud.offthe.otc.i18n.S
import cloud.offthe.otc.i18n.UiText
import cloud.offthe.otc.i18n.appPhotosViewerNoteAdd
import cloud.offthe.otc.i18n.appPhotosViewerNoteEdit
import cloud.offthe.otc.i18n.appPhotosViewerNoteFailed
import cloud.offthe.otc.i18n.appPhotosViewerNoteHint
import cloud.offthe.otc.i18n.appPhotosViewerNotePlaceholder
import cloud.offthe.otc.i18n.appPhotosViewerNoteTitle
import cloud.offthe.otc.i18n.commonCancel
import cloud.offthe.otc.i18n.commonSave
import cloud.offthe.otc.proto.RespEnvelope
import cloud.offthe.otc.ui.common.OTCTextField
import cloud.offthe.otc.ui.settings.deviceOr

// Notes (device release 185, Settings.photo_notes): a note the user writes
// on a photo or video of their own library. The viewer asks for the open
// item's (GetPhotoNote, PhotoGalleryViewModel.askNote) and shows it over
// the foot of the photo; Info has it as its first block, where it is
// written and changed (SetPhotoNote). The search finds photos by their
// notes' words, so it always offers the text on such a device
// (SmartSearchSupport.photoNotes). Nothing of it on a device before notes.
// iOS's PhotoNote.swift, the web's photoNote.tsx.

/** The most characters of a note the device keeps (its cMaxPhotoNote). */
const val PHOTO_NOTE_MAX = 2000

/**
 * [text] cut to the [PHOTO_NOTE_MAX] characters the device keeps - counted
 * as it counts them, a character outside the basic plane (an emoji's) as
 * one, and never cut in the middle of one.
 */
fun photoNoteLimited(text: String): String =
    if (text.codePointCount(0, text.length) <= PHOTO_NOTE_MAX) text
    else text.substring(0, text.offsetByCodePoints(0, PHOTO_NOTE_MAX))

/** What Info's Note block shows. */
sealed interface NoteBlock {
    /** No note yet: only the button Add a note. */
    data object Add : NoteBlock
    /** The heading with Edit beside it, and the whole note under it. */
    data class Shown(val note: String) : NoteBlock
    /** The text field, starting from [note] ("" for a new one), with Cancel and Save. */
    data class Editing(val note: String) : NoteBlock
}

/**
 * Info's Note block for the open item: none on a device without notes
 * ([on] not true), nor until the device has said what the item's note is
 * ([note] null - writing one then would replace a note not seen). [note]
 * "": it has none. [editing]: the field is open.
 */
fun photoNoteBlock(on: Boolean?, note: String?, editing: Boolean): NoteBlock? = when {
    on != true || note == null -> null
    editing -> NoteBlock.Editing(note)
    note.isBlank() -> NoteBlock.Add
    else -> NoteBlock.Shown(note)
}

/** The note shown over the open photo: only on a device with notes ([on]), and only a note that says something. */
fun photoNoteCaption(on: Boolean?, note: String?): String? = note?.takeIf { on == true && it.isNotBlank() }

/**
 * Why a SetPhotoNote didn't save the note - null when it did (the answer is
 * the note as kept): the device's own words when it sent some (a demo
 * device refuses), else note_failed.
 */
fun photoNoteRefusal(resp: RespEnvelope?): UiText? = when {
    resp == null -> S.appPhotosViewerNoteFailed()
    resp.error -> deviceOr(resp.errorMessage, S.appPhotosViewerNoteFailed())
    resp.payloadCase == RespEnvelope.PayloadCase.RESP_PHOTO_NOTE -> null
    else -> S.appPhotosViewerNoteFailed()
}

/**
 * Info's note being written: for the item at [path], [saving] while its
 * SetPhotoNote is on the way (Save waits), [error] why the last one wasn't
 * saved. [id] tells one opening of the field from the next: an answer to a
 * save of a field since closed doesn't close another.
 */
data class NoteEdit(val path: String, val id: Int, val saving: Boolean = false, val error: UiText? = null)

/**
 * The open photo's or video's note over its foot: white on a dark band, so
 * it reads on any photo, two lines at most. A tap opens Info, where the
 * whole note is.
 */
@Composable
internal fun PhotoNoteCaption(note: String, onOpen: () -> Unit, modifier: Modifier = Modifier) {
    Text(
        note, color = Color.White, style = MaterialTheme.typography.bodyMedium, maxLines = 2, overflow = TextOverflow.Ellipsis,
        modifier = modifier.fillMaxWidth().background(Color.Black.copy(alpha = 0.6f))
            .clickable(role = Role.Button, onClick = onOpen).padding(horizontal = 16.dp, vertical = 8.dp),
    )
}

/**
 * Info's Note, its first block. With a note: the heading, Edit beside it,
 * and the note as written - its line breaks kept, selectable. Without one:
 * Add a note. Being written ([edit]): the field (at most [PHOTO_NOTE_MAX]
 * characters), who sees the note under it, why the last save failed, then
 * Cancel and Save - Save waits while one is on its way, and what was typed
 * stays until it is saved or cancelled. Saving it empty removes the note.
 */
@Composable
internal fun PhotoNoteSection(block: NoteBlock, edit: NoteEdit?, onEdit: () -> Unit, onSave: (String) -> Unit, onCancel: () -> Unit) {
    Column(Modifier.fillMaxWidth()) {
        when (block) {
            NoteBlock.Add -> TextButton(onClick = onEdit) { Text(S.appPhotosViewerNoteAdd().resolve()) }
            is NoteBlock.Shown -> {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    Text(
                        S.appPhotosViewerNoteTitle().resolve(), style = MaterialTheme.typography.titleSmall,
                        modifier = Modifier.weight(1f).semantics { heading() },
                    )
                    TextButton(onClick = onEdit) { Text(S.appPhotosViewerNoteEdit().resolve()) }
                }
                SelectionContainer {
                    Text(block.note, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.fillMaxWidth())
                }
            }
            is NoteBlock.Editing -> {
                // Each opening of the field starts from the note as it is.
                var draft by rememberSaveable(edit?.id) { mutableStateOf(block.note) }
                val placeholder = S.appPhotosViewerNotePlaceholder().resolve()
                OTCTextField(
                    value = draft, onValueChange = { draft = photoNoteLimited(it) }, minLines = 3,
                    placeholder = { Text(placeholder) },
                    keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
                    modifier = Modifier.fillMaxWidth().heightIn(max = 220.dp).semantics { contentDescription = placeholder },
                )
                Text(
                    S.appPhotosViewerNoteHint().resolve(), style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 4.dp),
                )
                edit?.error?.let {
                    Text(
                        it.resolve(), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error,
                        modifier = Modifier.padding(top = 4.dp).semantics { liveRegion = LiveRegionMode.Polite },
                    )
                }
                Row(Modifier.fillMaxWidth().padding(top = 4.dp), horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End)) {
                    TextButton(onClick = onCancel) { Text(S.commonCancel().resolve()) }
                    Button(onClick = { onSave(draft) }, enabled = edit?.saving != true) { Text(S.commonSave().resolve()) }
                }
            }
        }
        Spacer(Modifier.height(12.dp))
    }
}
