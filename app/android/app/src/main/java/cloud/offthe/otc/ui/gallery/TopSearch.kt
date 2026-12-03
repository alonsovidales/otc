// SPDX-License-Identifier: AGPL-3.0-or-later
package cloud.offthe.otc.ui.gallery

import androidx.compose.material.icons.outlined.AutoAwesome

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.isImeVisible
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.layout
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.constrainHeight
import androidx.compose.ui.unit.constrainWidth
import androidx.compose.ui.unit.dp
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import cloud.offthe.otc.data.FaceRecognition
import cloud.offthe.otc.data.SmartSearchSupport
import cloud.offthe.otc.net.ErrorCodes
import cloud.offthe.otc.net.OTCConnection
import cloud.offthe.otc.proto.File as PbFile
import cloud.offthe.otc.proto.Person
import cloud.offthe.otc.proto.RespEnvelope
import cloud.offthe.otc.proto.SearchFiles
import cloud.offthe.otc.ui.common.NavIcons
import cloud.offthe.otc.ui.common.circlePath
import cloud.offthe.otc.ui.common.outlineIcon
import cloud.offthe.otc.ui.common.rectPath
import cloud.offthe.otc.ui.common.rememberTileThumb
import cloud.offthe.otc.ui.menuColors
import cloud.offthe.otc.ui.files.FilesNav
import cloud.offthe.otc.ui.files.Folded
import cloud.offthe.otc.ui.files.FoundParts
import cloud.offthe.otc.ui.files.Span
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import cloud.offthe.otc.i18n.RichTag
import cloud.offthe.otc.i18n.S
import cloud.offthe.otc.i18n.UiText
import cloud.offthe.otc.i18n.androidPhotosSearchClose
import cloud.offthe.otc.i18n.androidPhotosSearchInSearch
import cloud.offthe.otc.i18n.appFilesSearchField
import cloud.offthe.otc.i18n.appPhotosPeoplePhotoCount
import cloud.offthe.otc.i18n.appPhotosSearchAlready
import cloud.offthe.otc.i18n.appPhotosSearchDocuments
import cloud.offthe.otc.i18n.appPhotosSmartSearchSearchFor
import cloud.offthe.otc.i18n.appPhotosSearchFiles
import cloud.offthe.otc.i18n.appPhotosSearchNothing
import cloud.offthe.otc.i18n.appPhotosSearchPeople
import cloud.offthe.otc.i18n.appPhotosSearchThings
import cloud.offthe.otc.i18n.appShellSearchClear
import cloud.offthe.otc.i18n.appShellSearchCloseCollection
import cloud.offthe.otc.i18n.appPhotosPlacesAreaChip
import cloud.offthe.otc.i18n.appPhotosPlacesBackToMap
import cloud.offthe.otc.i18n.appPhotosPlacesCloseArea
import cloud.offthe.otc.i18n.appShellSearchField
import cloud.offthe.otc.i18n.appShellSearchPerson
import cloud.offthe.otc.i18n.appShellSearchRemove
import cloud.offthe.otc.i18n.appShellSearchRemovePerson
import cloud.offthe.otc.i18n.appShellSearchUnnamed
import cloud.offthe.otc.ui.common.FitText

// Port of the web's TopSearch.tsx, at the top of Images where the tag
// field was. The field holds what Images is narrowed to - people and
// tags - as chips (an open collection keeps its own bar under it, with
// its actions). While something is typed a panel over the photos offers,
// in this order, the things (tags) that match, the named people that
// match (while face recognition is on), and the files and folders whose
// path matches (SearchFiles, asked of the device as the typing pauses),
// with a row to search the documents for the word: every file and folder
// it finds, listed in Files (FilesNav.searchInFiles). That row comes
// first, and is what the keyboard's Search key takes, when no tag or
// person matches; otherwise it follows the files. A device without
// SearchFiles has neither. Picking a tag or a person narrows Images;
// picking a folder shows it in Files, and a file opens there as a tap on
// it would. The Search key never opens a file. With nothing typed there
// is no panel.
//
// Files has the same field of its own in the narrow layout (a phone held
// upright, FilesExplorerView), searching files and folders only: no
// chips, no Things or People (fileSearchOptions), "Search files" for a
// placeholder, and the documents row always first - what the Search key
// takes. It has its own TopSearchViewModel, so neither field changes the
// other's text. Wide, Files has no field of its own: the top bar's covers
// files. Turning the phone while one of them is in use hands what is
// typed to the other (takeOver).

private const val MATCH_TAGS = 5
private const val MATCH_PEOPLE = 5
private const val MATCH_FILES = 8
// The files are asked for once the typing pauses this long.
private const val FILES_DELAY_MS = 150L

enum class FileKind { FOLDER, PHOTO, VIDEO, DOC }

private val HEIF = Regex("\\.(heic|heif)$", RegexOption.IGNORE_CASE)

fun fileKind(f: PbFile): FileKind = when {
    f.mime == "inode/directory" -> FileKind.FOLDER
    f.mime.startsWith("video/") -> FileKind.VIDEO
    f.mime.startsWith("image/") || HEIF.containsMatchIn(f.path) -> FileKind.PHOTO
    else -> FileKind.DOC
}

/** What the panel offers, in the order shown. */
sealed interface SearchOption {
    val key: String
    data class Tag(val tag: String, val span: Span?) : SearchOption { override val key get() = "t:$tag" }
    data class PersonHit(val person: Person, val span: Span?) : SearchOption { override val key get() = "p:${person.id}" }
    /** The documents searched for the word as typed. */
    data class Docs(val text: String) : SearchOption { override val key get() = "docs" }
    /** Smart search: the photos that best match the words as a description, the chips as filters. */
    data class Smart(val text: String) : SearchOption { override val key get() = "smart" }
    data class FileHit(val file: PbFile, val kind: FileKind, val parts: FoundParts) : SearchOption { override val key get() = "f:${file.path}" }
}

/** The files the device found for [typed] ([q] folded). */
data class FoundFiles(val typed: String, val q: String, val files: List<PbFile>)

/** The options, and the key of the one the Search key takes (null: none). */
data class SearchOptions(val options: List<SearchOption>, val best: String?)

/**
 * The options for [typed]. [tags] and [named] come folded; [named] is
 * null while face recognition is off. Tags in [inSearch] are chips, not
 * suggestions. The files are the device's answer for the text as it is
 * now; until that comes, the answer for the text before stands in only
 * while the typing goes on from it, kept to what still matches. The
 * answer for some other text is never shown.
 */
fun searchOptions(
    typed: String, tags: List<Pair<String, Folded>>, inSearch: List<String>, named: List<Pair<Person, Folded>>?,
    found: FoundFiles?, noFileSearch: Boolean, smart: Boolean = false,
): SearchOptions {
    val q = FilesNav.fold(typed).text
    if (q.isEmpty()) return SearchOptions(emptyList(), null)
    val out = mutableListOf<SearchOption>()
    // What the Search key takes: an exact match, or else the first.
    var exact: String? = null
    val taken = inSearch.map { FilesNav.fold(it).text }.toSet()
    tags.asSequence().filter { it.second.text !in taken }
        .mapNotNull { (t, f) -> FilesNav.matchIn(t, f, q)?.let { Triple(t, f, it) } }
        .sortedBy { it.third.rank }.take(MATCH_TAGS)
        .forEach { (t, f, m) ->
            val o = SearchOption.Tag(t, m.span)
            out += o
            if (exact == null && f.text == q) exact = o.key
        }
    // The people with the most photos among those whose name matches.
    named?.asSequence()
        ?.mapNotNull { (p, f) -> FilesNav.matchIn(p.name.trim(), f, q)?.let { Triple(p, f, it) } }
        ?.sortedWith(compareByDescending<Triple<Person, Folded, cloud.offthe.otc.ui.files.Match>> { it.first.faceCount }.thenBy { it.third.rank })
        ?.take(MATCH_PEOPLE)
        ?.forEach { (p, f, m) ->
            val o = SearchOption.PersonHit(p, m.span)
            out += o
            if (exact == null && f.text == q) exact = o.key
        }
    // Smart search (only while the device has it on, with its model there):
    // the words as a description - first, and what the Search key takes, unless a thing or
    // a person is named exactly; after them otherwise.
    var smartKey: String? = null
    if (smart) {
        val o = SearchOption.Smart(typed)
        if (exact == null) out.add(0, o) else out += o
        smartKey = o.key
    }
    val files = mutableListOf<SearchOption.FileHit>()
    if (found != null) {
        val current = found.typed == typed
        if (current || q.contains(found.q)) for (file in found.files) {
            if (!current && !FilesNav.fold(file.path).text.contains(q)) continue
            files += SearchOption.FileHit(file, fileKind(file), FilesNav.foundParts(file.path, q))
            if (files.size == MATCH_FILES) break
        }
    }
    // The documents row: first, and what the Search key takes, when
    // nothing above matches; below the files otherwise. Files and folders
    // are never what the key takes.
    val docs = if (noFileSearch) emptyList() else listOf(SearchOption.Docs(typed))
    if (out.isEmpty()) { out += docs; out += files } else { out += files; out += docs }
    return SearchOptions(out, exact ?: smartKey ?: out.firstOrNull { it !is SearchOption.FileHit }?.key)
}

/**
 * Files' own search (FilesSearchField): the options with no things or
 * people - the documents row first, which is what the Search key takes
 * (the whole list of results, in Files), then the files and folders the
 * device found. A device without SearchFiles has neither (Files hides the
 * field then).
 */
fun fileSearchOptions(typed: String, found: FoundFiles?, noFileSearch: Boolean): SearchOptions =
    searchOptions(typed, emptyList(), emptyList(), null, found, noFileSearch)

/** Where the arrow keys moved the highlight to: above the first row, so Enter takes the words as typed. */
const val ABOVE_ROWS = ""

/**
 * The highlighted row, what Enter (or the Search key) takes: where a
 * hardware keyboard's arrows moved to ([moved]: a row's key, [ABOVE_ROWS],
 * or null for none), else the best suggestion. A row that went (the files
 * came in) gives way to the best again. null: no row.
 */
fun activeKey(o: SearchOptions, moved: String?): String? = when {
    moved == null -> o.best
    moved == ABOVE_ROWS -> null
    o.options.any { it.key == moved } -> moved
    else -> o.best
}

/**
 * Where an arrow ([dir]: 1 down, -1 up) moves the highlight, as the web's
 * step: through every row in the panel's order, up past the first to none
 * ([ABOVE_ROWS]), and from none to the first (down) or the last (up). It
 * stays on the last row going down.
 */
fun stepKey(o: SearchOptions, moved: String?, dir: Int): String? {
    val rows = o.options
    if (rows.isEmpty()) return moved
    val at = activeKey(o, moved)?.let { k -> rows.indexOfFirst { it.key == k } } ?: -1
    if (at < 0) return rows[if (dir > 0) 0 else rows.size - 1].key
    val next = at + dir
    return when {
        next < 0 -> ABOVE_ROWS
        next < rows.size -> rows[next].key
        else -> moved
    }
}

/** The search's own state: what is typed, whether the panel is wanted, the files found. */
class TopSearchViewModel : ViewModel() {
    var query by mutableStateOf("")
        private set
    /** The field is in use (the panel shows while something is typed too). */
    var open by mutableStateOf(false)
        private set
    var found by mutableStateOf<FoundFiles?>(null)
        private set
    /**
     * Where a hardware keyboard's arrows moved the highlight (a row's key,
     * [ABOVE_ROWS]), or null: the best suggestion. Forgotten as the text
     * changes or the panel closes, as on the web.
     */
    var moved by mutableStateOf<String?>(null)
        private set
    /**
     * Bumped when the search is handed over from a field that went away
     * (takeOver): the field showing this search takes the focus, and the
     * keyboard, as it does when it appears with the search in use.
     */
    var focusAsks by mutableStateOf(0)
        private set

    // The last file search sent: an answer to an earlier one is dropped.
    private var seq = 0
    private var asked = ""
    private var waiting: Job? = null

    fun type(text: String) {
        query = text
        moved = null
        open = true
        askFiles()
    }

    fun opened() { open = true }

    fun close() {
        open = false
        moved = null
    }

    fun clearQuery() {
        query = ""
        moved = null
        askFiles()
    }

    /**
     * What was typed in another field, in use when it went away - the
     * phone turned between the layouts, where Files' own field (narrow)
     * and the top bar's (wide) take each other's place: this search takes
     * it, in use, and its field the focus.
     */
    fun takeOver(text: String) {
        type(text)
        focusAsks++
    }

    /** Handed to another field (takeOver): the text goes, and the search is no longer in use. */
    fun handOff(): String {
        val text = query
        clearQuery()
        close()
        return text
    }

    /** A hardware keyboard's up (-1) or down (1) arrow, through [o]. */
    fun step(dir: Int, o: SearchOptions) { moved = stepKey(o, moved, dir) }

    /** The highlighted row of [o]: what Enter takes. */
    fun active(o: SearchOptions) = activeKey(o, moved)

    // The files whose path holds what is typed, once the typing pauses.
    // Emptying the field forgets the last answer, and one still on its way.
    // A key that leaves the trimmed text as it was (a space) asks nothing
    // again and keeps the answer on its way, as the web keys its request
    // on the trimmed text.
    private fun askFiles() {
        val typed = query.trim()
        if (typed == asked) return
        asked = typed
        waiting?.cancel()
        if (typed.isEmpty()) {
            seq++
            found = null
            return
        }
        if (FilesNav.noFileSearch.value) return
        waiting = viewModelScope.launch {
            delay(FILES_DELAY_MS)
            val mine = ++seq
            // Not cancelled by the next key: its answer is only dropped.
            viewModelScope.launch {
                val resp = try {
                    OTCConnection.request { it.setReqSearchFiles(SearchFiles.newBuilder().setQuery(typed).setLimit(MATCH_FILES)) }
                } catch (e: Exception) { null }
                if (resp != null && resp.isUnknownPayload()) FilesNav.deviceCantSearchFiles()
                if (mine != seq) return@launch
                val files = if (resp?.payloadCase == RespEnvelope.PayloadCase.RESP_LIST_OF_FILES) resp.respListOfFiles.filesList else emptyList()
                found = FoundFiles(typed, FilesNav.fold(typed).text, files)
            }
        }
    }
}

/**
 * What Enter, or the keyboard's Search key, takes for [typed] (trimmed):
 * the highlighted row - where the arrows went ([moved]), or else the best
 * match - or else the documents searched for the words. null: nothing is
 * typed, or the device can't search its files and nothing matches.
 */
fun searchKeyChoice(typed: String, o: SearchOptions, moved: String?, noFileSearch: Boolean): SearchOption? {
    if (typed.isEmpty()) return null
    val active = activeKey(o, moved)
    return o.options.firstOrNull { it.key == active } ?: if (noFileSearch) null else SearchOption.Docs(typed)
}

/** A device older than the request: it says so in the code, or (very old) only in the message. */
fun RespEnvelope.isUnknownPayload() = error && ErrorCodes.isUnknownPayload(errorCode, errorMessage)

/** The options for what is typed now, from the gallery's tags and people. */
@Composable
fun rememberSearchOptions(search: TopSearchViewModel, st: PhotoGalleryViewModel.State): SearchOptions {
    val faces by FaceRecognition.enabled.collectAsState()
    val noFileSearch by FilesNav.noFileSearch.collectAsState()
    // Smart search's row: while it is on with its model there (release 152:
    // none while the model is still on its way) - or while Text in photos
    // is on (release 180), which answers the words by the photos' text, or
    // on a device with notes (release 185), which always answers them.
    val smartOn by SmartSearchSupport.enabled.collectAsState()
    val smartModel by SmartSearchSupport.model.collectAsState()
    val textOn by SmartSearchSupport.textInPhotos.collectAsState()
    val notesOn by SmartSearchSupport.photoNotes.collectAsState()
    val smart = SmartSearchSupport.searchable(smartOn, smartModel, textOn, notesOn)
    val tagIndex = remember(st.tags) { st.tags.map { it to FilesNav.fold(it) } }
    val named = remember(st.allPeople) { st.allPeople.filter { it.name.isNotBlank() }.map { it to FilesNav.fold(it.name.trim()) } }
    val query = search.query
    val found = search.found
    return remember(query, found, tagIndex, named, faces, noFileSearch, st.chips, smart) {
        searchOptions(query.trim(), tagIndex, st.chips, if (faces == true) named else null, found, noFileSearch, smart = smart)
    }
}

/** Files' own search: the options for what is typed now, files and folders only (fileSearchOptions). */
@Composable
fun rememberFileSearchOptions(search: TopSearchViewModel): SearchOptions {
    val noFileSearch by FilesNav.noFileSearch.collectAsState()
    val query = search.query
    val found = search.found
    return remember(query, found, noFileSearch) { fileSearchOptions(query.trim(), found, noFileSearch) }
}

/**
 * Picking an option: the text goes, and the photos, Files or the viewer
 * show what was picked. [onShowPhotos]: a tag or a person was picked - the
 * wide layout's top bar shows Images then, from whichever section (Files
 * follows FilesNav by itself). [gallery] is null for Files' own search,
 * which offers neither.
 */
private fun pick(o: SearchOption, search: TopSearchViewModel, gallery: PhotoGalleryViewModel?, onShowPhotos: () -> Unit) {
    search.clearQuery()
    search.close()
    gallery?.refreshListsIfStale()
    when (o) {
        is SearchOption.Tag -> { gallery?.addChip(o.tag); onShowPhotos() }
        is SearchOption.PersonHit -> { gallery?.togglePerson(o.person.id); onShowPhotos() }
        is SearchOption.Docs -> FilesNav.searchInFiles(o.text)
        is SearchOption.Smart -> { gallery?.searchText(o.text); onShowPhotos() }
        // A folder opens; a file opens in its folder, as a tap there.
        is SearchOption.FileHit ->
            if (o.kind == FileKind.FOLDER) FilesNav.showInFiles(FilesNav.asFolder(o.file.path))
            else FilesNav.showInFiles(FilesNav.parentFolder(o.file.path), o.file)
    }
}

// ---- Icons, drawn like NavIcons (TopSearch.tsx's own set) ----

internal object SearchIcons {
    val Search: ImageVector by lazy { outlineIcon("Search", circlePath(10.5f, 10.5f, 6f), "m15 15 5 5") }
    /** A page with a magnifier over its corner: search the documents. */
    val DocSearch: ImageVector by lazy {
        outlineIcon("DocSearch", "M10.5 20.5h-4a2 2 0 0 1-2-2v-13a2 2 0 0 1 2-2h7l4 4v3", "M13.5 3.5v4h4M8 11h4M8 14.5h2", circlePath(16f, 16f, 3.2f), "m18.4 18.4 2.6 2.6")
    }
    val Back: ImageVector by lazy { outlineIcon("Back", "M19 12H5m6-6-6 6 6 6") }
    /** Smart search: sparkles, Material's AutoAwesome. */
    val Smart: ImageVector get() = androidx.compose.material.icons.Icons.Outlined.AutoAwesome
    val Close: ImageVector by lazy { outlineIcon("Close", "m6.5 6.5 11 11m0-11-11 11", stroke = 2f) }
    val Tag: ImageVector by lazy {
        outlineIcon("Tag", "M3.5 12V5.5a2 2 0 0 1 2-2H12a2 2 0 0 1 1.4.6l6.9 6.9a2 2 0 0 1 0 2.8l-6.6 6.6a2 2 0 0 1-2.8 0l-6.9-6.9A2 2 0 0 1 3.5 12Z", circlePath(8.5f, 8.5f, 1.4f))
    }
    val Face: ImageVector by lazy { outlineIcon("Face", circlePath(12f, 9.5f, 3.5f), "M5.5 19.5c1.1-3.2 3.6-4.8 6.5-4.8s5.4 1.6 6.5 4.8") }
    val Check: ImageVector by lazy { outlineIcon("Check", "m5 12.5 4.5 4.5L19 7.5", stroke = 3f) }
    val Video: ImageVector by lazy { outlineIcon("Video", rectPath(3.5f, 5.5f, 17f, 13f, 2.5f), "m10.5 9.5 4 2.5-4 2.5Z") }
    val Doc: ImageVector by lazy { outlineIcon("Doc", "M6.5 3.5h7l4 4v11a2 2 0 0 1-2 2h-9a2 2 0 0 1-2-2v-13a2 2 0 0 1 2-2Z", "M13.5 3.5v4h4M8.5 12.5h7M8.5 16h5") }
}

private fun kindIcon(k: FileKind) = when (k) {
    FileKind.FOLDER -> NavIcons.Files
    FileKind.PHOTO -> NavIcons.Images
    FileKind.VIDEO -> SearchIcons.Video
    FileKind.DOC -> SearchIcons.Doc
}

/** A person as the web's personLabel names them: their name, or Unnamed. */
@Composable
private fun personLabel(p: Person) = p.name.trim().ifEmpty { S.appShellSearchUnnamed().resolve() }

/** A label with the part that matched in bold (and [markColor], for a dim line). */
private fun marked(text: String, span: Span?, markColor: Color? = null): AnnotatedString = buildAnnotatedString {
    if (span == null || span.first < 0 || span.last >= text.length) { append(text); return@buildAnnotatedString }
    append(text.substring(0, span.first))
    withStyle(SpanStyle(fontWeight = FontWeight.Bold, color = markColor ?: Color.Unspecified)) { append(text.substring(span.first, span.last + 1)) }
    append(text.substring(span.last + 1))
}

/**
 * The field: a glass (a way back while the panel shows), the chips, the
 * text, and a button that clears the text and the chips (an open
 * collection stays, as on the web). At the top of Images, or in the wide
 * layout's top bar (MainView), where [onShowPhotos] shows Images for a tag
 * or a person picked from another section, and [showGroup] puts an open
 * collection first among the chips, as the web's field does - every
 * section then shows that Images is narrowed to it; its x closes it.
 * (Narrow, the collection keeps its own bar under the field.)
 *
 * A hardware keyboard, as on the web and iOS: the up and down arrows go
 * through every row of the panel in order (above the first, none is
 * highlighted and Enter searches the documents for the words), Enter takes
 * the highlighted row, and Escape closes the panel, keeping the field in
 * use - a second Escape lets go of it.
 */
@Composable
fun TopSearchField(
    search: TopSearchViewModel, gallery: PhotoGalleryViewModel, st: PhotoGalleryViewModel.State, options: SearchOptions,
    modifier: Modifier = Modifier, onShowPhotos: () -> Unit = {}, showGroup: Boolean = false, onShowMap: (() -> Unit)? = null,
) = SearchField(search, gallery, st, options, modifier, onShowPhotos, showGroup, S.appShellSearchField(), onShowMap)

/**
 * Files' own search field, in the narrow layout (FilesExplorerView): the
 * same field, for files and folders only - no chips; the Search key lists
 * every match in Files (fileSearchOptions). [search] is its own model, not
 * the Images field's.
 */
@Composable
fun FilesSearchField(search: TopSearchViewModel, options: SearchOptions, modifier: Modifier = Modifier) =
    SearchField(search, null, null, options, modifier, {}, false, S.appFilesSearchField())

/**
 * The field of either search: Images' and the wide top bar's ([gallery]
 * and [st] given), or Files' own (both null: no chips, files only).
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SearchField(
    search: TopSearchViewModel, gallery: PhotoGalleryViewModel?, st: PhotoGalleryViewModel.State?, options: SearchOptions,
    modifier: Modifier, onShowPhotos: () -> Unit, showGroup: Boolean, placeholderText: UiText,
    onShowMap: (() -> Unit)? = null,
) {
    val placeholder = placeholderText.resolve()
    val focus = LocalFocusManager.current
    val focusRequester = remember { FocusRequester() }
    var focused by remember { mutableStateOf(false) }
    val focusScope = androidx.compose.runtime.rememberCoroutineScope()
    val noFileSearch by FilesNav.noFileSearch.collectAsState()
    val faces by FaceRecognition.enabled.collectAsState()
    val typed = search.query.trim()
    val shown = search.open && FilesNav.fold(typed).text.isNotEmpty()
    val people = if (faces == true && st != null) st.selectedPeople else emptyList()
    val chips = st?.chips.orEmpty()
    val group = st?.activeGroup?.takeIf { showGroup }
    // Places: the map's area open in Images, while the map doesn't show
    // ([onShowMap] goes back to it, where it was).
    val area = st?.activeArea?.takeIf { onShowMap != null }
    // Tags and people: what the clear button takes away. An open
    // collection is a chip too, which only its own x closes; so is the map's area.
    val smartText = st?.smartText
    val searched = people.size + chips.size + (if (smartText != null) 1 else 0)
    val chipCount = searched + (if (group != null) 1 else 0) + (if (area != null) 1 else 0)
    val colors = MaterialTheme.colorScheme

    fun dismiss() {
        search.close()
        gallery?.refreshListsIfStale()
        focus.clearFocus()
    }

    // Enter, or the keyboard's Search key: the highlighted row - where the
    // arrows went, or else the best match - or else the documents searched
    // for the words (searchKeyChoice). A device that can't do that leaves
    // the panel showing that nothing matches. With nothing typed, Images
    // narrowed to the chips (from another section, the wide top bar's).
    fun submit() {
        val o = searchKeyChoice(typed, options, search.moved, noFileSearch)
        when {
            typed.isEmpty() -> {
                dismiss()
                if (searched > 0 || st?.activeGroup != null) onShowPhotos()
            }
            o != null -> { pick(o, search, gallery, onShowPhotos); focus.clearFocus() }
            else -> search.opened()
        }
    }

    // A hardware keyboard's Escape: the panel goes and the field stays in
    // use; with no panel showing, the field lets go too. Handled here, so it
    // isn't also the system's back.
    fun escape() {
        if (shown) {
            search.close()
            gallery?.refreshListsIfStale()
        } else dismiss()
    }
    // A change of section ends the search (MainView's go); a change of
    // layout - the window turned or unfolded - only moves this field
    // between the Images header and the wide top bar: in use, it takes
    // the focus back where it lands, and the keyboard with it. So does a
    // search handed over to it (takeOver: Files' own field and the top
    // bar's take each other's place).
    LaunchedEffect(search.focusAsks) { if (search.open) runCatching { focusRequester.requestFocus() } }
    // The text with its cursor: at the end of what is typed when the field
    // appears (the focus given back above), or when the text changes from
    // outside (cleared, a pick).
    var edit by remember { mutableStateOf(TextFieldValue(search.query, TextRange(search.query.length))) }
    val fieldValue = if (edit.text == search.query) edit else TextFieldValue(search.query, TextRange(search.query.length))
    // The system back: first the keyboard goes (the keyboard's own back,
    // which a handler registered after it would otherwise beat), then the
    // panel.
    val keyboardUp = WindowInsets.isImeVisible
    BackHandler(enabled = shown && !keyboardUp) { dismiss() }

    BoxWithConstraints(modifier) {
        // At rest the chips may take most of the field; in use, the text
        // gets room of its own.
        val textMin = if (focused || typed.isNotEmpty()) 96.dp else 24.dp
        val chipsMax = (maxWidth - 36.dp - 40.dp - textMin).coerceAtLeast(0.dp)
        Row(
            Modifier.fillMaxWidth().height(48.dp).clip(RoundedCornerShape(12.dp))
                .background(if (focused) colors.surfaceContainerHighest else colors.surfaceContainerHigh)
                .border(1.dp, if (focused) colors.outline.copy(alpha = 0.5f) else Color.Transparent, RoundedCornerShape(12.dp))
                .clickable(interactionSource = remember { MutableInteractionSource() }, indication = null) {
                    focusRequester.requestFocus()
                    search.opened()
                }
                .padding(start = 4.dp, end = 2.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(Modifier.size(36.dp).clip(CircleShape).let { if (shown) it.clickable(onClick = ::dismiss) else it }, contentAlignment = Alignment.Center) {
                if (shown) Icon(SearchIcons.Back, S.androidPhotosSearchClose().resolve(), Modifier.size(22.dp), tint = colors.onSurface)
                else Icon(SearchIcons.Search, null, Modifier.size(22.dp), tint = if (focused) colors.onSurface else colors.onSurfaceVariant)
            }
            if (chipCount > 0 && gallery != null && st != null) {
                val scroll = rememberScrollState()
                // A chip added goes at the end of the row: scrolled to.
                var shownChips by remember { mutableStateOf(chipCount) }
                LaunchedEffect(chipCount) {
                    if (chipCount > shownChips) scroll.animateScrollTo(scroll.maxValue)
                    shownChips = chipCount
                }
                Row(
                    Modifier.widthIn(max = chipsMax).horizontalScroll(scroll).padding(start = 2.dp),
                    horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically,
                ) {
                    // The open collection first, as the web's field has it.
                    if (group != null) {
                        val gold = menuColors().accent
                        SearchChip(label = group.name, removeLabel = S.appShellSearchCloseCollection(group.name).resolve(), onRemove = { gallery.leaveGroup() }, leadingPad = 8.dp) {
                            Icon(NavIcons.Collections, null, Modifier.size(18.dp), tint = gold)
                        }
                    }
                    // The map's area, as the collection's chip: its name goes back
                    // to the map, its x shows every place's photos again.
                    if (area != null && onShowMap != null) {
                        val gold = menuColors().accent
                        SearchChip(
                            label = S.appPhotosPlacesAreaChip().resolve(), removeLabel = S.appPhotosPlacesCloseArea().resolve(),
                            onRemove = { gallery.leaveArea() }, leadingPad = 8.dp,
                            onClick = onShowMap, clickLabel = S.appPhotosPlacesBackToMap().resolve(),
                        ) { Icon(NavIcons.Places, null, Modifier.size(18.dp), tint = gold) }
                    }
                    val byId = st.allPeople.associateBy { it.id }
                    people.forEach { pid ->
                        val p = byId[pid]
                        SearchChip(
                            label = if (p != null) personLabel(p) else S.appShellSearchPerson().resolve(), dim = p?.name.isNullOrBlank(),
                            removeLabel = (p?.name?.trim()?.ifEmpty { null }?.let { S.appShellSearchRemove(it) } ?: S.appShellSearchRemovePerson()).resolve(),
                            onRemove = { gallery.togglePerson(pid) },
                        ) { PersonPic(p, 24) }
                    }
                    st.chips.forEach { t -> SearchChip(label = t, removeLabel = S.appShellSearchRemove(t).resolve(), onRemove = { gallery.removeChip(t) }) }
                    // Smart search: the description searched for, last.
                    if (smartText != null) {
                        SearchChip(label = smartText, removeLabel = S.appShellSearchRemove(smartText).resolve(), onRemove = { gallery.clearText() }, leadingPad = 8.dp) {
                            Icon(SearchIcons.Smart, null, Modifier.size(18.dp), tint = colors.primary)
                        }
                    }
                }
            }
            Box(Modifier.weight(1f).padding(horizontal = 8.dp), contentAlignment = Alignment.CenterStart) {
                if (search.query.isEmpty() && chipCount == 0) {
                    // Smaller rather than cut (Fotos und Dateien suchen,
                    // Pesquisar fotos e ficheiros at 360 dp).
                    FitText(placeholder, style = MaterialTheme.typography.bodyLarge, color = colors.onSurfaceVariant, minScale = 0.8f)
                }
                BasicTextField(
                    value = fieldValue,
                    onValueChange = {
                        edit = it
                        if (it.text != search.query) search.type(it.text)
                    },
                    singleLine = true,
                    textStyle = MaterialTheme.typography.bodyLarge.copy(color = colors.onSurface),
                    cursorBrush = SolidColor(colors.primary),
                    keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.None, autoCorrectEnabled = false, imeAction = ImeAction.Search),
                    keyboardActions = KeyboardActions(onSearch = { submit() }),
                    modifier = Modifier.fillMaxWidth().focusRequester(focusRequester)
                        // A hardware keyboard's keys, ahead of the field's
                        // own (the arrows would move the cursor, Escape
                        // would become the system's back). Both halves of a
                        // key are taken, the action on the press.
                        .onPreviewKeyEvent { e ->
                            val down = e.type == KeyEventType.KeyDown
                            when (e.key) {
                                Key.DirectionUp, Key.DirectionDown -> {
                                    // Nothing typed: the arrows move the focus, as anywhere.
                                    if (FilesNav.fold(typed).text.isEmpty()) return@onPreviewKeyEvent false
                                    if (down) {
                                        if (shown) search.step(if (e.key == Key.DirectionDown) 1 else -1, options)
                                        else search.opened()
                                    }
                                    true
                                }
                                Key.Enter, Key.NumPadEnter -> { if (down) submit(); true }
                                Key.Escape -> { if (down) escape(); true }
                                else -> false
                            }
                        }
                        .semantics { contentDescription = placeholder }
                        .onFocusChanged {
                            focused = it.isFocused
                            if (it.isFocused) {
                                search.opened()
                                // Images' search, with Smart search on and its model
                                // not there yet: is it there now? (at most every 5 s)
                                // So the Smart row comes without a visit to Settings.
                                if (gallery != null) focusScope.launch { SmartSearchSupport.searchFocused() }
                            }
                        },
                )
            }
            // Everything typed and searched for goes - not an open
            // collection, which its chip's x closes.
            if (search.query.isNotEmpty() || searched > 0) {
                Box(
                    Modifier.size(40.dp).clip(CircleShape).clickable {
                        search.clearQuery()
                        gallery?.clearSearch()
                    },
                    contentAlignment = Alignment.Center,
                ) { Icon(SearchIcons.Close, S.appShellSearchClear().resolve(), Modifier.size(20.dp), tint = colors.onSurfaceVariant) }
            }
        }
    }
}

@Composable
private fun SearchChip(
    label: String, removeLabel: String, onRemove: () -> Unit, dim: Boolean = false,
    leadingPad: Dp = 3.dp, onClick: (() -> Unit)? = null, clickLabel: String? = null, leading: (@Composable () -> Unit)? = null,
) {
    val colors = MaterialTheme.colorScheme
    Row(
        Modifier.height(32.dp).widthIn(max = 168.dp).clip(RoundedCornerShape(8.dp))
            .background(colors.primary.copy(alpha = 0.12f)).border(1.dp, colors.primary.copy(alpha = 0.3f), RoundedCornerShape(8.dp))
            .let { if (onClick != null) it.clickable(onClickLabel = clickLabel, onClick = onClick) else it }
            .padding(start = if (leading != null) leadingPad else 12.dp, end = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (leading != null) { leading(); Spacer(Modifier.width(6.dp)) }
        Text(label, style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis,
            color = if (dim) colors.onSurfaceVariant else colors.onSurface, modifier = Modifier.weight(1f, fill = false))
        Box(Modifier.size(28.dp).clip(CircleShape).clickable(onClick = onRemove), contentAlignment = Alignment.Center) {
            Icon(SearchIcons.Close, removeLabel, Modifier.size(16.dp), tint = colors.onSurfaceVariant)
        }
    }
}

/** A person's face (their cover), round; the outline of one without. */
@Composable
private fun PersonPic(p: Person?, sizeDp: Int) {
    val px = with(LocalDensity.current) { sizeDp.dp.roundToPx() }
    val bmp = rememberTileThumb(
        if (p == null || p.coverThumbnail.isEmpty) null else "p:${p.id}:${p.coverThumbnail.hashCode()}", px,
    ) { p?.coverThumbnail?.toByteArray() }
    Box(Modifier.size(sizeDp.dp).clip(CircleShape).background(MaterialTheme.colorScheme.surfaceContainerHighest), contentAlignment = Alignment.Center) {
        if (bmp != null) Image(bmp.asImageBitmap(), null, Modifier.fillMaxSize(), contentScale = ContentScale.Crop)
        else Icon(SearchIcons.Face, null, Modifier.size((sizeDp * 0.7f).dp), tint = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

/**
 * The panel, laid over the photos (the box it is placed in) while
 * something is typed: Things, People, Files and the documents row, over a
 * dimmed grid whose tap ends the search. [dropdown]: the wide layout's,
 * hanging from the field in the top bar as the web's does on a window
 * that wide - a card [dropdownWidth] wide at [dropdownOffset] in the box,
 * no dimming, and a tap anywhere else in the box ends the search.
 * [riseTo]: how high above the box (its y there, negative above it) the
 * dropdown may rise when the keyboard leaves too little room under the
 * field - a phone turned sideways (dropdownPlace).
 */
@Composable
fun TopSearchPanel(
    search: TopSearchViewModel, gallery: PhotoGalleryViewModel, st: PhotoGalleryViewModel.State, options: SearchOptions,
    modifier: Modifier = Modifier, onShowPhotos: () -> Unit = {},
    dropdown: Boolean = false, dropdownOffset: IntOffset = IntOffset.Zero, dropdownWidth: Dp = 0.dp,
    riseTo: Int? = null,
) = SearchPanel(search, gallery, st, options, modifier, onShowPhotos, dropdown, dropdownOffset, dropdownWidth, riseTo)

/**
 * Files' own search's panel (FilesSearchField's), laid over Files under
 * the field as Images' is over the photos: the documents row, then the
 * files and folders that match.
 */
@Composable
fun FilesSearchPanel(search: TopSearchViewModel, options: SearchOptions, modifier: Modifier = Modifier) =
    SearchPanel(search, null, null, options, modifier, {}, false, IntOffset.Zero, 0.dp, null)

/** The panel of either search (SearchField): [gallery] and [st] are null for Files' own. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SearchPanel(
    search: TopSearchViewModel, gallery: PhotoGalleryViewModel?, st: PhotoGalleryViewModel.State?, options: SearchOptions,
    modifier: Modifier, onShowPhotos: () -> Unit,
    dropdown: Boolean, dropdownOffset: IntOffset, dropdownWidth: Dp, riseTo: Int?,
) {
    val focus = LocalFocusManager.current
    // A swipe through the matches puts the keyboard away (all of them show
    // then); the search stays open - as on iOS.
    val keyboard = LocalSoftwareKeyboardController.current
    val keyboardAwayOnDrag = remember(keyboard) {
        object : NestedScrollConnection {
            override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
                if (source == NestedScrollSource.UserInput && available.y != 0f) keyboard?.hide()
                return Offset.Zero
            }
        }
    }
    val typed = search.query.trim()
    val q = FilesNav.fold(typed).text
    if (!search.open || q.isEmpty()) return
    val colors = MaterialTheme.colorScheme
    fun choose(o: SearchOption) {
        pick(o, search, gallery, onShowPhotos)
        focus.clearFocus()
    }
    val keyboardUp = WindowInsets.isImeVisible
    // The dropdown's own back, registered as it opens, so it comes before
    // the page under it (People's, Collections') - the keyboard's first.
    if (dropdown) {
        BackHandler(enabled = !keyboardUp) {
            search.close()
            gallery?.refreshListsIfStale()
            focus.clearFocus()
        }
    }
    val tags = options.options.filterIsInstance<SearchOption.Tag>()
    val people = options.options.filterIsInstance<SearchOption.PersonHit>()
    val files = options.options.filterIsInstance<SearchOption.FileHit>()
    val docs = options.options.filterIsInstance<SearchOption.Docs>().firstOrNull()
    // Smart search's row: first when it is what the Search key takes.
    val smart = options.options.filterIsInstance<SearchOption.Smart>().firstOrNull()
    val smartFirst = smart != null && options.best == smart.key
    // The row to search the documents: first when no tag or person matches.
    val docsFirst = tags.isEmpty() && people.isEmpty()
    val alreadyIn = st?.chips.orEmpty().any { FilesNav.fold(it).text == q }
    // A new query, or a new first row (the tags arrived after the files,
    // say), starts at the top: the list would otherwise keep the row that
    // was first in sight, wherever it moved to, and the best matches go
    // out of sight above it.
    val list = rememberLazyListState()
    val firstKey = options.options.firstOrNull()?.key
    LaunchedEffect(q, firstKey) { if (list.firstVisibleItemIndex != 0 || list.firstVisibleItemScrollOffset != 0) list.scrollToItem(0) }
    // The highlighted row (TopSearchViewModel.active): where a hardware
    // keyboard's arrows went, else the best match. The row they move to
    // stays in sight; the first shows with its section's heading.
    val active = search.active(options)
    val moved = search.moved
    val order = remember(options) {
        buildList {
            if (smart != null && smartFirst) add("smart")
            if (tags.isNotEmpty()) { add("h:Things"); tags.forEach { add(it.key) } }
            if (people.isNotEmpty()) { add("h:People"); people.forEach { add(it.key) } }
            if (smart != null && !smartFirst) add("smart")
            if (docs != null && docsFirst) add("docs")
            if (files.isNotEmpty()) { add("h:Files"); files.forEach { add(it.key) } }
            if (docs != null && !docsFirst) add("docs")
        }
    }
    LaunchedEffect(moved) {
        if (moved.isNullOrEmpty()) return@LaunchedEffect
        if (moved == firstKey) { list.scrollToItem(0); return@LaunchedEffect }
        val at = order.indexOf(moved)
        if (at >= 0) list.reveal(at)
    }

    // The sections' headings, and the line when nothing matches.
    val headings = mapOf(
        "Things" to S.appPhotosSearchThings().resolve(),
        "People" to S.appPhotosSearchPeople().resolve(),
        "Files" to S.appPhotosSearchFiles().resolve(),
    )
    val inSearch = S.androidPhotosSearchInSearch().resolve()
    val hint = (if (alreadyIn) S.appPhotosSearchAlready(typed) else S.appPhotosSearchNothing(typed)).resolve()
    BoxWithConstraints(modifier.fillMaxSize()) {
        Box(
            Modifier.fillMaxSize().background(if (dropdown) Color.Transparent else Color.Black.copy(alpha = 0.5f))
                .clickable(interactionSource = remember { MutableInteractionSource() }, indication = null) {
                    search.close()
                    gallery?.refreshListsIfStale()
                    focus.clearFocus()
                },
        )
        Surface(
            if (dropdown) {
                // Under the field (or risen over it while typing on a short
                // window), as wide as it (320 at least).
                Modifier.dropdownPlace(dropdownOffset, riseTo.takeIf { keyboardUp })
                    .width(dropdownWidth.coerceAtLeast(320.dp).coerceAtMost(maxWidth))
                    .border(1.dp, colors.outlineVariant, RoundedCornerShape(16.dp))
            } else Modifier.fillMaxWidth(),
            shape = if (dropdown) RoundedCornerShape(16.dp) else RoundedCornerShape(bottomStart = 16.dp, bottomEnd = 16.dp),
            color = colors.surfaceContainer, tonalElevation = 3.dp, shadowElevation = 8.dp,
        ) {
            LazyColumn(Modifier.nestedScroll(keyboardAwayOnDrag), state = list, contentPadding = PaddingValues(top = 4.dp, bottom = 8.dp)) {
                // Keyed by the English name, as `order` has them.
                fun section(key: String) = item(key = "h:$key") { SectionHead(headings.getValue(key)) }
                if (smart != null && smartFirst) item(key = "smart") { SmartRow(smart, smart.key == active) { choose(smart) } }
                if (tags.isNotEmpty()) {
                    section("Things") // i18n-ignore: the list's key for the heading, not shown
                    items(tags, key = { it.key }) { o ->
                        OptionRow(o.key == active, { choose(o) }) {
                            RowIcon(SearchIcons.Tag)
                            Text(marked(o.tag, o.span), style = MaterialTheme.typography.bodyLarge, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                        }
                    }
                }
                if (people.isNotEmpty()) {
                    section("People") // i18n-ignore: the list's key for the heading, not shown
                    items(people, key = { it.key }) { o ->
                        val on = st?.selectedPeople?.contains(o.person.id) == true
                        OptionRow(o.key == active, { choose(o) }) {
                            Box(if (on) Modifier.border(2.dp, colors.primary, CircleShape).padding(2.dp) else Modifier) { PersonPic(o.person, 36) }
                            Column(Modifier.weight(1f)) {
                                Text(marked(personLabel(o.person), o.span), style = MaterialTheme.typography.bodyLarge, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                Text(S.appPhotosPeoplePhotoCount(o.person.faceCount).resolve(), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant, maxLines = 1)
                            }
                            if (on) Icon(SearchIcons.Check, inSearch, Modifier.size(20.dp), tint = colors.primary)
                        }
                    }
                }
                if (smart != null && !smartFirst) item(key = "smart") { SmartRow(smart, smart.key == active) { choose(smart) } }
                if (docs != null && docsFirst) item(key = "docs") { DocsRow(docs, docs.key == active) { choose(docs) } }
                if (files.isNotEmpty()) {
                    section("Files") // i18n-ignore: the list's key for the heading, not shown
                    items(files, key = { it.key }) { o ->
                        OptionRow(o.key == active, { choose(o) }) {
                            val folder = o.kind == FileKind.FOLDER
                            Box(
                                Modifier.size(36.dp).clip(RoundedCornerShape(8.dp)).background(colors.onSurface.copy(alpha = 0.06f)),
                                contentAlignment = Alignment.Center,
                            ) { Icon(kindIcon(o.kind), null, Modifier.size(22.dp), tint = if (folder) colors.primary else colors.onSurface) }
                            Column(Modifier.weight(1f)) {
                                Text(marked(o.parts.name, o.parts.nameSpan), style = MaterialTheme.typography.bodyLarge, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                // Long folders lose their start, not the end nearest the file.
                                Text(
                                    marked(o.parts.dir, o.parts.dirSpan, colors.onSurface), style = MaterialTheme.typography.bodySmall,
                                    color = colors.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.StartEllipsis,
                                )
                            }
                        }
                    }
                }
                if (docs != null && !docsFirst) item(key = "docs") { DocsRow(docs, docs.key == active) { choose(docs) } }
                if (options.options.isEmpty()) item(key = "hint") {
                    Text(
                        hint, style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant,
                        modifier = Modifier.padding(horizontal = 20.dp, vertical = 12.dp),
                    )
                }
            }
        }
    }
}

/**
 * Scrolls as little as it takes to show the item at [index] whole: at the
 * top when it is above, at the foot when below.
 */
private suspend fun LazyListState.reveal(index: Int) {
    val info = layoutInfo
    val end = info.viewportEndOffset - info.afterContentPadding
    val item = info.visibleItemsInfo.firstOrNull { it.index == index }
    when {
        item == null -> {
            val above = index < (info.visibleItemsInfo.firstOrNull()?.index ?: 0)
            scrollToItem(index)
            if (!above) layoutInfo.visibleItemsInfo.firstOrNull { it.index == index }?.let { scrollBy(-(end - it.size - it.offset).toFloat()) }
        }
        item.offset < 0 -> scrollBy(item.offset.toFloat())
        item.offset + item.size > end -> scrollBy((item.offset + item.size - end).toFloat())
    }
}

/** Less room than this under the field, the keyboard up: the dropdown rises (dropdownPlace). */
private val ROOMY = 200.dp

/**
 * The dropdown's place in its box: at [at], under the field, as tall as
 * its rows up to 640dp or the room left down there (the keyboard's already
 * taken out of the box; 120dp at least). With the keyboard up and less
 * than [ROOMY] under the field - a phone turned sideways, where the
 * keyboard takes most of the window - it would sit under the keyboard
 * instead: there it may rise over the top bar, field included, as high as
 * [riseTo], with its foot just above the keyboard, so the matches stay in
 * sight and in reach while typing (the keyboard's strip still shows the
 * word). It rises only as far as its rows need, and goes back under the
 * field with the keyboard.
 */
private fun Modifier.dropdownPlace(at: IntOffset, riseTo: Int?) = layout { measurable, constraints ->
    val gap = 8.dp.roundToPx()
    val below = constraints.maxHeight - at.y - gap
    val top = riseTo?.takeIf { below < ROOMY.roundToPx() }
    val room = if (top != null) constraints.maxHeight - gap - top else below.coerceAtLeast(120.dp.roundToPx())
    val panel = measurable.measure(constraints.copy(minHeight = 0, maxHeight = minOf(640.dp.roundToPx(), room).coerceAtLeast(0)))
    val y = if (top != null) minOf(at.y, constraints.maxHeight - gap - panel.height).coerceAtLeast(top) else at.y
    // Its size within the box's (one taller would be centred on it,
    // shifting it up), the panel itself drawn where it goes.
    layout(constraints.constrainWidth(panel.width), constraints.constrainHeight(panel.height)) { panel.place(at.x, y) }
}

@Composable
private fun SectionHead(title: String) {
    Text(
        title.uppercase(), style = MaterialTheme.typography.labelMedium, fontWeight = FontWeight.SemiBold,
        color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(start = 20.dp, end = 20.dp, top = 10.dp, bottom = 4.dp),
    )
}

@Composable
private fun RowIcon(icon: ImageVector) {
    Box(Modifier.size(36.dp), contentAlignment = Alignment.Center) {
        Icon(icon, null, Modifier.size(22.dp), tint = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

/** One option: the highlighted one (what the Search key takes) shaded. */
@Composable
private fun OptionRow(active: Boolean, onClick: () -> Unit, content: @Composable RowScope.() -> Unit) {
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 8.dp).clip(RoundedCornerShape(10.dp))
            .background(if (active) MaterialTheme.colorScheme.onSurface.copy(alpha = 0.08f) else Color.Transparent)
            .clickable(onClick = onClick).heightIn(min = 52.dp).padding(horizontal = 12.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp), content = content,
    )
}

/** Smart search's row: the photos that best match the words, as a description. */
@Composable
private fun SmartRow(o: SearchOption.Smart, active: Boolean, onClick: () -> Unit) {
    Column(Modifier.padding(top = 4.dp)) {
        OptionRow(active, onClick) {
            Box(Modifier.size(36.dp), contentAlignment = Alignment.Center) {
                Icon(SearchIcons.Smart, null, Modifier.size(22.dp), tint = MaterialTheme.colorScheme.primary)
            }
            Text(
                S.appPhotosSmartSearchSearchFor(o.text).resolve(mapOf("b" to RichTag(SpanStyle(fontWeight = FontWeight.Bold)))),
                style = MaterialTheme.typography.bodyLarge, maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f),
            )
        }
    }
}

@Composable
private fun DocsRow(o: SearchOption.Docs, active: Boolean, onClick: () -> Unit) {
    Column(Modifier.padding(top = 4.dp)) {
        OptionRow(active, onClick) {
            RowIcon(SearchIcons.DocSearch)
            Text(
                S.appPhotosSearchDocuments(o.text).resolve(mapOf("b" to RichTag(SpanStyle(fontWeight = FontWeight.Bold)))),
                // Two lines: what was typed stays readable (French cut even
                // a two-letter word at 360 dp).
                style = MaterialTheme.typography.bodyLarge, maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f),
            )
        }
    }
}
