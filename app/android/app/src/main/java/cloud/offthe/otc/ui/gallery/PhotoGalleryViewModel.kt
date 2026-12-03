// SPDX-License-Identifier: AGPL-3.0-or-later
package cloud.offthe.otc.ui.gallery

import android.app.ActivityManager
import android.content.ContentValues
import android.content.Context
import android.graphics.Bitmap
import android.provider.MediaStore
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import cloud.offthe.otc.OTCApp
import cloud.offthe.otc.data.FaceRecognition
import cloud.offthe.otc.data.PlacesSupport
import cloud.offthe.otc.data.SmartSearchSupport
import cloud.offthe.otc.i18n.appPhotosSmartSearchFailed
import cloud.offthe.otc.i18n.appPhotosViewerFavouriteFailed
import cloud.offthe.otc.ui.settings.deviceOr
import cloud.offthe.otc.data.ImagesChanged
import cloud.offthe.otc.net.ChunkedDownload
import cloud.offthe.otc.net.ErrorCodes
import cloud.offthe.otc.net.MediaStream
import cloud.offthe.otc.net.NetworkWatch
import cloud.offthe.otc.net.OTCConnection
import cloud.offthe.otc.net.WSClient
import cloud.offthe.otc.net.Wake
import cloud.offthe.otc.net.byteSize
import cloud.offthe.otc.net.retryWaitMs
import cloud.offthe.otc.net.sleepOrWake
import cloud.offthe.otc.proto.AddToImageGroup
import cloud.offthe.otc.proto.CreateImageGroup
import cloud.offthe.otc.proto.CompressResult
import cloud.offthe.otc.proto.DelFile
import cloud.offthe.otc.proto.DeleteImageGroup
import cloud.offthe.otc.proto.FileExifInfo
import cloud.offthe.otc.proto.GetFavourites
import cloud.offthe.otc.proto.GetEditState
import cloud.offthe.otc.proto.GetFile
import cloud.offthe.otc.proto.GetFileInfo
import cloud.offthe.otc.proto.GetPhotoNote
import cloud.offthe.otc.proto.GetPhotoFaces
import cloud.offthe.otc.proto.GetTags
import cloud.offthe.otc.proto.GetThumbnails
import cloud.offthe.otc.proto.ImageGroup
import cloud.offthe.otc.proto.ListImageGroups
import cloud.offthe.otc.proto.ListPeople
import cloud.offthe.otc.proto.Person
import cloud.offthe.otc.proto.PhotoFace
import cloud.offthe.otc.proto.PlaceArea
import cloud.offthe.otc.proto.RemoveFromImageGroup
import cloud.offthe.otc.proto.RemoveFromPerson
import cloud.offthe.otc.proto.RenameImageGroup
import cloud.offthe.otc.proto.ReqEnvelope
import cloud.offthe.otc.proto.ReqPhotoDateBuckets
import cloud.offthe.otc.proto.RespEnvelope
import cloud.offthe.otc.proto.SearchPhotos
import cloud.offthe.otc.proto.SetFavourite
import cloud.offthe.otc.proto.SetPhotoNote
import cloud.offthe.otc.proto.SetPersonCover
import cloud.offthe.otc.proto.PhotoRating
import cloud.offthe.otc.proto.SetImageGroupRating
import cloud.offthe.otc.i18n.appPhotosRatingNeedsUpdate
import cloud.offthe.otc.i18n.appPhotosRatingTurnedOn
import cloud.offthe.otc.proto.ShareFilesLink
import cloud.offthe.otc.ui.common.TempFiles
import cloud.offthe.otc.ui.common.DeviceNeedsUpdate
import cloud.offthe.otc.ui.common.DragSelection
import cloud.offthe.otc.ui.common.deviceNeedsUpdate
import cloud.offthe.otc.ui.common.keysView
import cloud.offthe.otc.ui.common.LoadProblem
import cloud.offthe.otc.ui.common.SelectionActionTask
import cloud.offthe.otc.ui.common.backOnline
import cloud.offthe.otc.ui.common.loadProblem
import cloud.offthe.otc.ui.common.Share
import cloud.offthe.otc.ui.common.FIRST_PAGE_LIMIT_WITHOUT_THUMBS
import cloud.offthe.otc.ui.common.FullPhotoStore
import cloud.offthe.otc.ui.common.GridThumbFetcher
import cloud.offthe.otc.ui.common.GridThumbStore
import cloud.offthe.otc.ui.common.NEXT_PAGE_LIMIT_WITHOUT_THUMBS
import cloud.offthe.otc.ui.common.TILES_KIND
import cloud.offthe.otc.ui.common.ThumbStore
import cloud.offthe.otc.ui.common.decodeBitmap
import cloud.offthe.otc.ui.common.land
import com.google.protobuf.Timestamp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File
import java.time.ZoneId
import cloud.offthe.otc.proto.File as PbFile
import java.util.UUID
import cloud.offthe.otc.i18n.S
import cloud.offthe.otc.i18n.UiText
import cloud.offthe.otc.i18n.appPhotosCollectionsRemoveNeedsUpdate
import cloud.offthe.otc.i18n.appPhotosDownloadUnsupported
import cloud.offthe.otc.i18n.appPhotosEditFailed
import cloud.offthe.otc.i18n.appPhotosEditRevertFailed
import cloud.offthe.otc.i18n.appPhotosEditSavedCopy
import cloud.offthe.otc.i18n.appPhotosNoticeAddFailed
import cloud.offthe.otc.i18n.appPhotosNoticeAdded
import cloud.offthe.otc.i18n.appPhotosNoticeCreateFailed
import cloud.offthe.otc.i18n.appPhotosNoticeCreated
import cloud.offthe.otc.i18n.appPhotosNoticeDeleteCollectionFailed
import cloud.offthe.otc.i18n.appPhotosNoticeDeleteChanged
import cloud.offthe.otc.i18n.appPhotosNoticeDeleteCopyUploadOnly
import cloud.offthe.otc.i18n.appPhotosNoticeDeleteFailed
import cloud.offthe.otc.i18n.appPhotosNoticeNoDownloadLink
import cloud.offthe.otc.i18n.appPhotosNoticeNoShareLink
import cloud.offthe.otc.i18n.appPhotosNoticeNotLoaded
import cloud.offthe.otc.i18n.appPhotosNoticeRemoveFailed
import cloud.offthe.otc.i18n.appPhotosNoticeRemoved
import cloud.offthe.otc.i18n.appPhotosNoticeRenameFailed
import cloud.offthe.otc.i18n.appPhotosNoticeShareFailed
import cloud.offthe.otc.i18n.appPhotosPersonCoverDone
import cloud.offthe.otc.i18n.appPhotosPersonCoverFailed
import cloud.offthe.otc.i18n.appPhotosPersonCoverNeedsUpdate
import cloud.offthe.otc.i18n.appPhotosPersonMoveFailed
import cloud.offthe.otc.i18n.appPhotosPersonMoved
import cloud.offthe.otc.i18n.appPhotosPersonMovedUnnamed
import cloud.offthe.otc.i18n.appPhotosPersonNeedsUpdate
import cloud.offthe.otc.i18n.appPhotosPersonRemoveFailed
import cloud.offthe.otc.i18n.appPhotosPersonRemoveTitle
import cloud.offthe.otc.i18n.appPhotosPersonRemoveTitleUnnamed
import cloud.offthe.otc.i18n.appPhotosPersonRemoved
import cloud.offthe.otc.i18n.appPhotosPersonRemovedUnnamed
import cloud.offthe.otc.i18n.appFilesUnexpectedResponse
import cloud.offthe.otc.R
import cloud.offthe.otc.ui.common.TextIOException
import cloud.offthe.otc.wallpaper.Wallpaper

// SearchPhotos.limit for the request that starts a photo search (no
// token) on a device not known to leave thumbnails out of pages (before
// release 113, which ignores omit_thumbnails and sends them): a small first
// page paints quickly over a slow upload. One known to leave them out gets
// FIRST_PAGE_LIMIT_WITHOUT_THUMBS (GridThumbs.kt), and pages that continue
// the token NEXT_PAGE_LIMIT_WITHOUT_THUMBS - a device before 113 answers at
// most its default, 30, whatever is asked; before release 97 it ignores it.
const val FIRST_PHOTO_PAGE_LIMIT = 12

// How old the tag and people lists may get before a search that ends
// fetches them again.
private const val LISTS_REFRESH_MS = 5 * 60_000L

// How long the first page may take before the grey tiles say it is still
// coming (People's and Collections' SLOW_MS): a first page from Pit over
// the bridge measured up to 70 s.
private const val SLOW_FIRST_PAGE_MS = 10_000L

/**
 * One request to the device. [kind]: what a screen waits on ("page",
 * "tags"...), asked through OTCConnection.ask - [baseMs] for its answer,
 * more after a timeout; null: anything else, with the socket's own time.
 * Tests answer in the device's place.
 */
typealias GalleryRequest = suspend (kind: String?, baseMs: Long, build: (ReqEnvelope.Builder) -> Unit) -> RespEnvelope

// How long a page that came back with nothing new, again and again (a
// device starting the search over each time), waits before the pages are
// asked for again: the usual backoff, but from 10 s up to a minute - each
// round is up to 12 pages.
private const val NO_PROGRESS_FIRST_MS = 10_000L
private const val NO_PROGRESS_MAX_MS = 60_000L

// The viewer's big thumbnails kept (by path), for the items whose
// thumbnail stays on screen: the open one and the last few swiped past.
private const val BIG_THUMBS_KEPT = 4

// How long the viewer stays on a photo shown at full size before its
// neighbours are fetched: a run of quick swipes is past it by then, so only
// the photo it stops on readies them (the web viewer's cRapidStepMs).
private const val NEIGHBOURS_AFTER_MS = 250L

// How many times the viewer asks for the hearts of a photo it stays on
// while no answer comes (1 s doubling to 10 s between): about half a
// minute; then the next photo shown asks again.
private const val FAVOURITES_TRIES = 5

// Port of PhotoGalleryVM (PhotoGallery.swift). Tag chips, the person
// filter (issue #52, AND semantics), image groups (issue #115, which the
// app calls collections), the date scrubber (issue #77), a search
// generation counter that discards stale replies, and the paging that
// keeps asking until a page adds something. Each photo carries its month
// (PhotoMonths.kt), worked out once as its page lands, for the grid's
// month titles.
//
// The same view model also drives the viewer opened from the Files section
// (showFiles): a separate instance holding just that folder's photos and
// videos, with no search or paging.
//
// A page that fails - the first or a later one - is asked again, 1 s
// doubling to 10 s (the web's usePageRetry), at once on a Wake (signed in
// again, a network came up, back in the foreground) or Try again, for as
// long as its search is the current one (searchGeneration). The grid says
// so meanwhile (pageProblem), never a blank page. The lists the search and
// headers use (tags, people, collections, date buckets) are asked again the
// same way until they come.
//
// Pages come without thumbnails (omit_thumbnails, release 113): the tiles
// come from the phone's thumbnail cache (ThumbStore), and what it lacks is
// fetched with GetThumbnails, the tiles on screen first (GridThumbFetcher,
// retried like the pages). A device before 113 sends them in the page: they
// are shown and kept. See GridThumbs.kt.
//
// Grids show small thumbnails (release 111, small_thumbnails): the viewer
// shows an item's small tile only until its full size arrives. Where the
// thumbnail stays on screen - the full size failed or can't be decoded, a
// video couldn't be fetched or played - it asks for the big one
// (GetThumbnails without the flag), again with the same backoff for as long
// as the viewer stays on that item (State.bigThumbs).
class PhotoGalleryViewModel(
    private val deviceId: String,
    private val send: GalleryRequest = { kind, baseMs, build ->
        if (kind == null) OTCConnection.request(build = build) else OTCConnection.ask(kind, baseMs, build)
    },
    // A failed load's wait before it is asked again, cut short by a Wake.
    private val pause: suspend (Long) -> Unit = { sleepOrWake(it) },
    // Whether the phone has a network (NetworkWatch.online).
    private val online: () -> Boolean = { NetworkWatch.online() },
    // Why a load failed, as the grid says it.
    private val problemOf: (RespEnvelope?, Throwable?) -> LoadProblem = { resp, error ->
        loadProblem(resp, error, online(), OTCConnection.statusCode.value)
    },
    // Where the tiles' thumbnails are kept (tests: a cache of their own).
    private val thumbs: GridThumbStore = ThumbStore,
    // Where the viewer's full-size photos are kept for the session (tests: a cache of their own).
    private val fullPhotos: FullPhotoStore = ThumbStore,
    // Where its work runs: the view model's own scope, a test's in tests.
    scope: CoroutineScope? = null,
    // How many sign-ins there have been (OTCConnection.signIns): what a
    // device was found unable to do holds until the next one.
    private val signIns: () -> Int = { OTCConnection.signIns.value },
    // Smart search (SmartSearchSupport): whether the device has it on with
    // its model there, or Text in photos on (searchable) - only then is a
    // text taken and sent -, what turns it off here when a search is told
    // "smart_search_off", and what a search told "smart_search_downloading"
    // does: the model is on its way, the device is asked where it is (the
    // switch stays on).
    private val smartOn: () -> Boolean = { SmartSearchSupport.searchable },
    // The same as it changes: turned off (or the model gone), a text searched for goes.
    private val smartSearchable: kotlinx.coroutines.flow.Flow<Boolean> = SmartSearchSupport.searchableFlow,
    private val smartOff: () -> Unit = { SmartSearchSupport.set(false) },
    private val smartDownloading: suspend () -> Unit = { SmartSearchSupport.modelRequested(); SmartSearchSupport.refresh() },
    // Any refusal of a text: Text in photos, which would have answered it, is off there too.
    private val textRefused: () -> Unit = { SmartSearchSupport.textRefused() },
    // Notes (PhotoNote.kt): whether the device has them (Settings.photo_notes)
    // - only then is a photo's note asked for or written.
    private val notesOn: () -> Boolean = { SmartSearchSupport.photoNotes.value == true },
    // Rating: true the first time it is turned on from this phone (its note says what it does then).
    private val ratingHintFirst: () -> Boolean = { RatingHint.firstTime() },
    // The photos and videos the device accepted to delete, as they were
    // shown: whether to delete them from this phone too is asked
    // (DeletePhoneCopy.kt). Tests listen in its place.
    private val deletedOnDevice: (List<DeletedOnDevice>) -> Unit = { DeletePhoneCopyModel.deleted(it) },
    // The viewer's video at a path: a URL to stream it from (MediaStream,
    // issue #110), null when it is fetched whole instead. Tests: their own.
    private val streamUrl: suspend (path: String) -> String? = { MediaStream.url(forPath = it) },
) : ViewModel(), PeopleStore {
    private val scope: CoroutineScope = scope ?: viewModelScope

    // The tiles' missing thumbnails, fetched a batch at a time; each answer
    // updates State.thumbKeys.
    private val tiles by lazy {
        GridThumbFetcher(this.scope, thumbs, send = { b -> ask(TILES_KIND, OTCConnection.PAGE_TIMEOUT_MS) { it.setReqGetThumbnails(b) } }, pause = pause) { landed ->
            _state.update { st -> st.copy(thumbKeys = st.thumbKeys + landed.mapValues { it.value ?: "" }) }
        }
    }

    // thumbKey: the grid tile's thumbnail in ThumbStore (thumbTileKey) as
    // the page left it, null when there was none yet - State.thumbKeyOf has
    // what was fetched since. preview: an already decoded placeholder
    // (the Files grid's thumbnail), used when there are no thumb bytes.
    // month: "2024-03" in the phone's time zone, null without a date
    // (monthOf) - the Images grid's month titles. created: the photo's
    // date (epoch ms, null without one), for the tile's label (tileLabel).
    // hash: its content's, as the page listed it. copies (issue #201): how
    // many paths on the device hold it (File.copies), null when the device
    // didn't say - then deleting never offers "every copy". up (issue
    // #194): the upward search above a jump brought it, not the downward one.
    // originalHash (photo edit): the photo it is an edit of (File.original_hash),
    // empty when it is none - the viewer offers Revert to Original only then.
    // originalRemoved (Compress): that original's bytes are gone from the
    // device (File.original_removed) - no Revert, and Info says so.
    data class Item(
        val id: String, val path: String, val mime: String, val size: Long, val thumbKey: String?,
        val preview: Bitmap? = null, val month: String? = null, val created: Long? = null, val hash: String = "",
        val copies: Int? = null, val up: Boolean = false, val originalHash: String = "", val originalRemoved: Boolean = false,
    )
    data class DateBucket(val month: String, val count: Int, val start: Int, val end: Int)

    data class State(
        val tags: List<String> = emptyList(),
        val chips: List<String> = emptyList(),
        // Smart search: the description searched for (SearchPhotos.text),
        // with the chips as filters - a chip of its own in the field; null:
        // none. smartReading: the device's last page of it said it is still
        // describing older photos (ListOfFiles.smart_search_reading).
        val smartText: String? = null,
        val smartReading: Boolean = false,
        // Everyone the device found (ListPeople: most photos first), for
        // the search and the People page; peopleLoaded once a list came.
        val allPeople: List<Person> = emptyList(),
        val peopleLoaded: Boolean = false,
        val selectedPeople: List<String> = emptyList(),
        val groups: List<ImageGroup> = emptyList(),
        // A list of collections came (the Collections page's skeleton until then).
        val groupsLoaded: Boolean = false,
        val activeGroup: ImageGroup? = null,
        // Places: a group of the map's photos opened in Images, by its area
        // (SearchPhotos.area, the "Map area" chip) - one more filter on the
        // same search, as a collection is. Set only from the map, so only on
        // a device that answers GetPhotoPlaces.
        val activeArea: PlaceArea? = null,
        // Photo counts per month (issue #77), newest first, for the
        // scrubber, the headers' count and span, the room the last month
        // takes and the grey tiles of a month that hasn't loaded - and
        // whose they are (bucketsKey: the people and the open collection;
        // tags never change them), so a filter's old ones count for
        // nothing until the new ones come (freshBuckets).
        val dateBuckets: List<DateBucket> = emptyList(),
        val bucketsKey: String? = null,
        val scrubFrac: Float? = null,
        // Grey tiles in place of the grid while the scrubber is dragged and
        // until the jump it ends with has its photos, under their month's
        // title (placeholderMonth), so the photos land where they were.
        val placeholderCount: Int? = null,
        val placeholderMonth: String? = null,
        // The month the last jump went to (TalkBack's scrubber names it);
        // null after a search of its own.
        val jumpMonth: String? = null,
        // Counts the jumps whose photos have landed: the grid goes to its top
        // then, the month's title.
        val jumpsLanded: Int = 0,
        // Counts the searches started anew (a filter, a refresh): the grid
        // goes back to its top, as the web's does.
        val searchesStarted: Int = 0,
        val items: List<Item> = emptyList(),
        // The tiles' thumbnails fetched since their page landed (by path; ""
        // when the device has none now): apart from items, so a batch that
        // lands doesn't lay the months out again.
        val thumbKeys: Map<String, String> = emptyMap(),
        val loading: Boolean = false,
        val endReached: Boolean = false,
        // The last page asked for failed, and why (null: none did). It is
        // asked again meanwhile; the grid shows this until a page lands.
        val pageProblem: LoadProblem? = null,
        // The first page has been on its way a while (SLOW_FIRST_PAGE_MS).
        val slowFirstPage: Boolean = false,
        val openIndex: Int? = null,
        // Full-size images by path, kept for the last few opened so the
        // pager can draw the neighbour it slides towards and swiping back
        // doesn't fetch again. hiRes is the open one's (mirrors iOS).
        val hiResImages: Map<String, Bitmap> = emptyMap(),
        // Paths whose full-size image is being fetched: until it arrives
        // the page shows the thumbnail with a "Low res" pill and a spinner;
        // after a failure, the pill alone.
        val hiResLoading: Set<String> = emptySet(),
        // The big thumbnails (JPEG bytes, by path) of items whose thumbnail
        // stays on screen in the viewer: shown instead of the grid's small
        // tile. Never in ThumbStore, which holds the tiles.
        val bigThumbs: Map<String, ByteArray> = emptyMap(),
        // Videos the player couldn't play: their poster stays, saying so.
        val unplayable: Set<String> = emptySet(),
        val videoUrl: String? = null,
        // The alert's text, worded when it shows (the device's words as they
        // came), and its further paragraphs (issue #201: a delete's
        // refusals summed up per kind).
        val alert: UiText? = null,
        val alertMore: List<UiText> = emptyList(),
        // A request the device is too old for: its "needs an update" dialog.
        val needsUpdate: DeviceNeedsUpdate? = null,
        val preparing: SelectionActionTask? = null,
        val selected: Set<String> = emptySet(),
        val infoOpen: Boolean = false,
        val infoLoading: Boolean = false,
        val infoData: FileExifInfo? = null,
        // Info's People (PhotoFacesInfo.kt): the open photo's or video's
        // faces and people added by hand as GetPhotoFaces listed them; null
        // until they come, and while there is nothing to show (face
        // recognition off, no one in it on a device that adds no one, a
        // device from before).
        val infoFaces: PhotoFacesInfo? = null,
        // Info's Add a person: its list, open over Info (null: closed).
        val infoAdd: InfoAdd? = null,
        // Notes (PhotoNote.kt): each path's note as the device said
        // (GetPhotoNote, asked as its photo shows; "" when it has none) or
        // as it kept the one saved here - held while the viewer is open, so
        // going back to a photo shows its note at once. A path not in it
        // isn't known yet: no note is shown for it, nor written.
        val notes: Map<String, String> = emptyMap(),
        // Info's note being written (null: its field is closed).
        val noteEdit: NoteEdit? = null,
        // Issue #194, after a jump: newer photos are still to come above
        // (the top keeps their room, RoomAbove), one of their pages is on
        // its way, or the last one failed (and is asked again meanwhile).
        // upLanded counts the pages added above: the grid keeps the photos
        // on screen where they were.
        val upOn: Boolean = false,
        val upLoading: Boolean = false,
        val upProblem: LoadProblem? = null,
        val upLanded: Int = 0,
        // Issue #201: the viewer's Save is downloading an original (its spinner).
        val saving: Boolean = false,
        // Save to this phone (SaveToPhone.kt, owner 2026-11-13): what this
        // view model saved in the phone's library - the viewer's Save and
        // the selection's - by SaveToPhone.key: the viewer shows a check
        // mark in Save's place for those. Forgotten with the view model.
        val savedToPhone: Set<String> = emptySet(),
        // The selection being saved to this phone: the one under way of how
        // many (the pill over the bar, with Cancel); null when none is.
        val savingToPhone: SaveToPhone.Progress? = null,
        // Favourites, the viewer's heart (owner, 2026-10-31): whether each
        // path's photo is in it, as the device said (GetFavourites, asked as
        // a photo shows, with its neighbours) and as the heart was tapped
        // since; forgotten as the viewer closes. A path not in it isn't
        // known yet: no heart is drawn for it, its room kept.
        val favourites: Map<String, Boolean> = emptyMap(),
        // The device answered unknown_payload (one before Favourites): no
        // heart, nor its room, until the next sign-in.
        val favouritesOff: Boolean = false,
        // The viewer's short note when a heart's change didn't go through:
        // the device's words, else favourite_failed.
        val favouriteNote: UiText? = null,
        // Rating (release 163, Rating.kt): the open collection's Sort by and
        // Show - only while its Rating is on -, and each photo's stars and
        // comment there by path (File.rating as its page brought it, and what
        // was given since): apart from items, so a rating that changes
        // doesn't lay the months out again. ratingBusy: its Rating is being
        // turned on or off.
        val ratingSort: RatingSort = RatingSort.DATE,
        val ratingShow: RatingShow = RatingShow.ALL,
        val ratings: Map<String, PhotoRating> = emptyMap(),
        val ratingBusy: Boolean = false,
        // A note over the grid for a few seconds: Rating turned on; or the
        // selection saved to this phone (SaveToPhone.kt), after a check
        // mark (gridNoteDone) - its further sentences in gridNoteMore, on
        // the same line.
        val gridNote: UiText? = null,
        val gridNoteMore: List<UiText> = emptyList(),
        val gridNoteDone: Boolean = false,
        // The viewer's comment being written (null: none), and its note when
        // the stars or the comment didn't go through.
        val ratingDraft: RatingDraft? = null,
        val ratingNote: UiText? = null,
        // A viewer over a fixed list (Files, the map, a memory's photos): no
        // collection's rating there.
        val fixed: Boolean = false,
        // Photo edit (PhotoEditor.kt): the editor is open over the viewer,
        // for the open photo - or, for a video, the cut screen
        // (VideoEditor.kt); what is on its way to the device (Saving…,
        // Reverting…); why the editor's Save didn't go through, shown in the
        // editor (the device's words, else edit.failed); and the viewer's
        // short note once a copy is saved.
        val editing: Boolean = false,
        val editBusy: EditBusy? = null,
        val editError: UiText? = null,
        val editNote: UiText? = null,
    ) {
        /** The open collection has Rating on: its tiles show their stars, its viewer rates. */
        val rates: Boolean get() = RatingRules.rates(activeGroup)
        /** Rating: sorted or filtered by the stars - ranked, as a tag search. */
        val ratingRanked: Boolean get() = RatingRules.ranked(activeGroup, ratingSort, ratingShow)
        /** The viewer shows the stars and the comment box: inside a collection with Rating on, never a fixed list's. */
        val viewerRates: Boolean get() = rates && !fixed
        /** A tag search, a Smart search's text, and a rated collection sorted or filtered by the stars are ranked: no month titles, no scrubber (the web's isDateOrdered). */
        val dateOrdered get() = chips.isEmpty() && smartText == null && !ratingRanked
        /**
         * The one person whose photos Images shows - a face opened from
         * People, or one person in the search, tags or a collection with
         * them or not - whom Not this person and Someone else… take photos
         * off. Null with nobody or several (and in the Files viewer).
         */
        val personShown: String? get() = selectedPeople.singleOrNull()
        /** [personShown] as the people's list has them (null: not listed, or none). */
        val personShownListed: Person? get() = personShown?.let { id -> allPeople.firstOrNull { it.id == id } }
        /** Whose date buckets this filter needs: null when it has none (a tag search). */
        val bucketsKeyNow: String? get() = if (dateOrdered) bucketsKeyOf(selectedPeople, activeGroup?.id ?: "", activeArea) else null
        /** What the map shows: the search as the grid has it, but the map's own area. */
        val placesFilter: PlacesFilter get() = PlacesFilter(chips, selectedPeople, activeGroup?.id ?: "")
        val bucketsFresh get() = bucketsKeyNow != null && bucketsKey == bucketsKeyNow
        val freshBuckets: List<DateBucket> get() = if (bucketsFresh) dateBuckets else emptyList()
        val totalPhotos get() = freshBuckets.lastOrNull()?.end ?: 0
        val showScrubber get() = dateOrdered && freshBuckets.isNotEmpty()
        val yearTicks: List<Pair<String, Float>> get() {
            if (totalPhotos <= 0) return emptyList()
            val out = mutableListOf<Pair<String, Float>>()
            var last = ""
            for (b in freshBuckets) {
                val y = b.month.take(4)
                if (y != last) { out += y to b.start.toFloat() / totalPhotos; last = y }
            }
            return out
        }
        val hiRes: Bitmap? get() = openIndex?.let { items.getOrNull(it) }?.let { hiResImages[it.path] }
        val scrubTarget: DateBucket? get() = scrubFrac?.let { scrubBucketAt(freshBuckets, it) }
        /** What the grid's place shows now (galleryBody). */
        val body: GalleryBody get() = galleryBody(this)
        /** A failed page is being asked for again (Try again's "Trying…"). */
        val retrying: Boolean get() = pageProblem != null && loading
        /** [item]'s tile key now: fetched since, or as its page left it; null while it has none. */
        fun thumbKeyOf(item: Item): String? {
            val k = thumbKeys[item.path] ?: return item.thumbKey
            return k.ifEmpty { null }
        }
    }

    private val _state = MutableStateFlow(State())
    val state: StateFlow<State> = _state

    /** The map's places (PlacesModel.kt): one for the session, so the map comes back where it was left. */
    val places: PlacesModel by lazy {
        PlacesModel(
            this.scope,
            request = { r -> ask("places", OTCConnection.LIST_TIMEOUT_MS) { it.setReqGetPhotoPlaces(r) } },
            thumbs = thumbs,
            sendThumbs = { b -> ask(TILES_KIND, OTCConnection.PAGE_TIMEOUT_MS) { it.setReqGetThumbnails(b) } },
            pause = pause,
        )
    }
    /** On this day (MemoriesModel.kt): one for the session, so the Day/Week/Month picked stays. */
    val memories: MemoriesModel by lazy {
        MemoriesModel(
            this.scope,
            getMemories = { r -> ask("memories", OTCConnection.LIST_TIMEOUT_MS) { it.setReqGetMemories(r) } },
            hideMemory = { r -> call { it.setReqHideMemory(r) } },
            bigThumbAsk = { path ->
                ask("thumbnail", OTCConnection.LIST_TIMEOUT_MS) { it.setReqGetThumbnails(GetThumbnails.newBuilder().addPaths(path).setSmallThumbnails(false)) }
            },
            thumbs = thumbs,
            sendThumbs = { b -> ask(TILES_KIND, OTCConnection.PAGE_TIMEOUT_MS) { it.setReqGetThumbnails(b) } },
            pause = pause,
        )
    }
    private var token: String? = null
    private var searchGeneration = 0
    // A jump's cutoff (epoch ms), for the search it started: a first page
    // asked again starts at that month again, and a page that went on by
    // its token is checked against it (lostCutoff).
    private var jumpBefore: Long? = null
    private var bucketGeneration = 0
    private var bucketJob: Job? = null
    private var searchJob: Job? = null
    // The furthest tile (its index) that asked for more while a page was
    // loading, so the page that lands can honour it.
    private var morePendingAt: Int? = null
    private val maxPagesWithoutProgress = 12
    // A page asked for by scrolling or a retry: the view model's, so a tile
    // scrolled away (whose effect asked) never cancels a page on its way.
    private var pageJob: Job? = null
    // A failed page's wait before it is asked again, and how many failed in
    // a row (the wait doubles with each).
    private var retryJob: Job? = null
    private var pageFailures = 0
    // The first page's "still waiting" timer (SLOW_FIRST_PAGE_MS).
    private var slowJob: Job? = null
    // A jump whose first page hasn't landed yet: when it does - asked again
    // after a failure, too - the grid goes to its month's title (jumpsLanded).
    private var jumpLanding = false
    // Files viewer: a fixed list (no search, no paging), and what to do
    // after a delete or an edit there (refresh the folder listing).
    private var fixedList = false
    private var onDeleted: (() -> Unit)? = null

    // Issue #194: each search's own `have` - the photos the downward search
    // (the one every grid has) delivered, less those deleted since - and,
    // after a jump, the upward one's cursor: its token, its `have`, whether
    // it reached the newest photo, and its page's retry. Never mixed: the
    // device takes a token of the other direction for one it doesn't hold.
    private var downHave = 0
    private var upToken = ""
    private var upHave = 0
    private var upEnd = true
    // The person scrolled up since the jump (scrolledUp): from then on, the
    // rows near the top ask for the newer photos. Never at the jump itself,
    // which lands at the top: a new upward search costs the device a
    // whole-library query.
    private var upArmed = false
    private var upJob: Job? = null
    private var upRetryJob: Job? = null
    private var upFailures = 0
    // The sign-in (signIns) at which the device answered newer_than with an
    // ordinary page (a device before #194): no upward search until the next.
    private var newerUnsupportedAt: Int? = null

    /** Files section: view [items] (a folder's photos and videos, in its order) starting at [startAt]. */
    fun showFiles(items: List<Item>, startAt: Int, onDeleted: () -> Unit) {
        fixedList = true
        this.onDeleted = onDeleted
        pickedAway = emptyMap()
        searchJob?.cancel()
        searchGeneration += 1
        stopPageRetry()
        resetCursors(jump = false)
        tiles.reset()
        undecodable.clear()
        token = null
        _state.update {
            it.copy(items = items, thumbKeys = emptyMap(), endReached = true, loading = false, selected = emptySet(), pageProblem = null, slowFirstPage = false,
                upOn = false, upLoading = false, upProblem = null, fixed = true)
        }
        open(startAt)
    }

    /**
     * Issue #194: a new search or a jump - both searches' counts and the
     * upward cursor start over; only a jump in date order, on a device not
     * found unable since this sign-in, has newer photos to bring above.
     */
    private fun resetCursors(jump: Boolean) {
        downHave = 0
        upToken = ""
        upHave = 0
        upArmed = false
        upFailures = 0
        upJob?.cancel()
        upJob = null
        upRetryJob?.cancel()
        upRetryJob = null
        upEnd = !(jump && !fixedList && _state.value.dateOrdered && newerUnsupportedAt != signIns())
    }

    // The first page goes out at once: the tags and people come alongside,
    // not ahead of it (a slow or lost answer to either used to hold the
    // photos back, on a blank page).
    fun onAppearInitial() = scope.launch {
        watchThumbnailClears()
        watchFaceRecognition()
        watchPlaces()
        watchImagesChanged()
        watchWake()
        listsAsked = true
        thumbs.warmUp()
        restartSearch()
        launch { loadTags() }
        // Not while face recognition is off (as iOS): nobody to offer. Turned
        // on later, watchFaceRecognition asks.
        launch { if (FaceRecognition.enabled.value != false) loadPeople() }
    }

    // The search in the wide layout's top bar (MainView) works from any
    // section, before Images was ever opened: its tags and people are
    // fetched once for it then. Images' own first appearance fetches them
    // too, with its photos.
    private var listsAsked = false
    fun loadListsOnce() {
        if (listsAsked) return
        listsAsked = true
        watchFaceRecognition()
        watchPlaces()
        watchImagesChanged()
        scope.launch {
            loadTags()
            if (FaceRecognition.enabled.value == true) loadPeople()
        }
    }

    /**
     * Images picked in the wide layout's menu: the whole library, as the
     * web's menu does (photoFilter.showAll) - whatever was searched for, and
     * an open collection, are left. Nothing to leave, nothing reloads.
     */
    fun showAll() {
        val st = _state.value
        if (st.chips.isEmpty() && st.selectedPeople.isEmpty() && st.activeGroup == null && st.activeArea == null && st.smartText == null) return
        _state.update { it.copy(chips = emptyList(), selectedPeople = emptyList(), activeGroup = null, activeArea = null, smartText = null, smartReading = false) }
        restartSearch()
    }

    // ---- Places' map area ----

    /** A group of the map's photos too close together to split, in the grid: the search as it was, narrowed to their area. */
    fun showArea(area: PlaceArea) {
        _state.update { it.copy(activeArea = area) }
        restartSearch()
    }

    /** The Map area chip's x: every place's photos again. */
    fun leaveArea() {
        if (_state.value.activeArea == null) return
        _state.update { it.copy(activeArea = null) }
        restartSearch()
    }

    // Places shows only while the device says it is on (PlacesSupport):
    // turned off - here, on another app, or a device without it - the area
    // filter goes (the device would ignore it) and so does what the map
    // held. Started once, by the Images grid or the wide top bar's search.
    private var watchingPlaces = false
    private fun watchPlaces() {
        if (watchingPlaces) return
        watchingPlaces = true
        // Smart search likewise: turned off (or its model gone), a text searched for goes.
        scope.launch { smartSearchable.collect { on -> if (!on) clearText() } }
        scope.launch {
            PlacesSupport.enabled.collect { on ->
                if (on == true) return@collect
                leaveArea()
                places.clear()
            }
        }
    }

    // People in the search exist only while face recognition is on
    // (FaceRecognition): turned on, the people are fetched; turned off,
    // nobody is searched for any more. Started once, by the Images grid
    // (not the Files viewer's instance).
    private var watchingFaces = false
    private fun watchFaceRecognition() {
        if (watchingFaces) return
        watchingFaces = true
        scope.launch {
            var was = FaceRecognition.enabled.value
            FaceRecognition.enabled.collect { on ->
                if (on == was) return@collect
                was = on
                if (on == true) { loadPeople(); listsFetchedAt = System.currentTimeMillis() }
                if (on == false && _state.value.selectedPeople.isNotEmpty()) {
                    _state.update { it.copy(selectedPeople = emptyList()) }
                    restartSearch()
                }
            }
        }
    }

    // Issue #192: a folder kept out of Images, or shown there again
    // (Files, ImagesChanged), changes what is here: its photos leave or come
    // back, their tags and faces are deleted (or found again later), an
    // unnamed person left with no face goes and the collections' counts
    // and covers change. The search starts over, and the tags, the people
    // (a person searched for who has gone stops being searched for, as
    // after deleting them in People) and the collections are asked for
    // again. Started once, by the Images grid or the wide top bar's search
    // (not the Files viewer's instance).
    private var watchingImages = false
    private fun watchImagesChanged() {
        if (watchingImages) return
        watchingImages = true
        scope.launch {
            var seen = ImagesChanged.generation.value
            ImagesChanged.generation.collect { g ->
                if (g == seen) return@collect
                seen = g
                imagesChanged()
            }
        }
    }

    // Settings' Clear thumbnail cache: the viewer's big thumbnails and the
    // tiles marked as having none go too (asked for again as they show).
    private var watchingClears = false
    internal fun watchThumbnailClears() {
        if (watchingClears) return
        watchingClears = true
        scope.launch {
            var seen = thumbs.clears.value
            thumbs.clears.collect { n ->
                if (n == seen) return@collect
                seen = n
                tiles.forgetNone()
                undecodable.clear()
                _state.update { st -> st.copy(bigThumbs = emptyMap(), thumbKeys = st.thumbKeys.filterValues { it.isNotEmpty() }) }
            }
        }
    }

    // Signed in again, a network came up, back in the foreground (Wake): a
    // page that failed is asked for at once (the lists' waits are cut short
    // by sleepOrWake). Started once, by the Images grid.
    private var watchingWake = false
    private fun watchWake() {
        if (watchingWake) return
        watchingWake = true
        scope.launch {
            var seen = Wake.count.value
            Wake.count.collect { n ->
                if (n == seen) return@collect
                seen = n
                wake()
            }
        }
    }

    /** A Wake: a page that failed is asked for again now, not at the end of its wait. */
    internal fun wake() {
        if (_state.value.pageProblem != null) retryPage()
        if (_state.value.upProblem != null) retryUp()
    }

    // The phone is online again: "This phone is offline" no longer says
    // why, while the page is asked for again - the neutral line instead
    // (it stayed up for as long as the page then took).
    private fun backOnline() {
        if (_state.value.pageProblem != LoadProblem.OFFLINE) return
        val on = online()
        _state.update { it.copy(pageProblem = it.pageProblem?.backOnline(on)) }
    }

    private fun imagesChanged() {
        listsFetchedAt = System.currentTimeMillis()
        restartSearch()
        // The map's places hold what left Images.
        places.libraryChanged()
        scope.launch {
            loadTags()
            if (FaceRecognition.enabled.value == true && loadPeople()) {
                val ids = _state.value.allPeople.map { it.id }.toSet()
                forgetPeople(_state.value.selectedPeople.filter { it !in ids }.toSet())
            }
        }
        if (_state.value.groupsLoaded || _state.value.activeGroup != null) scope.launch { loadGroups() }
    }

    // New photos bring new tags and faces. The lists are fetched again when
    // a search ends, if the last time was a while ago: current for the next
    // one, and nothing moves under the finger while picking.
    private var listsFetchedAt = System.currentTimeMillis()
    fun refreshListsIfStale() {
        if (System.currentTimeMillis() - listsFetchedAt < LISTS_REFRESH_MS) return
        listsFetchedAt = System.currentTimeMillis()
        scope.launch {
            loadTags()
            if (FaceRecognition.enabled.value == true) loadPeople()
        }
    }

    /** The search field's clear button: tags and people go, an open collection stays. */
    fun clearSearch() {
        val st = _state.value
        if (st.chips.isEmpty() && st.selectedPeople.isEmpty() && st.smartText == null) return
        _state.update { it.copy(chips = emptyList(), selectedPeople = emptyList(), smartText = null, smartReading = false) }
        restartSearch()
    }

    /**
     * Smart search: the photos that best match [text], described in words,
     * within the chips (SearchPhotos.text) - only while the device has it
     * on, with its model there, or has Text in photos on (release 180),
     * which answers it by the photos' text. A new text replaces the one
     * searched for.
     */
    fun searchText(text: String) {
        val x = text.trim()
        if (x.isEmpty() || !smartOn() || x == _state.value.smartText) return
        _state.update { it.copy(smartText = x, smartReading = false) }
        restartSearch()
    }

    /** The text's chip x: the chips' photos again, by date. */
    fun clearText() {
        if (_state.value.smartText == null) return
        _state.update { it.copy(smartText = null, smartReading = false) }
        restartSearch()
    }

    private fun restartSearch() {
        searchJob?.cancel()
        searchJob = scope.launch { resetAndLoadFirstPage() }
    }

    fun addChip(t: String) {
        val x = t.trim()
        if (x.isEmpty() || x in _state.value.chips) return
        _state.update { it.copy(chips = it.chips + x) }
        restartSearch()
    }

    fun removeChip(t: String) {
        _state.update { it.copy(chips = it.chips - t) }
        restartSearch()
    }

    // What the grid and its lists wait on: [baseMs] for the answer, more
    // after a timeout of that kind (OTCConnection.ask, Patience).
    private suspend fun ask(kind: String, baseMs: Long, build: (ReqEnvelope.Builder) -> Unit): RespEnvelope =
        send(kind, baseMs, build)

    // Anything else (a rename, a delete, the full-size photo): the socket's own time.
    private suspend fun call(build: (ReqEnvelope.Builder) -> Unit): RespEnvelope =
        send(null, WSClient.DEFAULT_TIMEOUT_MS, build)

    // The lists the search and the headers use: one that failed is asked
    // again in the background, 1 s doubling to 10 s and at once on a Wake,
    // until it comes or is no longer [wanted] - one loop per list at a time.
    private val listRetries = HashMap<String, Job>()
    private fun keepAsking(list: String, wanted: () -> Boolean = { true }, load: suspend () -> Boolean) {
        if (listRetries[list]?.isActive == true) return
        listRetries[list] = scope.launch { retryWithBackoff(stillWanted = wanted, sleep = pause, waitFirst = true, attempt = load) }
    }

    private suspend fun loadTags() {
        if (!loadTagsOnce()) keepAsking("tags") { loadTagsOnce() }
    }

    private suspend fun loadTagsOnce(): Boolean {
        try {
            val resp = ask("tags", OTCConnection.LIST_TIMEOUT_MS) { it.setReqGetTags(GetTags.getDefaultInstance()) }
            if (resp.payloadCase == RespEnvelope.PayloadCase.RESP_TAGS_LIST) {
                _state.update { it.copy(tags = resp.respTagsList.tagsList) }
                listsFetchedAt = System.currentTimeMillis()
                return true
            }
            // A device without it: nothing to ask again.
            if (resp.isUnknownPayload()) return true
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {}
        return false
    }

    /** The date buckets of the filter as it is now: a load of its own, in place of any still going. */
    private fun reloadDateBuckets() {
        bucketJob?.cancel()
        bucketJob = scope.launch { loadDateBuckets() }
    }

    // A load that failed is asked again, 1 s doubling to 10 s (the web's
    // usePageRetry), for as long as it is still this filter's: the headers'
    // count and span, the scrubber and the last month's room all wait on it.
    // A filter changed meanwhile has asked for its own.
    private suspend fun loadDateBuckets() {
        val gen = ++bucketGeneration
        val st = _state.value
        val key = st.bucketsKeyNow ?: run { _state.update { it.copy(dateBuckets = emptyList(), bucketsKey = null) }; return }
        val people = st.selectedPeople
        val group = st.activeGroup?.id ?: ""
        val area = st.activeArea
        retryWithBackoff(stillWanted = { gen == bucketGeneration && _state.value.bucketsKeyNow == key }, sleep = pause) {
            loadDateBucketsOnce(people, group, area, key, gen)
        }
    }

    /** One ask for the buckets: false when it failed and is worth asking again. */
    private suspend fun loadDateBucketsOnce(people: List<String>, group: String, area: PlaceArea?, key: String, gen: Int): Boolean {
        val resp = try {
            ask("buckets", OTCConnection.LIST_TIMEOUT_MS) {
                val b = ReqPhotoDateBuckets.newBuilder().addAllPersonIds(people).setGroupId(group).setIncludeVideos(true)
                // Places' map area.
                if (area != null) b.area = area
                it.setReqPhotoDateBuckets(b)
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) { return false }
        // A newer filter asked for its own meanwhile: nothing left to do here.
        if (gen != bucketGeneration) return true
        // A device without them: no scrubber, no counts in the headers, and
        // nothing to ask again.
        if (resp.isUnknownPayload()) { _state.update { it.copy(dateBuckets = emptyList(), bucketsKey = key) }; return true }
        if (resp.payloadCase != RespEnvelope.PayloadCase.RESP_PHOTO_DATE_BUCKETS) return false
        var cum = 0
        val buckets = resp.respPhotoDateBuckets.bucketsList.map { pb -> val s = cum; cum += pb.count; DateBucket(pb.month, pb.count, s, cum) }
        _state.update { it.copy(dateBuckets = buckets, bucketsKey = key) }
        return true
    }

    fun setScrubFrac(f: Float?) = _state.update { it.copy(scrubFrac = f) }

    /**
     * While the scrubber is dragged: the month under it as grey tiles under
     * its title - no request, the count comes from the buckets already
     * loaded (at most [MAX_PLACEHOLDERS]); null puts the photos back.
     */
    fun previewMonth(bucket: DateBucket?) = _state.update {
        if (bucket == null) it.copy(placeholderCount = null, placeholderMonth = null)
        else it.copy(placeholderCount = minOf(bucket.count, MAX_PLACEHOLDERS), placeholderMonth = bucket.month)
    }

    fun jumpToDate(month: String) {
        // Not a month (the device's "No date" bucket has its own cutoff): no
        // jump, the photos as they were - never grey tiles left standing.
        val before = jumpCutoffMs(month, ZoneId.systemDefault()) ?: run { previewMonth(null); return }
        _state.update { it.copy(jumpMonth = month) }
        searchJob?.cancel()
        searchJob = scope.launch { performJump(before) }
    }

    /**
     * TalkBack's swipe up ([newer]) or down on the scrubber: the next
     * month's photos at once, as a scrub let go there. It had nothing for
     * TalkBack at all: a big library was a page at a time.
     */
    fun scrubStep(newer: Boolean) {
        val st = _state.value
        val target = scrubStepBucket(st.freshBuckets, scrubberMonth(st.freshBuckets, st.jumpMonth), newer) ?: return
        previewMonth(target)
        jumpToDate(target.month)
    }

    // A fresh search like a filter change, anchored at `before` (the last
    // instant of the month, jumpCutoffMs). The grey tiles go once this
    // search is done, unless a newer one took over or a new drag has its
    // own. The selection stays, as on the web: picking photos from two
    // dates is what the scrubber is for.
    //
    // A first page that fails takes the grey tiles away for the grid's
    // "Couldn't load your photos" (as the web's jump does), and is asked
    // again from the same month (jumpBefore); when it lands, the grid goes
    // to that month's title (jumpLanding).
    private suspend fun performJump(before: Long) {
        searchGeneration += 1
        val mine = searchGeneration
        stopPageRetry()
        token = ""
        jumpBefore = before
        jumpLanding = true
        morePendingAt = null
        // Issue #194: the photos newer than the jump come above it, asked
        // for only once the person scrolls up to them (loadNewerIfNeeded).
        resetCursors(jump = true)
        tiles.reset()
        undecodable.clear()
        keepPicks()
        _state.update {
            it.copy(loading = false, endReached = false, items = emptyList(), thumbKeys = emptyMap(), pageProblem = null, slowFirstPage = false,
                upOn = !upEnd, upLoading = false, upProblem = null)
        }
        watchSlowFirstPage(mine)
        fetchUntilProgress()
        if (mine == searchGeneration && _state.value.scrubFrac == null) _state.update { it.copy(placeholderCount = null, placeholderMonth = null) }
    }

    /**
     * The people, asked again: true once the device's list is in. One that
     * failed keeps being asked in the background while face recognition
     * isn't off (People's page shows its own "Couldn't load people" until).
     */
    override suspend fun loadPeople(): Boolean {
        if (loadPeopleOnce()) return true
        keepAsking("people", wanted = { FaceRecognition.enabled.value != false }) { loadPeopleOnce() }
        return false
    }

    private suspend fun loadPeopleOnce(): Boolean {
        try {
            // A page of faces: each person comes with their cover.
            val resp = ask("people", OTCConnection.PAGE_TIMEOUT_MS) { it.setReqListPeople(ListPeople.getDefaultInstance()) }
            if (resp.payloadCase == RespEnvelope.PayloadCase.RESP_PEOPLE) {
                _state.update { it.copy(allPeople = resp.respPeople.peopleList, peopleLoaded = true) }
                return true
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {}
        return false
    }

    /**
     * The collections, asked again: true once the device's list is in
     * (groupsLoaded). One that failed keeps being asked in the background:
     * the open collection's header and the Collections page fill in when it
     * comes.
     */
    suspend fun loadGroups(): Boolean {
        if (loadGroupsOnce()) return true
        keepAsking("groups") { loadGroupsOnce() }
        return false
    }

    // Rating: the lists of collections asked for, and the last of them asked
    // before a collection's Rating was turned on or off here - a list asked
    // before that keeps the switch as it is now.
    private var groupsAsked = 0
    private var ratingSetAt = 0

    private suspend fun loadGroupsOnce(): Boolean {
        try {
            val asked = ++groupsAsked
            // Each collection comes with its cover.
            // Their covers as the small thumbnails a grid shows (release 111).
            val resp = ask("groups", OTCConnection.PAGE_TIMEOUT_MS) { it.setReqListImageGroups(ListImageGroups.newBuilder().setSmallThumbnails(true)) }
            if (resp.payloadCase == RespEnvelope.PayloadCase.RESP_IMAGE_GROUPS) {
                var gs = resp.respImageGroups.groupsList
                var turned: Boolean? = null
                var wasRanked = false
                _state.update { st ->
                    val was = st.activeGroup
                    // Turned on or off here since this list was asked for: as it is now.
                    if (was != null && asked <= ratingSetAt) gs = gs.map { if (it.id == was.id && it.rating != was.rating) it.toBuilder().setRating(was.rating).build() else it }
                    val open = was?.let { o -> gs.firstOrNull { it.id == o.id } ?: o }
                    turned = if (was != null && open != null && was.rating != open.rating) open.rating else null
                    wasRanked = st.ratingRanked
                    val off = open?.rating != true
                    st.copy(
                        groups = gs, groupsLoaded = true, activeGroup = open,
                        // Rating turned off (on another app, or its link's last gallery deleted): its order and filter go.
                        ratingSort = if (off) RatingSort.DATE else st.ratingSort, ratingShow = if (off) RatingShow.ALL else st.ratingShow,
                    )
                }
                // The open collection's Rating turned on elsewhere (a gallery
                // shared with rating), or off: its photos again, with their
                // ratings - or without the order and filter that went.
                if (turned == true || (turned == false && wasRanked)) restartSearch()
                // The collection shown as wallpaper: renamed or deleted elsewhere, it follows.
                Wallpaper.collectionsListed(gs)
                return true
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {}
        return false
    }

    /** A collection's photos: a new search, the tags and people gone (the web's openGroup); by date, every photo (Rating's Sort by and Show). */
    fun openGroup(g: ImageGroup) {
        // Another collection's ratings aren't this one's.
        if (_state.value.activeGroup?.id != g.id) ratingSaid.clear()
        _state.update { it.copy(chips = emptyList(), selectedPeople = emptyList(), activeGroup = g, activeArea = null, ratingSort = RatingSort.DATE, ratingShow = RatingShow.ALL) }
        restartSearch()
    }
    fun leaveGroup() { _state.update { it.copy(activeGroup = null) }; restartSearch() }

    // ---- Rating (release 163, Rating.kt) ----

    /**
     * The collection header's star: the open collection's Rating on or off
     * (SetImageGroupRating). On, its photos are asked for again with their
     * ratings, and the first time from this phone a note says what it does;
     * off, its order and filter go (the ratings are kept by the device, and
     * come back with it). A device from before Rating needs an update; a
     * refusal (the demo) says the device's words, else toggle_failed.
     */
    fun toggleRating() = scope.launch {
        val st = _state.value
        val g = st.activeGroup ?: return@launch
        if (st.ratingBusy) return@launch
        val on = !g.rating
        _state.update { it.copy(ratingBusy = true) }
        try {
            val r = try {
                call { it.setReqSetImageGroupRating(SetImageGroupRating.newBuilder().setId(g.id).setOn(on)) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) { null }
            when (val a = ratingAnswer(r, photo = false)) {
                is RatingAnswer.Kept -> ratingTurned(g.id, on)
                RatingAnswer.NeedsUpdate -> {
                    val ask = deviceNeedsUpdate(S.appPhotosRatingNeedsUpdate()) { build -> call(build) }
                    _state.update { it.copy(needsUpdate = ask) }
                }
                is RatingAnswer.Off -> alert(a.words)
                is RatingAnswer.Refused -> alert(a.words)
            }
        } finally { _state.update { it.copy(ratingBusy = false) } }
    }

    // The device turned collection [id]'s Rating [on] (toggleRating).
    private fun ratingTurned(id: String, on: Boolean) {
        ratingSetAt = groupsAsked
        val wasRanked = _state.value.ratingRanked
        _state.update { st ->
            val turn = { g: ImageGroup -> if (g.id == id) g.toBuilder().setRating(on).build() else g }
            st.copy(
                groups = st.groups.map(turn), activeGroup = st.activeGroup?.let(turn),
                ratingSort = if (on) st.ratingSort else RatingSort.DATE, ratingShow = if (on) st.ratingShow else RatingShow.ALL,
            )
        }
        if (_state.value.activeGroup?.id != id) return
        if (on && ratingHintFirst()) gridNote(listOf(S.appPhotosRatingTurnedOn()))
        if (on || wasRanked) restartSearch()
    }

    /** Sort by in a collection with Rating on: by date or by the stars - the photos asked for again in that order. */
    fun setRatingSort(sort: RatingSort) {
        val st = _state.value
        if (!st.rates || st.ratingSort == sort) return
        _state.update { it.copy(ratingSort = sort) }
        restartSearch()
    }

    /** Show in a collection with Rating on: which photos, by their stars - asked for again. */
    fun setRatingShow(show: RatingShow) {
        val st = _state.value
        if (!st.rates || st.ratingShow == show) return
        _state.update { it.copy(ratingShow = show) }
        restartSearch()
    }

    /** The grid's note was shown long enough (or tapped away). */
    fun gridNoteShown() = _state.update { it.copy(gridNote = null, gridNoteMore = emptyList(), gridNoteDone = false) }

    // The grid's note for a few seconds: [text]'s sentences one after the
    // other, [done]: a check mark before them. Nothing to say, no note.
    private fun gridNote(text: List<UiText>, done: Boolean = false) {
        if (text.isEmpty()) return
        _state.update { it.copy(gridNote = text.first(), gridNoteMore = text.drop(1), gridNoteDone = done) }
    }

    /** The viewer's rating note was shown long enough. */
    fun ratingNoteShown() = _state.update { it.copy(ratingNote = null) }

    // The device's ratings by path (File.rating, SetPhotoRating's answers):
    // what a change that didn't go through goes back to. What a photo's
    // stars and comment were last set to while their change is on its way,
    // one SetPhotoRating per photo and collection at a time (the device
    // ends with the last; ratingKey).
    private val ratingSaid = HashMap<String, PhotoRating?>()
    private val ratingWanted = HashMap<String, Pair<Int, String>>()
    private val ratingSends = HashMap<String, Job>()
    private fun ratingKey(groupId: String, path: String) = "$groupId\n$path"
    // A rating given while the viewer was open: a ranked grid is asked for
    // again as it closes (its order or filter may have changed).
    private var ratingsGiven = false

    // A page's ratings, as the device keeps them: shown, and remembered.
    private fun ratingsLanded(files: List<PbFile>) {
        if (files.isEmpty()) return
        val paths = files.mapTo(HashSet()) { it.path }
        val rated = files.filter { it.hasRating() && RatingRules.shows(it.rating) }.associate { it.path to it.rating }
        val group = _state.value.activeGroup?.id ?: ""
        val busy = paths.filterTo(HashSet()) { ratingKey(group, it) in ratingWanted }
        for (p in paths) if (p !in busy) ratingSaid[p] = rated[p]
        _state.update { st ->
            // A change on its way keeps what it shows.
            val keep = st.ratings.filterKeys { it in busy }
            st.copy(ratings = st.ratings - paths + rated + keep)
        }
    }

    /** The open photo's stars, after a tap on the [tapped]th: that many, or none for its own number - with the comment in the box. */
    fun rateOpen(tapped: Int) {
        val st = _state.value
        val item = st.openIndex?.let { st.items.getOrNull(it) } ?: return
        if (!st.viewerRates) return
        val now = st.ratings[item.path]
        val draft = st.ratingDraft?.takeIf { it.path == item.path }?.text
        giveRating(item, RatingRules.stars(now?.stars ?: 0, tapped), draft ?: now?.comment ?: "")
    }

    /** The comment box's text for the photo open (kept as typed until it is saved or the viewer moves on). */
    fun editRatingComment(text: String) {
        val path = openPath() ?: return
        _state.update { it.copy(ratingDraft = RatingDraft(path, RatingRules.fit(text))) }
    }

    /** Save: the comment in the box, with the photo's stars. */
    fun saveRatingComment() {
        val st = _state.value
        val item = st.openIndex?.let { st.items.getOrNull(it) } ?: return
        val draft = st.ratingDraft?.takeIf { it.path == item.path } ?: return
        if (!st.viewerRates) return
        val now = st.ratings[item.path]
        if (!RatingRules.changed(now?.comment ?: "", draft.text)) return
        giveRating(item, now?.stars ?: 0, draft.text)
    }

    /**
     * The viewer moves on from [path], closes, or its comment box closes:
     * a comment written there and not saved is saved now, and the box
     * forgets it.
     */
    private fun leaveRatingDraft(path: String?) {
        val st = _state.value
        val draft = st.ratingDraft ?: return
        if (path != null && draft.path != path) return
        _state.update { it.copy(ratingDraft = null) }
        if (!st.viewerRates) return
        val item = st.items.firstOrNull { it.path == draft.path } ?: return
        val now = st.ratings[item.path]
        if (RatingRules.changed(now?.comment ?: "", draft.text)) giveRating(item, now?.stars ?: 0, draft.text)
    }

    /** The comment box was closed: what was written in it is saved. */
    fun ratingBoxClosed() = leaveRatingDraft(openPath())

    /**
     * [item]'s stars and comment in the open collection: shown at once, on
     * every tile of the photo, then SetPhotoRating (sendRating).
     */
    private fun giveRating(item: Item, stars: Int, comment: String) {
        val st = _state.value
        val g = st.activeGroup?.takeIf { it.rating } ?: return
        val text = RatingRules.comment(comment)
        val paths = samePhoto(st.items, item)
        for (p in paths) if (p !in ratingSaid) ratingSaid[p] = st.ratings[p]
        val key = ratingKey(g.id, item.path)
        ratingWanted[key] = stars to text
        ratingsGiven = true
        val shown = RatingRules.local(stars, text)
        _state.update { s ->
            s.copy(ratings = if (RatingRules.shows(shown)) s.ratings + paths.associateWith { shown } else s.ratings - paths.toSet(), ratingNote = null)
        }
        if (ratingSends[key]?.isActive != true) ratingSends[key] = scope.launch { sendRating(g.id, item.path, paths) }
    }

    /**
     * [path]'s rating to the device, a request at a time, until it holds
     * what was last given ([paths]: every tile of the photo). Kept, the
     * tiles show it as stored (from_link off: the owner's). Refused or
     * unanswered, they go back to what the device last said and the
     * viewer's note says why: "rating_off" (turned off elsewhere: the
     * collections are listed again), "not_in_collection" or the demo's
     * refusal in the device's words, else save_failed; a device from before
     * Rating needs an update.
     */
    private suspend fun sendRating(groupId: String, path: String, paths: List<String>) {
        val key = ratingKey(groupId, path)
        while (true) {
            val (stars, comment) = ratingWanted[key] ?: return
            if (path in ratingSaid && RatingRules.holds(ratingSaid[path], stars, comment)) {
                ratingWanted.remove(key)
                return
            }
            val resp = try {
                call { it.setReqSetPhotoRating(RatingRules.request(groupId, path, stars, comment)) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) { null }
            val answer = ratingAnswer(resp, photo = true)
            // Another collection opened meanwhile: its tiles aren't these.
            val here = { _state.value.activeGroup?.id == groupId }
            if (answer is RatingAnswer.Kept) {
                val kept = answer.rating?.takeIf { RatingRules.shows(it) }
                if (here()) for (p in paths) ratingSaid[p] = kept
                if (ratingWanted[key] == stars to comment) {
                    ratingWanted.remove(key)
                    if (here()) _state.update { s -> s.copy(ratings = if (kept != null) s.ratings + paths.associateWith { kept } else s.ratings - paths.toSet()) }
                    return
                }
                continue
            }
            ratingWanted.remove(key)
            if (here()) _state.update { s ->
                val back = ratingSaid[path]
                s.copy(ratings = if (back != null) s.ratings + paths.associateWith { back } else s.ratings - paths.toSet())
            }
            when (answer) {
                RatingAnswer.NeedsUpdate -> {
                    val ask = deviceNeedsUpdate(S.appPhotosRatingNeedsUpdate()) { build -> call(build) }
                    _state.update { it.copy(needsUpdate = ask) }
                }
                is RatingAnswer.Off -> {
                    _state.update { it.copy(ratingNote = answer.words) }
                    scope.launch { loadGroups() }
                }
                is RatingAnswer.Refused -> _state.update { it.copy(ratingNote = answer.words) }
                is RatingAnswer.Kept -> {}
            }
            return
        }
    }

    suspend fun renameActiveGroup(newName: String) {
        val g = _state.value.activeGroup ?: return
        val name = newName.trim()
        if (name.isEmpty() || name == g.name) return
        val ok = try {
            val r = call { it.setReqRenameImageGroup(RenameImageGroup.newBuilder().setId(g.id).setName(name)) }
            r.payloadCase == RespEnvelope.PayloadCase.RESP_ACK && r.respAck.ok
        } catch (e: Exception) { false }
        if (!ok) { alert(S.appPhotosNoticeRenameFailed()); return }
        val renamed = g.toBuilder().setName(name).build()
        _state.update { st -> st.copy(activeGroup = renamed, groups = st.groups.map { if (it.id == g.id) renamed else it }) }
        Wallpaper.collectionRenamed(g.id, name)
    }

    suspend fun deleteActiveGroup() {
        val g = _state.value.activeGroup ?: return
        val ok = try {
            val r = call { it.setReqDeleteImageGroup(DeleteImageGroup.newBuilder().setId(g.id)) }
            r.payloadCase == RespEnvelope.PayloadCase.RESP_ACK && r.respAck.ok
        } catch (e: Exception) { false }
        if (!ok) { alert(S.appPhotosNoticeDeleteCollectionFailed()); return }
        _state.update { st -> st.copy(groups = st.groups.filter { it.id != g.id }) }
        // Its wallpaper stops, and the copies on the phone go.
        Wallpaper.collectionDeleted(g.id)
        leaveGroup()
    }

    suspend fun createGroupFromSelection(rawName: String) {
        val name = rawName.trim()
        if (name.isEmpty()) return
        val paths = _state.value.selected.toList()
        try {
            val r = call { it.setReqCreateImageGroup(CreateImageGroup.newBuilder().setName(name).addAllPaths(paths).setSmallThumbnails(true)) }
            if (r.payloadCase != RespEnvelope.PayloadCase.RESP_IMAGE_GROUP) { alert(S.appPhotosNoticeCreateFailed()); return }
            pickedAway = emptyMap()
            // First among the collections, after Favourites (always first).
            _state.update { st ->
                val (favourites, others) = st.groups.partition { it.favourites }
                st.copy(groups = favourites + r.respImageGroup.group + others, selected = emptySet())
            }
            alert(S.appPhotosNoticeCreated(name))
        } catch (e: Exception) { alert(S.appPhotosNoticeCreateFailed()) }
    }

    suspend fun addSelectionToGroup(g: ImageGroup) {
        val paths = _state.value.selected.toList()
        val ok = try {
            val r = call { it.setReqAddToImageGroup(AddToImageGroup.newBuilder().setGroupId(g.id).addAllPaths(paths)) }
            r.payloadCase == RespEnvelope.PayloadCase.RESP_ACK && r.respAck.ok
        } catch (e: Exception) { false }
        if (!ok) { alert(S.appPhotosNoticeAddFailed()); return }
        pickedAway = emptyMap()
        _state.update { it.copy(selected = emptySet()) }
        Wallpaper.collectionChanged(g.id)
        loadGroups()
        if (_state.value.activeGroup?.id == g.id) restartSearch()
        alert(S.appPhotosNoticeAdded(g.name))
    }

    /**
     * Remove from collection: the picked photos out of the open collection -
     * the membership only; they stay on the device and in other collections
     * - and so off its grid, as deleted ones would go (with the months and
     * the collection's count). A member is a photo (issue #201), so every
     * tile of one goes. A device from before the request answers
     * unknown_payload: it needs an update (needsUpdate's dialog).
     */
    fun removeSelectionFromGroup() = scope.launch {
        val st = _state.value
        val g = st.activeGroup ?: return@launch
        val paths = st.selected.toList()
        if (paths.isEmpty() || st.preparing != null) return@launch
        _state.update { it.copy(preparing = SelectionActionTask.UNCOLLECT) }
        try {
            val r = try {
                call { it.setReqRemoveFromImageGroup(RemoveFromImageGroup.newBuilder().setGroupId(g.id).addAllPaths(paths)) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) { null }
            when {
                r != null && r.payloadCase == RespEnvelope.PayloadCase.RESP_ACK && r.respAck.ok -> {
                    val hashes = pickedByPath(st.items, pickedAway, st.selected).values.mapNotNull { it.hash.ifEmpty { null } }.toSet()
                    removeDeleted(paths.toSet() + _state.value.items.filter { it.hash in hashes }.map { it.path }, keepThumbs = true)
                    clearSelection()
                    countsChanged()
                    Wallpaper.collectionChanged(g.id)
                    alert(S.appPhotosNoticeRemoved(g.name))
                }
                r != null && r.error && ErrorCodes.isUnknownPayload(r.errorCode, r.errorMessage) -> {
                    val ask = deviceNeedsUpdate(S.appPhotosCollectionsRemoveNeedsUpdate()) { build -> call(build) }
                    _state.update { it.copy(needsUpdate = ask) }
                }
                else -> alert(S.appPhotosNoticeRemoveFailed())
            }
        } finally { _state.update { it.copy(preparing = null) } }
    }

    fun dismissNeedsUpdate() = _state.update { it.copy(needsUpdate = null) }

    /**
     * "Not this person" ([to] null) or "Someone else…" ([to]: the person
     * picked) on the selection: face recognition filed the picked photos
     * under the person Images shows ([State.personShown]) by mistake (see
     * [takeOffPerson]). Done, the selection is left.
     */
    fun takeSelectionOffPerson(to: Person? = null) = scope.launch {
        val st = _state.value
        val person = st.personShown ?: return@launch
        if (st.selected.isEmpty() || st.preparing != null || to?.id == person) return@launch
        val picked = pickedByPath(st.items, pickedAway, st.selected)
        _state.update { it.copy(preparing = personTask(to)) }
        try {
            if (takeOffPerson(person, st.selected, picked.values, to)) clearSelection()
        } finally { _state.update { it.copy(preparing = null) } }
    }

    /**
     * The viewer's Not this person ([to] null) and Someone else… ([to]: the
     * person picked), for the photo open (see [takeOffPerson]). Done, the
     * viewer moves on to the next photo, or closes after the last, as after
     * a delete.
     */
    fun takeOpenOffPerson(to: Person? = null) = scope.launch {
        val st = _state.value
        val person = st.personShown ?: return@launch
        val item = st.openIndex?.let { st.items.getOrNull(it) } ?: return@launch
        if (st.preparing != null || to?.id == person) return@launch
        _state.update { it.copy(preparing = personTask(to)) }
        try {
            val at = st.items.indexOfFirst { it.id == item.id }
            if (!takeOffPerson(person, setOf(item.path), listOf(item), to)) return@launch
            // Not if it was closed meanwhile.
            if (_state.value.openIndex == null) return@launch
            val left = _state.value.items
            if (left.isEmpty()) closeModal() else open(minOf(at.coerceAtLeast(0), left.size - 1))
        } finally { _state.update { it.copy(preparing = null) } }
    }

    private fun personTask(to: Person?) = if (to == null) SelectionActionTask.NOT_PERSON else SelectionActionTask.MOVE_PERSON

    /**
     * RemoveFromPerson: [items] (by their content's hash) off [person] - the
     * match only, the photos stay - moved to [to], or left matched to no one.
     * True once the device took it: the photos leave the grid at once (every
     * tile of each, with [paths]: picks off the grid too), as photos taken
     * out of a collection do, the months' counts follow, the people are
     * asked again (their counts and covers; the People page asks again as
     * it shows), and the note says how many went, and where. A device from
     * before the request answers unknown_payload: it needs an update
     * (needsUpdate's dialog); anything else is "Couldn't remove/move them".
     */
    private suspend fun takeOffPerson(person: String, paths: Set<String>, items: Collection<Item>, to: Person?): Boolean {
        val hashes = items.mapNotNull { it.hash.ifEmpty { null } }.distinct()
        val failed = if (to == null) S.appPhotosPersonRemoveFailed() else S.appPhotosPersonMoveFailed()
        // Nothing to name them by (no device sends photos without their hash now).
        if (hashes.isEmpty()) { alert(failed); return false }
        val from = _state.value.personShownListed
        val r = try {
            call { it.setReqRemoveFromPerson(removeFromPersonRequest(person, hashes, to?.id)) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) { null }
        when {
            r != null && r.payloadCase == RespEnvelope.PayloadCase.RESP_ACK && r.respAck.ok -> {
                val gone = hashes.toSet()
                removeDeleted(paths + _state.value.items.filter { it.hash in gone }.map { it.path }, keepThumbs = true)
                countsChanged()
                scope.launch { loadPeople() }
                alert(personTakenOffNote(hashes.size, from, to))
                return true
            }
            r != null && r.error && ErrorCodes.isUnknownPayload(r.errorCode, r.errorMessage) -> {
                val ask = deviceNeedsUpdate(S.appPhotosPersonNeedsUpdate()) { build -> call(build) }
                _state.update { it.copy(needsUpdate = ask) }
            }
            else -> alert(failed)
        }
        return false
    }

    /**
     * Use this face on the selection: its one photo ([coverPhoto]: not a
     * video) shows its face of the person Images shows
     * ([State.personShown]) in People from now on (see [setPersonCover]).
     * Done, the selection is left.
     */
    fun useSelectionAsCover() = scope.launch {
        val st = _state.value
        val person = st.personShown ?: return@launch
        val item = coverPhoto(pickedByPath(st.items, pickedAway, st.selected).values) ?: return@launch
        if (st.preparing != null) return@launch
        if (coverTask { setPersonCover(person, hash = item.hash) }) clearSelection()
    }

    /** The viewer's Use this face, for the photo open (not a video): the viewer stays on it. */
    fun useOpenAsCover() = scope.launch {
        val st = _state.value
        val person = st.personShown ?: return@launch
        val item = st.openIndex?.let { st.items.getOrNull(it) } ?: return@launch
        if (st.preparing != null || coverPhoto(listOf(item)) == null) return@launch
        coverTask { setPersonCover(person, hash = item.hash) }
    }

    /**
     * Upload a photo… under [person]'s face at the top of their photos:
     * [jpeg], the crop's square, is their face from now on - a JPEG of at
     * most 256 KB ([personCoverFits]), or nothing is sent.
     */
    fun uploadPersonCover(person: String, jpeg: ByteArray) = scope.launch {
        if (_state.value.preparing != null) return@launch
        if (!personCoverFits(jpeg)) { alert(S.appPhotosPersonCoverFailed()); return@launch }
        coverTask { setPersonCover(person, image = jpeg) }
    }

    /** Choose automatically: [person]'s face is the device's choice again. */
    fun resetPersonCover(person: String) = scope.launch {
        if (_state.value.preparing != null) return@launch
        coverTask { setPersonCover(person) }
    }

    private suspend fun coverTask(block: suspend () -> Boolean): Boolean {
        _state.update { it.copy(preparing = SelectionActionTask.PERSON_COVER) }
        try { return block() } finally { _state.update { it.copy(preparing = null) } }
    }

    /**
     * SetPersonCover for [person]: one of their photos' face ([hash]), a
     * picture of the owner's own ([image]), or neither. True once the
     * device took it: the note says so and the people are asked again, so
     * the face at the top of their photos and in People changes at once. A
     * device from before the request answers unknown_payload: it needs an
     * update (needsUpdate's dialog); anything else is the device's words
     * (its refusal, the demo's), else cover_failed ([personCoverRefusal]).
     */
    private suspend fun setPersonCover(person: String, hash: String? = null, image: ByteArray? = null): Boolean {
        // Nothing to name the photo by (no device sends photos without their hash now).
        if (hash != null && hash.isEmpty()) { alert(S.appPhotosPersonCoverFailed()); return false }
        val r = try {
            call { it.setReqSetPersonCover(personCoverRequest(person, hash, image)) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) { null }
        if (r != null && r.isUnknownPayload()) {
            val ask = deviceNeedsUpdate(S.appPhotosPersonCoverNeedsUpdate()) { build -> call(build) }
            _state.update { it.copy(needsUpdate = ask) }
            return false
        }
        val refused = personCoverRefusal(r)
        if (refused != null) { alert(refused); return false }
        scope.launch { loadPeople() }
        alert(S.appPhotosPersonCoverDone())
        return true
    }

    fun togglePerson(id: String) {
        _state.update { st -> st.copy(selectedPeople = if (id in st.selectedPeople) st.selectedPeople - id else st.selectedPeople + id) }
        restartSearch()
    }

    /** One person's photos, from the People page: a new search (the web's showPerson). */
    fun showPerson(id: String) {
        _state.update { it.copy(chips = emptyList(), selectedPeople = listOf(id), activeGroup = null, activeArea = null) }
        restartSearch()
    }

    /** A name the device took (PeopleView): the search and the chips have it at once. */
    override fun renamePersonLocally(id: String, name: String) {
        _state.update { st -> st.copy(allPeople = st.allPeople.map { if (it.id == id) it.toBuilder().setName(name).build() else it }) }
    }

    /** People merged away or deleted (PeopleView): gone from the list, and from the search. */
    override fun forgetPeople(ids: Set<String>) {
        if (ids.isEmpty()) return
        val searched = _state.value.selectedPeople.any { it in ids }
        _state.update { st -> st.copy(allPeople = st.allPeople.filter { it.id !in ids }, selectedPeople = st.selectedPeople - ids) }
        if (searched) restartSearch()
    }

    suspend fun resetAndLoadFirstPage() {
        if (fixedList) return
        searchGeneration += 1
        stopPageRetry()
        token = ""
        jumpBefore = null
        jumpLanding = false
        morePendingAt = null
        resetCursors(jump = false)
        tiles.reset()
        undecodable.clear()
        // The selection stays, as the web's does across a filter change
        // (leaving for People or Collections clears it, as the web's page
        // change does: PhotoGalleryView).
        keepPicks()
        _state.update {
            it.copy(
                loading = false, endReached = false, items = emptyList(), thumbKeys = emptyMap(), pageProblem = null, slowFirstPage = false,
                scrubFrac = null, placeholderCount = null, placeholderMonth = null, jumpMonth = null, searchesStarted = it.searchesStarted + 1,
                upOn = false, upLoading = false, upProblem = null,
            )
        }
        reloadDateBuckets()
        watchSlowFirstPage(searchGeneration)
        fetchUntilProgress()
    }

    /** The grid drew the photo at [idx]: the next page, once it is near the end. */
    fun loadMoreIfNeeded(idx: Int) {
        val st = _state.value
        if (st.endReached || fixedList) return
        if (idx < 0 || idx < st.items.size - 12) return
        // A page that failed waits for its retry (or Try again, or a Wake),
        // not for the next tile drawn: the web's retryReady().
        if (st.pageProblem != null) return
        if (st.loading) { morePendingAt = maxOf(morePendingAt ?: idx, idx); return }
        askForPages()
    }

    // The rows of tiles the grid has composed, by the row's key: their
    // photos [start, end), for the tiles within reach of the scroll
    // (GridThumbFetcher.near) and for knowing the person is near the top.
    private class ComposedRow(val start: Int, val end: Int)
    private val composedRows = HashMap<Any, ComposedRow>()

    /**
     * A row of tiles (items [start] until [end]) is on screen or about to
     * be. Near the top after a jump, once the person scrolled up (issue
     * #194), it asks for the newer photos.
     */
    fun rowShown(key: Any, start: Int, end: Int) {
        if (fixedList) return
        composedRows[key] = ComposedRow(start, end)
        nearChanged()
        loadNewerIfNeeded()
    }

    /**
     * Issue #194: the grid was scrolled up - however the person scrolls (a
     * drag or fling, at the top too, the wheel, TalkBack, a key): after a
     * jump, from now on the rows near the top ask for the newer photos,
     * these first if they are near it. Not before the jump's photos are
     * there, nor while the scrubber is dragged or its jump is on its way
     * (it scrolls the grid itself).
     */
    fun scrolledUp() {
        val st = _state.value
        if (fixedList || upEnd || !st.upOn || st.items.isEmpty() || st.scrubFrac != null || st.placeholderCount != null) return
        upArmed = true
        loadNewerIfNeeded()
    }

    fun rowGone(key: Any) { composedRows.remove(key) }

    // About 12 tiles before the first row composed and 30 after the last:
    // their thumbnails are asked for, after the tiles on screen.
    private fun nearChanged() {
        if (composedRows.isEmpty()) return
        val items = _state.value.items
        val from = maxOf(0, composedRows.values.minOf { it.start } - GridThumbFetcher.REACH_BEFORE)
        val to = minOf(items.size, composedRows.values.maxOf { it.end } + GridThumbFetcher.REACH_AFTER)
        if (from < to) tiles.near(items.subList(from, to).map { it.path })
    }

    // Issue #194: the person scrolled up since the jump, and the grid is
    // drawn near its top - a row of the first photos (or of the grey tiles
    // before them, in a month still filling from above).
    private fun nearTop(): Boolean = upArmed && composedRows.values.any { it.start < UP_NEAR }

    /**
     * Issue #194: the next page of newer photos, when the person is near
     * the top of a jump's photos and more are to come. Never at the jump
     * itself: only once the person scrolled up (scrolledUp).
     */
    fun loadNewerIfNeeded() {
        val st = _state.value
        if (fixedList || upEnd || !st.upOn || st.upLoading || st.upProblem != null) return
        // Not before the jump's own photos are there, nor over the scrubber's grey tiles.
        if (st.items.isEmpty() || st.placeholderCount != null) return
        if (!nearTop()) return
        askUp()
    }

    // On its way from here (upLoading), so a second ask meanwhile is none.
    private fun askUp() {
        if (_state.value.upLoading) return
        val gen = searchGeneration
        _state.update { it.copy(upLoading = true) }
        upJob = scope.launch {
            try {
                if (gen == searchGeneration) fetchUpPage()
            } finally {
                if (gen == searchGeneration) _state.update { it.copy(upLoading = false) }
            }
        }
    }

    /** The newer photos' Try again (and a Wake): asked for now, the wait started over. */
    fun retryUp() {
        if (fixedList || upEnd || _state.value.upProblem == null) return
        backOnline()
        upFailures = 0
        upRetryJob?.cancel()
        upRetryJob = null
        _state.update { it.copy(upProblem = it.upProblem?.backOnline(online())) }
        askUp()
    }

    // A page of newer photos failed while its jump is the current search:
    // the top says so, and it is asked again, 1 s doubling to 10 s, with the
    // same token and have.
    private fun upFailed(gen: Int, problem: LoadProblem) {
        if (gen != searchGeneration) return
        _state.update { it.copy(upProblem = problem) }
        upRetryJob?.cancel()
        val wait = retryWaitMs(++upFailures)
        upRetryJob = scope.launch {
            pause(wait)
            if (gen == searchGeneration && !upEnd) askUp()
        }
    }

    /**
     * Issue #194: the next page of the photos newer than the jump's cutoff
     * (SearchPhotos.newer_than, the same filters), oldest first: turned
     * round and put above the photos, without one already there. A device
     * before #194 answers an ordinary page (oldest_first false): dropped,
     * and not asked again until the next sign-in. An error is a failed page.
     */
    private suspend fun fetchUpPage() {
        val cutoff = jumpBefore ?: return
        val st0 = _state.value
        if (upEnd || fixedList) return
        val mine = searchGeneration
        val tok = upToken
        val have = upHave
        val firstLimit = if (thumbs.omitsThumbnails()) FIRST_PAGE_LIMIT_WITHOUT_THUMBS else FIRST_PHOTO_PAGE_LIMIT
        val thumbScope = thumbs.scope()
        var resp: RespEnvelope? = null
        var error: Exception? = null
        try {
            resp = ask("page", OTCConnection.PAGE_TIMEOUT_MS) { e ->
                val sp = SearchPhotos.newBuilder().addAllTags(st0.chips).addAllPersonIds(st0.selectedPeople).setGroupId(st0.activeGroup?.id ?: "")
                    .setIncludeVideos(true).setToken(tok).setHave(have).setSmallThumbnails(true).setOmitThumbnails(true)
                st0.activeArea?.let { sp.area = it }
                sp.limit = if (tok.isEmpty()) firstLimit else NEXT_PAGE_LIMIT_WITHOUT_THUMBS
                // On every page of it, retries too; never `before`.
                sp.newerThan = timestampOf(cutoff)
                e.setReqSearchPhotos(sp)
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = e
        }
        if (mine != searchGeneration) return
        val got = resp
        if (got == null || got.payloadCase != RespEnvelope.PayloadCase.RESP_LIST_OF_FILES) {
            upFailed(mine, problemOf(got, error))
            return
        }
        val lof = got.respListOfFiles
        if (!lof.oldestFirst) {
            newerUnsupportedAt = signIns()
            upEnd = true
            upRetryJob?.cancel()
            _state.update { it.copy(upOn = false, upProblem = null) }
            return
        }
        val landed = thumbs.land(lof.filesList, thumbScope)
        if (mine != searchGeneration) return
        val zone = ZoneId.systemDefault()
        val newer = lof.filesList.asReversed().map { itemOf(it, landed.keys[it.path], zone, up = true) }
        ratingsLanded(lof.filesList)
        upHave += lof.filesCount
        upToken = lof.token
        upEnd = lof.token.isEmpty() || lof.filesCount == 0
        upFailures = 0
        upRetryJob?.cancel()
        upRetryJob = null
        var added = 0
        // Done with it in the same change: the rows drawn again then
        // (upLanded) may ask for the next page at once.
        _state.update { st ->
            val fresh = withoutShown(newer, st.items)
            added = fresh.size
            st.copy(
                items = fresh + st.items, upOn = !upEnd, upProblem = null, upLanded = st.upLanded + 1, upLoading = false,
                // The viewer stays on its photo.
                openIndex = st.openIndex?.let { it + fresh.size },
            )
        }
        morePendingAt = morePendingAt?.let { it + added }
        // The rows drawn are of the grid before these: each one drawn now
        // says what it is again (its effect is keyed on upLanded), with its
        // photos' places as they are now - still near the top, the next
        // page is asked for.
        composedRows.clear()
        tiles.note(landed.fetch, landed.refetch)
    }

    /** A page's File as a tile (its month and date worked out once, here). */
    private fun itemOf(f: PbFile, thumbKey: String?, zone: ZoneId, up: Boolean = false): Item {
        val month = if (f.hasCreated()) monthOf(f.created.seconds, f.created.nanos, zone) else null
        val created = if (f.hasCreated()) f.created.seconds * 1000 + f.created.nanos / 1_000_000 else null
        return Item(
            "${f.path}#${f.hash}#${f.byteSize}", f.path, f.mime, f.byteSize, thumbKey, month = month, created = created, hash = f.hash,
            copies = if (f.hasCopies()) f.copies else null, up = up, originalHash = f.originalHash, originalRemoved = f.originalRemoved,
        )
    }

    /** A tile is on screen ([needsThumb]: without a thumbnail): its thumbnail is fetched before the others. */
    fun tileShown(path: String, needsThumb: Boolean) { if (!fixedList) tiles.shown(path, needsThumb) }

    /** The tile left the screen. */
    fun tileGone(path: String) { if (!fixedList) tiles.gone(path) }

    /** A tile's thumbnail is gone from the cache (cleared in Settings, or by the system): fetched again. */
    fun thumbLost(path: String) {
        if (fixedList) return
        _state.update { it.copy(thumbKeys = it.thumbKeys + (path to "")) }
        tiles.shown(path, needsThumb = true)
    }

    // Tiles whose bytes failed to decode this search: a second time, none.
    private val undecodable = HashSet<String>()

    /**
     * A tile's bytes ([key]) didn't decode (a file a power cut left zeroed
     * passes the size check): dropped from the cache and fetched again - and
     * if those don't decode either, the tile has none (never a loop).
     */
    fun thumbUndecodable(path: String, key: String) {
        if (fixedList) return
        scope.launch { thumbs.discard(key) }
        if (undecodable.add(path)) { thumbLost(path); return }
        _state.update { it.copy(thumbKeys = it.thumbKeys + (path to "")) }
        tiles.markNone(path)
    }

    /** Tiles' bytes by key (State.thumbKeyOf): memory, then the cache on disk. */
    suspend fun loadThumb(key: String): ByteArray? = thumbs.load(key)

    /** Try again (and a Wake): the page that failed, asked for now, its wait started over. */
    fun retryPage() {
        if (fixedList || _state.value.endReached) return
        backOnline()
        pageFailures = 0
        retryJob?.cancel()
        retryJob = null
        askForPages()
    }

    // Pages in a job of the view model's own: a tile's effect that asked
    // may go (scrolled away) while its page is still on its way.
    private fun askForPages() {
        val gen = searchGeneration
        pageJob = scope.launch { if (gen == searchGeneration) fetchUntilProgress() }
    }

    // A new search (or the Files viewer): the old one's retry, pages and
    // timer go with it.
    private fun stopPageRetry() {
        pageFailures = 0
        retryJob?.cancel()
        retryJob = null
        pageJob?.cancel()
        pageJob = null
        slowJob?.cancel()
        slowJob = null
    }

    /**
     * The page asked for failed ([problem]: why) while its search is the
     * current one: the grid says so, and it is asked again after 1 s,
     * doubling to 10 s (the web's usePageRetry) - [noProgress]: from 10 s to
     * a minute - the wait cut short by a Wake or Try again.
     */
    private fun pageFailed(gen: Int, problem: LoadProblem, noProgress: Boolean = false) {
        if (gen != searchGeneration) return
        slowJob?.cancel()
        _state.update { it.copy(pageProblem = problem, slowFirstPage = false) }
        retryJob?.cancel()
        retryJob = null
        val wait = if (noProgress) retryWaitMs(++pageFailures, NO_PROGRESS_FIRST_MS, NO_PROGRESS_MAX_MS) else retryWaitMs(++pageFailures)
        retryJob = scope.launch {
            pause(wait)
            if (gen == searchGeneration) askForPages()
        }
    }

    // The first page still on its way after a while: the grey tiles say so.
    private fun watchSlowFirstPage(gen: Int) {
        slowJob?.cancel()
        slowJob = scope.launch {
            delay(SLOW_FIRST_PAGE_MS)
            val st = _state.value
            if (gen == searchGeneration && st.items.isEmpty() && st.pageProblem == null) _state.update { it.copy(slowFirstPage = true) }
        }
    }

    // Photos deleted until none is left while more pages are to come:
    // nothing on screen would ask for them.
    private fun refillIfEmptied() {
        val st = _state.value
        if (st.items.isEmpty() && !st.endReached && !st.loading && st.pageProblem == null) askForPages()
    }

    private suspend fun fetchUntilProgress() {
        val gen = searchGeneration
        repeat(maxPagesWithoutProgress) {
            val before = _state.value.items.size
            // A failure has its retry waiting already (pageFailed).
            if (fetchPage() != PageResult.LANDED) return
            if (gen != searchGeneration || _state.value.endReached || _state.value.items.size > before) return
        }
        // Page after page that added nothing (a device starting the search
        // over and over): said with its Try again, and asked for again in a
        // while rather than on and on - the grid promises the photos.
        pageFailed(gen, LoadProblem.FAILED, noProgress = true)
    }

    private enum class PageResult { LANDED, SKIPPED, FAILED }

    // SKIPPED: another page is on its way, the end was reached, or a newer
    // search took over meanwhile - nothing failed.
    private suspend fun fetchPage(overrideToken: String? = null, beforeMs: Long? = null): PageResult {
        val st0 = _state.value
        if (st0.loading || st0.endReached) return PageResult.SKIPPED
        val mine = searchGeneration
        _state.update { it.copy(loading = true) }
        backOnline()
        try {
            val tags = st0.chips
            val people = st0.selectedPeople
            val group = st0.activeGroup?.id ?: ""
            val area = st0.activeArea
            // Never to a device that doesn't have it on: one before it would
            // answer the whole library.
            val text = st0.smartText?.takeIf { smartOn() }
            // Rating: the open collection's Sort by and Show (only with its Rating on).
            val ratingGroup = st0.activeGroup
            val ratingSort = st0.ratingSort
            val ratingShow = st0.ratingShow
            val requestToken = overrideToken ?: token ?: ""
            // What this search brought, not what the grid holds: photos
            // above a jump came from another one (issue #194).
            val have = downHave
            // A device known to leave the thumbnails out gets a bigger first
            // page: its rows are ~200 bytes each, the tiles come from the
            // cache or GetThumbnails. One that sends them (before release
            // 113) gets the small first page, as before.
            val firstLimit = if (thumbs.omitsThumbnails()) FIRST_PAGE_LIMIT_WITHOUT_THUMBS else FIRST_PHOTO_PAGE_LIMIT
            // The device this page is asked of: what it brings is kept for it only.
            val thumbScope = thumbs.scope()
            // What came instead of a page (null: nothing came), and what was
            // thrown instead of an answer: why the grid says it failed.
            var resp: RespEnvelope? = null
            var error: Exception? = null
            suspend fun page(tok: String, cutoffMs: Long?) {
                resp = null
                error = null
                try {
                    resp = ask("page", OTCConnection.PAGE_TIMEOUT_MS) { e ->
                        // The grid's tiles: small thumbnails (release 111;
                        // an older device sends big ones), left out of the
                        // page (release 113; an older device sends them).
                        val sp = SearchPhotos.newBuilder().addAllTags(tags).addAllPersonIds(people).setGroupId(group).setIncludeVideos(true).setToken(tok).setHave(have)
                            .setSmallThumbnails(true).setOmitThumbnails(true)
                        // Places: a group of the map's photos, by its area.
                        if (area != null) sp.area = area
                        // Smart search: the description, the chips as filters.
                        if (text != null) sp.text = text
                        RatingRules.ask(sp, ratingGroup, ratingSort, ratingShow)
                        // A search starting here (opening, a filter, the
                        // scrubber's jump) gets a first page of its own size;
                        // scrolling on, a bigger one.
                        sp.limit = if (tok.isEmpty()) firstLimit else NEXT_PAGE_LIMIT_WITHOUT_THUMBS
                        if (cutoffMs != null) sp.before = timestampOf(cutoffMs)
                        e.setReqSearchPhotos(sp)
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    error = e
                }
            }
            // The cutoff goes only on the request that starts the search (a
            // first page asked again after a jump starts at its month again);
            // the token carries the place after.
            page(requestToken, if (requestToken.isEmpty()) beforeMs ?: jumpBefore else null)
            if (mine != searchGeneration) return PageResult.SKIPPED
            // After a jump, a page from a search the device started again
            // (lostCutoff) is from the wrong end of the library. Asked once
            // more with the cutoff, the device runs the jump's search,
            // skipping the `have` photos the grid holds, whatever the token.
            val cutoff = jumpBefore
            val first = resp
            if (requestToken.isNotEmpty() && cutoff != null && first != null && first.payloadCase == RespEnvelope.PayloadCase.RESP_LIST_OF_FILES) {
                val lof = first.respListOfFiles
                if (lostCutoff(lof.filesList.map { (if (it.hasCreated()) it.created.seconds * 1000 + it.created.nanos / 1_000_000 else null) to it.path }, lof.token, requestToken, cutoff, st0.items.mapTo(HashSet()) { it.path })) {
                    page(requestToken, cutoff)
                    if (mine != searchGeneration) return PageResult.SKIPPED
                }
            }
            val got = resp
            // Smart search turned off on another app, a device that can't do
            // it, or its model still on its way (release 152): the text
            // goes, saying so in the device's words, and the chips' photos
            // come by date. Only "off" turns the switch off here; a model on
            // its way takes the row away until the device says it is there.
            // Text in photos, which would have answered the text, is off
            // there too.
            val refused = if (text != null) SmartSearchSupport.refusal(got) else null
            if (refused != null) {
                textRefused()
                if (refused.why == SmartSearchSupport.Refused.OFF) smartOff()
                _state.update { it.copy(smartText = null, smartReading = false) }
                if (refused.why == SmartSearchSupport.Refused.DOWNLOADING) scope.launch { smartDownloading() }
                alert(deviceOr(refused.words ?: "", S.appPhotosSmartSearchFailed()))
                scope.launch { restartSearch() }
                return PageResult.FAILED
            }
            // An error answer (the bridge's "device unreachable", the device's
            // own) is no page and no end of the library either.
            if (got == null || got.payloadCase != RespEnvelope.PayloadCase.RESP_LIST_OF_FILES) {
                pageFailed(mine, problemOf(got, error))
                return PageResult.FAILED
            }
            val lof = got.respListOfFiles
            // Each tile from the page (a device before release 113) or the
            // cache; what it lacks is fetched once the page is in.
            val landed = thumbs.land(lof.filesList, thumbScope)
            if (mine != searchGeneration) return PageResult.SKIPPED
            // Each photo's month, once, here: the grid lays the months out
            // from these (PhotoMonths.kt) without looking at a date again.
            val zone = ZoneId.systemDefault()
            val newItems = lof.filesList.map { f -> itemOf(f, landed.keys[f.path], zone) }
            // Rating: each photo's stars and comment in the open collection.
            ratingsLanded(lof.filesList)
            token = lof.token.ifEmpty { null }
            // The device counts every photo of the page as delivered, one
            // already shown above a jump too (its `after`).
            downHave += lof.filesCount
            // A jump's first page (asked again after a failure too): the grid
            // goes to its month's title.
            val jumped = jumpLanding && requestToken.isEmpty()
            if (jumped) jumpLanding = false
            pageFailures = 0
            retryJob?.cancel()
            retryJob = null
            slowJob?.cancel()
            _state.update { st ->
                st.copy(
                    items = st.items + withoutShown(newItems, st.items), endReached = token == null,
                    pageProblem = null, slowFirstPage = false, jumpsLanded = if (jumped) st.jumpsLanded + 1 else st.jumpsLanded,
                    smartReading = text != null && lof.smartSearchReading,
                )
            }
            // Asked for as their tiles show or come near.
            tiles.note(landed.fetch, landed.refetch)
            nearChanged()
            return PageResult.LANDED
        } finally {
            if (mine == searchGeneration) {
                _state.update { it.copy(loading = false) }
                // Only if that tile is still near the end: every tile of a
                // small first page asks at once, and the page that just
                // landed moved the end well past them - honouring them
                // anyway pulled a third page nobody had scrolled to. Not
                // after a failure: that page waits for its retry.
                val at = morePendingAt
                morePendingAt = null
                val st = _state.value
                if (at != null && !st.endReached && st.pageProblem == null && at >= st.items.size - 12) scope.launch { fetchUntilProgress() }
            }
        }
    }

    // Viewer. hiResOrder: the cached full-size images, least recently used
    // first. inFlightHiRes: the items (by id) whose full size is on its way -
    // by id, not path, so a photo an edit replaced at the same path fetches
    // its own while the old content's is still coming.
    private val hiResOrder = mutableListOf<String>()
    private val inFlightHiRes = mutableSetOf<String>()
    private val hiResCacheSize = 8
    // And a byte budget: a 12 MP photo decodes to 48 MB, so eight of them
    // could hold ~400 MB. The open photo and its neighbours stay regardless.
    private val hiResBudgetBytes: Long by lazy {
        val am = OTCApp.instance.getSystemService(ActivityManager::class.java)
        val mb = when {
            am == null -> 128
            am.isLowRamDevice -> 64
            else -> (am.memoryClass / 2).coerceIn(96, 192)
        }
        mb.toLong() shl 20
    }

    fun open(index: Int) {
        if (index !in _state.value.items.indices) return
        // Another item: the last one's big thumbnail is no longer asked for.
        if (bigThumbFor != _state.value.items[index].path) stopBigThumb()
        // Rating: a comment written for another photo and not saved is saved now.
        _state.value.ratingDraft?.path?.let { d -> if (d != _state.value.items[index].path) leaveRatingDraft(d) }
        photoFacesAsk++
        dropVideoCopy()
        _state.update {
            it.copy(openIndex = index, videoUrl = null, infoOpen = false, infoLoading = false, infoData = null, infoFaces = null, infoAdd = null, noteEdit = null, ratingNote = null)
        }
        // Alone: its neighbours wait until it is on screen (readyNeighbours).
        scope.launch { fetchHiRes(index) }
        askFavourites(index)
        askNote(index)
    }

    /**
     * The open photo [path] is on screen at full size, and the viewer slides
     * towards its neighbours, so they are readied - after it, never with it:
     * fetched at the same moment, they shared the connection with the photo
     * being looked at, which then came later. The next one first (the usual
     * way through), then the previous, one after the other; fetchHiRes skips
     * one already shown or on its way, and one kept this session
     * (FullPhotoCache) is only read and decoded. Only while the viewer stays
     * on [path], from [NEIGHBOURS_AFTER_MS] on: a run of quick swipes
     * readies the photo it stops on, not every one it passed, and an item
     * opened meanwhile readies its own. Never after a failure or for a video
     * (fetchHiRes doesn't call it then).
     */
    private fun readyNeighbours(path: String) {
        if (openPath() != path) return
        scope.launch {
            delay(NEIGHBOURS_AFTER_MS)
            for (step in intArrayOf(1, -1)) {
                if (openPath() != path) return@launch
                val n = (_state.value.openIndex ?: return@launch) + step
                if (n in _state.value.items.indices) fetchHiRes(n, prefetch = true)
            }
        }
    }

    fun closeModal() {
        // Rating: a comment written and not saved is saved now.
        leaveRatingDraft(null)
        // Before the hearts are forgotten: inside Favourites, the photos
        // taken out leave its grid now.
        val dropped = dropUnfavourited()
        hiResOrder.clear()
        stopBigThumb()
        viewerClosings++
        // What the device said goes with the hearts; a change still on its
        // way keeps its own.
        favouritesSaid.keys.retainAll(favouriteWanted.keys)
        favouriteTaps.keys.retainAll(favouriteWanted.keys)
        favouriteSends.values.removeAll { !it.isActive }
        dropVideoCopy()
        // The notes go with the viewer; an answer still on its way is left.
        noteAsks.clear()
        _state.update {
            it.copy(
                openIndex = null, hiResImages = emptyMap(), videoUrl = null, bigThumbs = emptyMap(), unplayable = emptySet(), favourites = emptyMap(), favouriteNote = null, ratingNote = null,
                notes = emptyMap(), noteEdit = null,
                editing = false, editError = null, editNote = null,
            )
        }
        if (heartsChanged) heartsLanded(listAgain = !dropped)
        // Rating: sorted or filtered by the stars, the grid is asked for
        // again once the ratings given have reached the device - their order
        // or the filter may have moved them.
        if (ratingsGiven) {
            ratingsGiven = false
            if (!fixedList && _state.value.ratingRanked) {
                val sends = ratingSends.values.filter { it.isActive }
                scope.launch { sends.forEach { it.join() }; restartSearch() }
            }
        }
        // The Files viewer's list only lives while it is open.
        if (fixedList) _state.update { it.copy(items = emptyList()) }
    }

    private fun cacheHiRes(path: String, bmp: Bitmap) {
        hiResOrder -= path
        hiResOrder += path
        val st = _state.value
        val keep = st.openIndex?.let { i -> (i - 1..i + 1).mapNotNull { st.items.getOrNull(it)?.path }.toSet() } ?: emptySet()
        val images = st.hiResImages + (path to bmp)
        var total = images.values.sumOf { it.allocationByteCount.toLong() }
        val evicted = mutableSetOf<String>()
        val oldest = hiResOrder.iterator()
        while (oldest.hasNext() && (hiResOrder.size > hiResCacheSize || total > hiResBudgetBytes)) {
            val p = oldest.next()
            if (p in keep) continue
            oldest.remove()
            evicted += p
            total -= images[p]?.allocationByteCount?.toLong() ?: 0
        }
        // The new one may be evicted too (far from the open photo, budget
        // spent): then it isn't kept untracked by hiResOrder either.
        _state.update { it.copy(hiResImages = (it.hiResImages + (path to bmp)) - evicted) }
    }

    // Swiped back to: the newest again, so it isn't the next one evicted while shown.
    private fun touchHiRes(path: String) { if (hiResOrder.remove(path)) hiResOrder += path }

    // The open item, by path (null: the viewer is closed).
    private fun openPath(): String? = _state.value.let { st -> st.openIndex?.let { st.items.getOrNull(it)?.path } }

    // The big thumbnail asked for (bigThumbJob), and whose.
    private var bigThumbJob: Job? = null
    private var bigThumbFor: String? = null

    private fun stopBigThumb() {
        bigThumbJob?.cancel()
        bigThumbJob = null
        bigThumbFor = null
    }

    /**
     * The open item's thumbnail stays on screen ([path]): the full size
     * failed or can't be decoded, the video couldn't be fetched or played.
     * The grid's small tile scaled up would be all there is, so the big
     * thumbnail is asked for (GetThumbnails without small_thumbnails) - and
     * asked again like a grid's page, 1 s doubling to 10 s and at once on a
     * Wake, for as long as the viewer stays on it (the full size usually
     * failed because the connection did, and then so does this). The web's
     * MediaViewer does the same.
     */
    private fun thumbnailStays(path: String) {
        if (openPath() != path || path in _state.value.bigThumbs) return
        if (bigThumbFor == path && bigThumbJob?.isActive == true) return
        bigThumbJob?.cancel()
        bigThumbFor = path
        bigThumbJob = scope.launch {
            var failures = 0
            while (openPath() == path) {
                val got = askBigThumb(path)
                if (got != null) {
                    if (got.isNotEmpty() && openPath() == path) _state.update { st ->
                        // The open one's and the last few: about 100 KB each.
                        val kept = (st.bigThumbs - path).entries.toList().takeLast(BIG_THUMBS_KEPT - 1).associate { it.key to it.value }
                        st.copy(bigThumbs = kept + (path to got))
                    }
                    break
                }
                pause(retryWaitMs(++failures))
            }
            if (bigThumbFor == path) bigThumbFor = null
        }
    }

    /**
     * One ask for [path]'s big thumbnail: its bytes; empty when there is
     * none to have (the device left the path out, or a device before
     * release 80 has no GetThumbnails - the grid's own stays); null when
     * the ask failed and is worth repeating.
     */
    private suspend fun askBigThumb(path: String): ByteArray? {
        val resp = try {
            ask("thumbnail", OTCConnection.LIST_TIMEOUT_MS) { it.setReqGetThumbnails(GetThumbnails.newBuilder().addPaths(path).setSmallThumbnails(false)) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            return null
        }
        if (resp.payloadCase == RespEnvelope.PayloadCase.RESP_LIST_OF_FILES) {
            return resp.respListOfFiles.filesList.firstOrNull { it.path == path && it.hasContent() }?.content?.toByteArray() ?: ByteArray(0)
        }
        if (resp.isUnknownPayload()) return ByteArray(0)
        // The bridge answering for a device it can't reach, an error.
        return null
    }

    /** The open video ([path]) couldn't be fetched or played: its poster stays, saying so. */
    fun videoFailed(path: String) {
        if (openPath() != path) return
        dropVideoCopy()
        _state.update { it.copy(unplayable = it.unplayable + path, videoUrl = null) }
        thumbnailStays(path)
    }

    /** The unplayable video's Try again: fetched and played again. */
    fun retryVideo() {
        val idx = _state.value.openIndex ?: return
        val path = openPath() ?: return
        _state.update { it.copy(unplayable = it.unplayable - path) }
        open(idx)
    }
    fun prev() { _state.value.openIndex?.let { if (it > 0) open(it - 1) } }
    fun next() { _state.value.openIndex?.let { if (it < _state.value.items.size - 1) open(it + 1) } }

    // ---- Favourites: the viewer's heart ----

    // What the device last said of each path's photo (GetFavourites, or a
    // SetFavourite it took): what a heart whose change failed goes back to.
    private val favouritesSaid = HashMap<String, Boolean>()
    // What a heart was last tapped to, by path, while its change is on the
    // way: one SetFavourite per path at a time (sendFavourite), so the
    // device ends with the last tap - requests run side by side there.
    private val favouriteWanted = HashMap<String, Boolean>()
    private val favouriteSends = HashMap<String, Job>()
    // Each path's taps: an answer to a GetFavourites asked before one is
    // older than the heart, and is left.
    private val favouriteTaps = HashMap<String, Int>()
    // The sign-in at which the device answered unknown_payload: no heart until the next.
    private var favouritesOffAt: Int? = null
    // The latest GetFavourites (only it is asked again after a failure),
    // and the viewer's closings (an answer that lands after one is left).
    private var favouritesAsk = 0
    private var viewerClosings = 0
    // A heart the device took while the viewer was open: the collections
    // are asked for again as it closes (heartsLanded).
    private var heartsChanged = false

    /**
     * The hearts of the photo at [index] and of its neighbours, so a swipe
     * finds theirs known: GetFavourites for the three paths in one request,
     * each time a photo shows (another app may have changed one). An answer
     * sets each path's heart - not one tapped since it was asked, nor one
     * whose change is on its way. No answer: asked again, 1 s doubling to
     * 10 s and at once on a Wake, while the viewer stays on that photo and
     * its heart isn't known - [FAVOURITES_TRIES] times in all, then the
     * next photo shown asks. unknown_payload (a device before Favourites):
     * no heart until the next sign-in, and nothing asked meanwhile.
     */
    private fun askFavourites(index: Int) {
        if (!favouritesAsked()) return
        val st = _state.value
        val path = st.items.getOrNull(index)?.path ?: return
        val paths = favouritePaths(st.items, index)
        val ask = ++favouritesAsk
        val opening = viewerClosings
        scope.launch {
            var failures = 0
            while (true) {
                val taps = paths.associateWith { favouriteTaps[it] ?: 0 }
                val resp = try {
                    call { it.setReqGetFavourites(GetFavourites.newBuilder().addAllPaths(paths)) }
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) { null }
                if (opening != viewerClosings) return@launch
                if (resp != null && resp.isUnknownPayload()) { favouritesOff(); return@launch }
                if (resp?.payloadCase == RespEnvelope.PayloadCase.RESP_FAVOURITES) {
                    val inFavourites = resp.respFavourites.pathsList.toHashSet()
                    val fresh = paths.filter { (favouriteTaps[it] ?: 0) == taps[it] && it !in favouriteWanted }
                    for (p in fresh) favouritesSaid[p] = p in inFavourites
                    _state.update { s -> s.copy(favourites = s.favourites + fresh.associateWith { it in inFavourites }) }
                    return@launch
                }
                if (ask != favouritesAsk || openPath() != path || path in _state.value.favourites) return@launch
                if (++failures >= FAVOURITES_TRIES) return@launch
                pause(retryWaitMs(failures))
                if (ask != favouritesAsk || opening != viewerClosings || openPath() != path) return@launch
            }
        }
    }

    // Whether to ask: not on a device found before Favourites since this
    // sign-in; after the next one, again.
    private fun favouritesAsked(): Boolean {
        val off = favouritesOffAt ?: return true
        if (off == signIns()) return false
        favouritesOffAt = null
        _state.update { it.copy(favouritesOff = false) }
        return true
    }

    private fun favouritesOff() {
        favouritesOffAt = signIns()
        _state.update { it.copy(favouritesOff = true, favourites = emptyMap()) }
    }

    /**
     * The heart's tap: the open photo into Favourites, or out of it - drawn
     * at once, on every tile of that photo here (a member is a photo: any
     * copy counts) - then SetFavourite (sendFavourite). A tap before its
     * heart is known does nothing (none is drawn). Inside Favourites a
     * photo taken out stays in the viewer, to be put back; it leaves the
     * grid as the viewer closes (dropUnfavourited).
     */
    fun toggleFavourite() {
        val st = _state.value
        val item = st.openIndex?.let { st.items.getOrNull(it) } ?: return
        val now = st.favourites[item.path] ?: return
        val paths = samePhoto(st.items, item)
        for (p in paths) favouriteTaps[p] = (favouriteTaps[p] ?: 0) + 1
        favouriteWanted[item.path] = !now
        _state.update { s -> s.copy(favourites = s.favourites + paths.associateWith { !now }, favouriteNote = null) }
        if (favouriteSends[item.path]?.isActive != true) favouriteSends[item.path] = scope.launch { sendFavourite(item.path, paths) }
    }

    /**
     * [path]'s heart to the device, a request at a time, until the device
     * holds what it was last tapped to ([paths]: every tile of the photo).
     * Refused or unanswered, the heart goes back to what the device last
     * said, whatever was tapped since, and the viewer's note says why
     * (favouriteRefusal): the device's words - the demo device refuses -,
     * else favourite_failed.
     */
    private suspend fun sendFavourite(path: String, paths: List<String>) {
        while (true) {
            val want = favouriteWanted[path] ?: return
            if (want == favouritesSaid[path]) {
                favouriteWanted.remove(path)
                // The viewer opened again meanwhile: its heart is known now.
                if (_state.value.openIndex != null) _state.update { s -> s.copy(favourites = s.favourites + paths.associateWith { want }) }
                return
            }
            val resp = try {
                call { it.setReqSetFavourite(SetFavourite.newBuilder().addPaths(path).setFavourite(want)) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) { null }
            val refused = favouriteRefusal(resp)
            if (refused == null) {
                for (p in paths) favouritesSaid[p] = want
                heartsLanded()
                continue
            }
            favouriteWanted.remove(path)
            for (p in paths) favouriteTaps[p] = (favouriteTaps[p] ?: 0) + 1
            if (resp != null && resp.isUnknownPayload()) favouritesOff()
            val said = favouritesSaid[path] ?: !want
            if (_state.value.openIndex != null) {
                _state.update { s -> s.copy(favourites = if (s.favouritesOff) s.favourites else s.favourites + paths.associateWith { said }, favouriteNote = refused) }
            }
            // Taken off Favourites' grid as the viewer closed: back in it.
            val st = _state.value
            if (said && !fixedList && st.activeGroup?.favourites == true && paths.any { p -> st.items.none { it.path == p } }) restartSearch()
            return
        }
    }

    /** The viewer's note was shown long enough. */
    fun favouriteNoteShown() = _state.update { it.copy(favouriteNote = null) }

    /**
     * Inside Favourites, as the viewer closes: the photos whose heart it
     * left empty leave the grid, as photos taken out of a collection do
     * (with the months' and the collection's counts, the collections
     * listed again). While it was open they stayed, to be put back. True
     * when some left.
     */
    private fun dropUnfavourited(): Boolean {
        val st = _state.value
        if (fixedList || st.activeGroup?.favourites != true) return false
        val out = unfavourited(st.items, st.favourites)
        if (out.isEmpty()) return false
        scope.launch {
            removeDeleted(out, keepThumbs = true)
            countsChanged()
        }
        return true
    }

    // A heart the device took: the collections' counts and covers change -
    // asked for again once the viewer has closed (not at every tap), so the
    // next look at them is right - and Favourites shown as the wallpaper
    // gets its copies again. [listAgain]: false when they are listed
    // again anyway (dropUnfavourited).
    private fun heartsLanded(listAgain: Boolean = true) {
        if (_state.value.openIndex != null) { heartsChanged = true; return }
        heartsChanged = false
        val st = _state.value
        st.groups.firstOrNull { it.favourites }?.let { Wallpaper.collectionChanged(it.id) }
        if (listAgain && !fixedList && (st.groupsLoaded || st.activeGroup != null)) scope.launch { loadGroups() }
    }

    fun openInfo() {
        val idx = _state.value.openIndex ?: return
        val item = _state.value.items.getOrNull(idx) ?: return
        val path = item.path
        // Only this opening's answer counts: one for the photo before (Info
        // opened on A, the viewer moved to B, Info opened again) used to
        // show A's camera, date and map under B, and its end cleared B's
        // spinner early.
        val ask = ++infoAsk
        fun current() = ask == infoAsk && _state.value.infoOpen && openPath() == path
        _state.update { it.copy(infoOpen = true, infoLoading = true, infoData = null, infoFaces = null, infoAdd = null, noteEdit = null) }
        // Its note, when the viewer's own ask brought none: Info's block waits for it.
        askNote(idx)
        scope.launch {
            try {
                val resp = call { it.setReqGetFileInfo(GetFileInfo.newBuilder().setPath(path)) }
                if (resp.payloadCase == RespEnvelope.PayloadCase.RESP_FILE_INFO && current()) _state.update { it.copy(infoData = resp.respFileInfo) }
            } catch (_: Exception) {
            } finally {
                if (current()) _state.update { it.copy(infoLoading = false) }
            }
        }
        askPhotoFaces(item)
    }

    // Info's details: the latest GetFileInfo (openInfo).
    private var infoAsk = 0

    fun closeInfo() {
        photoFacesAsk++
        infoAsk++
        _state.update { it.copy(infoOpen = false, infoLoading = false, infoData = null, infoFaces = null, infoAdd = null, noteEdit = null) }
    }

    // ---- Notes: the open photo's note (PhotoNote.kt) ----

    // The GetPhotoNote on its way for each path (its number: a later ask of
    // the same path, after the viewer closed and opened, is another), and
    // the openings of Info's field (NoteEdit.id).
    private val noteAsks = HashMap<String, Int>()
    private var noteAsk = 0
    private var noteEdits = 0

    /**
     * The note of the photo or video at [index], as it shows: GetPhotoNote,
     * once - not for a path whose note is known (State.notes) or already
     * asked for, and never on a device without notes. An answer that lands
     * after the viewer moved to another item or closed is dropped (going
     * back asks again), and so is one for a note saved here meanwhile. No
     * answer: no note shows, and Info's block waits - opening Info asks
     * again.
     */
    private fun askNote(index: Int) {
        if (!notesOn()) return
        val path = _state.value.items.getOrNull(index)?.path ?: return
        if (path in _state.value.notes || path in noteAsks) return
        val ask = ++noteAsk
        noteAsks[path] = ask
        val opening = viewerClosings
        scope.launch {
            val resp = try {
                call { it.setReqGetPhotoNote(GetPhotoNote.newBuilder().setPath(path)) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) { null }
            if (noteAsks[path] == ask) noteAsks.remove(path)
            if (opening != viewerClosings || openPath() != path) return@launch
            if (resp == null || resp.error || resp.payloadCase != RespEnvelope.PayloadCase.RESP_PHOTO_NOTE) return@launch
            _state.update { s -> if (path in s.notes) s else s.copy(notes = s.notes + (path to resp.respPhotoNote.note)) }
        }
    }

    /** Info's Add a note or Edit: the field opens for the open item - only once its note is known, so none is written over unseen. */
    fun editNote() {
        val st = _state.value
        val path = openPath() ?: return
        if (!notesOn() || !st.infoOpen || path !in st.notes) return
        _state.update { it.copy(noteEdit = NoteEdit(path, ++noteEdits)) }
    }

    /** The field's Cancel: closed, the note as it was (a save on its way still lands). */
    fun cancelNote() = _state.update { it.copy(noteEdit = null) }

    /**
     * The field's Save: [text] (at most PHOTO_NOTE_MAX characters; empty
     * removes the note) to the device as the open item's note
     * (SetPhotoNote), one at a time - Save waits meanwhile. Taken: the note
     * is what the device answered (trimmed, as it keeps it), on every tile
     * of that photo here (a note is its content's: any copy shows it), and
     * the field closes. Refused or unanswered: the field stays with what
     * was typed and says why (photoNoteRefusal) - in an alert when the
     * field has closed meanwhile.
     */
    fun saveNote(text: String): Job? {
        val st = _state.value
        val item = st.openIndex?.let { st.items.getOrNull(it) } ?: return null
        val edit = st.noteEdit?.takeIf { it.path == item.path && !it.saving } ?: return null
        if (!notesOn()) return null
        val paths = samePhoto(st.items, item)
        val opening = viewerClosings
        _state.update { it.copy(noteEdit = edit.copy(saving = true, error = null)) }
        return scope.launch {
            val resp = try {
                call { it.setReqSetPhotoNote(SetPhotoNote.newBuilder().setPath(item.path).setNote(photoNoteLimited(text))) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) { null }
            val refused = photoNoteRefusal(resp)
            fun mine(s: State) = s.noteEdit?.id == edit.id
            if (refused == null && resp != null) {
                // The viewer closed (its notes went with it): only the field's state is left to settle.
                val kept = if (opening == viewerClosings) paths.associateWith { resp.respPhotoNote.note } else emptyMap()
                _state.update { s -> s.copy(notes = s.notes + kept, noteEdit = if (mine(s)) null else s.noteEdit) }
                return@launch
            }
            val shown = mine(_state.value)
            _state.update { s -> if (mine(s)) s.copy(noteEdit = s.noteEdit?.copy(saving = false, error = refused)) else s }
            if (!shown && refused != null) alert(refused)
        }
    }

    // Info's People: the latest GetPhotoFaces (an answer to an older one,
    // or one that lands after Info closed or the viewer moved, is left),
    // and the sign-in at which the device answered unknown_payload - no
    // faces asked for until the next.
    private var photoFacesAsk = 0
    private var photoFacesOffAt: Int? = null

    /**
     * Info's People: the faces in [item] and the people added to it by hand
     * (GetPhotoFaces), asked as Info shows and again once someone was taken
     * off or added - for a video too (a device from before answers no one).
     * None on a device that answered unknown_payload since this sign-in
     * (quietly). No answer, or a refusal, leaves what Info shows as it was
     * - nothing at first: the rest of Info stands.
     */
    private fun askPhotoFaces(item: Item) {
        if (!asksPhotoFaces(item) || !photoFacesAsked()) return
        val ask = ++photoFacesAsk
        scope.launch {
            val resp = try {
                call { it.setReqGetPhotoFaces(GetPhotoFaces.newBuilder().setPath(item.path)) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) { null }
            if (resp != null && resp.isUnknownPayload()) { photoFacesOffAt = signIns(); return@launch }
            if (ask != photoFacesAsk || !_state.value.infoOpen || openPath() != item.path) return@launch
            if (resp?.payloadCase != RespEnvelope.PayloadCase.RESP_PHOTO_FACES) return@launch
            _state.update { it.copy(infoFaces = photoFacesOf(item.path, resp.respPhotoFaces)) }
        }
    }

    // Whether to ask: not on a device found before GetPhotoFaces since this
    // sign-in; after the next one, again.
    private fun photoFacesAsked(): Boolean {
        val off = photoFacesOffAt ?: return true
        if (off == signIns()) return false
        photoFacesOffAt = null
        return true
    }

    /**
     * Info's × on [face], once asked (ImageModal): it is taken off its
     * person in the photo open - RemoveFromPerson with the photo's hash and
     * no one to move it to, every face of theirs in it, as Not this person
     * does. Done, the note says so and the people are asked again; then,
     * among that person's photos (they are in the search), the photo
     * leaves the grid and the viewer moves on, as after the viewer's Not
     * this person; otherwise Info loses their faces at once and asks for
     * the photo's again. A device from before the request answers
     * unknown_payload (needsUpdate's dialog); anything else is "Couldn't
     * remove them".
     */
    fun removeInfoFace(face: PhotoFace) = scope.launch {
        val st = _state.value
        val info = st.infoFaces ?: return@launch
        val item = st.openIndex?.let { st.items.getOrNull(it) } ?: return@launch
        if (item.path != info.path || st.preparing != null) return@launch
        _state.update { it.copy(preparing = SelectionActionTask.NOT_PERSON) }
        try {
            // Nothing to name the photo by (no device lists faces without it).
            if (info.hash.isEmpty()) { alert(S.appPhotosPersonRemoveFailed()); return@launch }
            val r = try {
                call { it.setReqRemoveFromPerson(removeFromPersonRequest(face.personId, listOf(info.hash), null)) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) { null }
            when {
                r != null && r.payloadCase == RespEnvelope.PayloadCase.RESP_ACK && r.respAck.ok -> faceTakenOff(face, info, item)
                r != null && r.isUnknownPayload() -> {
                    val ask = deviceNeedsUpdate(S.appPhotosPersonNeedsUpdate()) { build -> call(build) }
                    _state.update { it.copy(needsUpdate = ask) }
                }
                else -> alert(S.appPhotosPersonRemoveFailed())
            }
        } finally { _state.update { it.copy(preparing = null) } }
    }

    // RemoveFromPerson took [face] off its person in [item] (Info's
    // [info]): see removeInfoFace.
    private suspend fun faceTakenOff(face: PhotoFace, info: PhotoFacesInfo, item: Item) {
        val leaves = !fixedList && face.personId in _state.value.selectedPeople
        val at = _state.value.items.indexOfFirst { it.id == item.id }
        if (leaves) {
            val gone = setOf(info.hash, item.hash) - ""
            removeDeleted(setOf(item.path) + _state.value.items.filter { it.hash in gone }.map { it.path }, keepThumbs = true)
            countsChanged()
        } else {
            _state.update { s -> s.copy(infoFaces = s.infoFaces?.takeIf { it.path == info.path }?.without(face.personId)) }
        }
        if (!fixedList) scope.launch { loadPeople() }
        alert(infoTakenOffNote(face, video = VideoEdit.isVideo(item)))
        if (leaves) {
            // Not if it was closed meanwhile.
            if (_state.value.openIndex == null) return
            val left = _state.value.items
            if (left.isEmpty()) closeModal() else open(minOf(at.coerceAtLeast(0), left.size - 1))
        } else if (_state.value.infoOpen && openPath() == item.path) askPhotoFaces(item)
    }

    /**
     * Info's Add a person: its list, for the photo or video Info shows,
     * where the device takes AddToPerson ([PhotoFacesInfo.adds]). The people
     * are asked again as it opens, as for Someone else….
     */
    fun openInfoAdd() {
        val st = _state.value
        val info = st.infoFaces ?: return
        if (!info.adds || !st.infoOpen || openPath() != info.path) return
        _state.update { it.copy(infoAdd = InfoAdd(info.path)) }
        scope.launch { loadPeople() }
    }

    fun closeInfoAdd() = _state.update { it.copy(infoAdd = null) }

    /**
     * Add a person's pick: [person] put in the photo or video open by hand
     * - AddToPerson with its hash (busy ADD_PERSON). Done, the list closes,
     * the people are asked again (their counts; not by a viewer of its
     * own), and Info asks for the item's people again - the device's word
     * on the row, their face and by_hand - unless the viewer has moved on
     * or Info closed meanwhile (that item's answer is never drawn under
     * another). Refused, or no answer: the list says the device's words,
     * else face_add_failed (addToPersonRefusal) - or the note does, the
     * list closed meanwhile.
     */
    fun addInfoPerson(person: Person) = scope.launch {
        val st = _state.value
        val info = st.infoFaces ?: return@launch
        val item = st.openIndex?.let { st.items.getOrNull(it) } ?: return@launch
        if (item.path != info.path || !info.adds || st.preparing != null || info.faces.any { it.personId == person.id }) return@launch
        fun listOpen() = _state.value.infoAdd?.path == info.path
        _state.update { s -> s.copy(preparing = SelectionActionTask.ADD_PERSON, infoAdd = s.infoAdd?.let { if (it.path == info.path) it.copy(error = null) else it }) }
        try {
            val r = try {
                call { it.setReqAddToPerson(addToPersonRequest(person.id, listOf(info.hash))) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) { null }
            val refused = addToPersonRefusal(r)
            if (refused != null) {
                if (listOpen()) _state.update { s -> s.copy(infoAdd = s.infoAdd?.copy(error = refused)) } else alert(refused)
                return@launch
            }
            if (listOpen()) _state.update { it.copy(infoAdd = null) }
            if (!fixedList) scope.launch { loadPeople() }
            if (_state.value.infoOpen && openPath() == item.path) askPhotoFaces(item)
        } finally { _state.update { it.copy(preparing = null) } }
    }

    /** prefetch: a neighbour readied for the slide (readyNeighbours) - its image is fetched, a video is not started until opened. */
    private suspend fun fetchHiRes(index: Int, prefetch: Boolean = false) {
        val it = _state.value.items.getOrNull(index) ?: return
        // A video by its type, or by a name the device cuts (VideoEdit): the
        // cut screen plays what the viewer plays.
        if (VideoEdit.isVideo(it)) { if (!prefetch && it.path !in _state.value.unplayable) fetchVideo(it); return }
        if (it.path in _state.value.hiResImages) { touchHiRes(it.path); readyNeighbours(it.path); return }
        // On its way (a neighbour readied, now opened): it readies the
        // neighbours itself when it lands, if it is still the open one.
        if (it.id in inFlightHiRes) return
        inFlightHiRes += it.id
        _state.update { s -> s.copy(hiResLoading = s.hiResLoading + it.path) }
        var got = false
        // Photo edit: replaced meanwhile (an edit saved, a revert), this is
        // no longer the content at its path - never drawn in the new one's place.
        fun replaced() = _state.value.items.none { x -> x.id == it.id }
        try {
            // Seen this session (FullPhotoCache): decoded from the phone's
            // copy, nothing asked of the device. One that doesn't decode is
            // forgotten and asked for as if it had never been kept.
            val kept = if (it.hash.isEmpty()) null else fullPhotos.loadFullPhoto(it.hash)
            if (kept != null) {
                if (replaced()) return
                got = showHiRes(it.path, kept)
                if (!got) fullPhotos.forgetFullPhoto(it.hash)
            }
            if (!got) {
                val asked = fullPhotos.fullPhotoScope()
                val resp = call { e -> e.setReqGetFile(GetFile.newBuilder().setPath(it.path)) }
                if (resp.payloadCase == RespEnvelope.PayloadCase.RESP_FILE) {
                    if (replaced()) return
                    val bytes = resp.respFile.content.toByteArray()
                    got = showHiRes(it.path, bytes)
                    // Kept for the next time, as the device sent it (a HEIC
                    // comes as JPEG), under the hash its answer carries - the
                    // file's now - rather than the one listed: a path whose
                    // content changed since isn't kept as the old content.
                    val hash = resp.respFile.hash.ifEmpty { it.hash }
                    if (got && hash.isNotEmpty()) fullPhotos.keepFullPhoto(hash, bytes, asked)
                }
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
        } finally {
            inFlightHiRes -= it.id
            // Still loading for the item that replaced it, at the same path.
            if (inFlightHiRes.none { id -> _state.value.items.any { x -> x.id == id && x.path == it.path } }) {
                _state.update { s -> s.copy(hiResLoading = s.hiResLoading - it.path) }
            }
        }
        // Failed, or a format the phone can't decode: the thumbnail stays,
        // the big one if it is the open photo (a neighbour's full size is
        // asked again when it is swiped to). Shown: if it is the open one,
        // its neighbours are next.
        if (!got) thumbnailStays(it.path) else readyNeighbours(it.path)
    }

    // A full-size photo's [bytes] decoded off the main thread and kept with
    // the viewer's images while it is open; false when they don't decode.
    private suspend fun showHiRes(path: String, bytes: ByteArray): Boolean {
        val bmp = withContext(Dispatchers.Default) { decodeBitmap(bytes) } ?: return false
        if (_state.value.openIndex != null) cacheHiRes(path, bmp)
        return true
    }

    // The viewer's whole-file copy of the video playing (no stream URL), if
    // any: deleted as the viewer moves on or closes. Main thread only.
    private var videoCopy: File? = null

    private fun dropVideoCopy() {
        val f = videoCopy ?: return
        videoCopy = null
        scope.launch(Dispatchers.IO) { TempFiles.delete(f) }
    }

    override fun onCleared() {
        // Its scope is gone with it: the copy is deleted on a thread of its own.
        videoCopy?.let { f -> Thread { TempFiles.delete(f) }.start() }
        videoCopy = null
    }

    /** Issue #110: streamed when the device offers a URL, downloaded otherwise. */
    private suspend fun fetchVideo(it: Item) {
        // Still on this video? Stepping on before a slow stream URL or
        // download came back used to start the previous video over the next
        // one. By the item, not its path: a cut that replaced it keeps the
        // path, and the old content's late answer mustn't play in its place.
        fun stillOpen() = _state.value.let { st -> st.openIndex?.let { i -> st.items.getOrNull(i)?.id } } == it.id
        streamUrl(it.path)?.let { url -> if (stillOpen()) _state.update { s -> s.copy(videoUrl = url) }; return }
        var got = false
        try {
            // In pieces (a video can be far bigger than the heap), stopped as
            // soon as the viewer moves on; named once its mime is known.
            val raw = TempFiles.file(OTCApp.instance.cacheDir, TempFiles.Kind.VIEWER, "part")
            val meta = ChunkedDownload.download(it.path, "", raw, keepGoing = { stillOpen() })
            if (meta.size == 0L) { raw.delete(); return }
            val ext = when (meta.mime.lowercase()) {
                "video/quicktime" -> "mov"
                "video/mp4", "video/x-m4v" -> "mp4"
                "video/x-matroska" -> "mkv"
                "video/3gpp" -> "3gp"
                else -> it.path.substringAfterLast('.', "mp4").lowercase()
            }
            val tmp = File(raw.parentFile, raw.name.removeSuffix(".part") + ".$ext")
            if (!stillOpen() || !raw.renameTo(tmp)) { raw.delete(); return }
            got = true
            // The one before (the last video played this way) goes: one copy
            // at most, deleted as the viewer moves on or closes.
            dropVideoCopy()
            videoCopy = tmp
            _state.update { s -> s.copy(videoUrl = tmp.toURI().toString()) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
        } finally {
            // Neither streamed nor downloaded: its poster stays (the big
            // one), saying so, with Try again.
            if (!got && stillOpen()) videoFailed(it.path)
        }
    }

    suspend fun currentImage(): Bitmap? {
        val st = _state.value
        val idx = st.openIndex ?: return null
        return imageOf(st.items.getOrNull(idx) ?: return null)
    }

    // The best picture of [item] the phone has: its full size, its big
    // thumbnail, its tile.
    private suspend fun imageOf(item: Item): Bitmap? {
        val st = _state.value
        st.hiResImages[item.path]?.let { return it }
        st.bigThumbs[item.path]?.let { b -> withContext(Dispatchers.Default) { decodeBitmap(b) } }?.let { return it }
        return st.thumbKeyOf(item)?.let { thumbs.load(it) }?.let { decodeBitmap(it) } ?: item.preview
    }

    /** Issue #9: write the loaded image to a temp file and hand it to the share sheet. */
    suspend fun shareCurrentPhoto(context: Context) {
        val img = currentImage() ?: run { alert(S.appPhotosNoticeNotLoaded()); return }
        try {
            // One at a time: the last share's picture goes (the share sheet
            // has handed it over by now); what's left goes at the next start.
            val tmp = withContext(Dispatchers.IO) {
                TempFiles.clear(context.cacheDir, TempFiles.Kind.SHARE)
                TempFiles.file(context.cacheDir, TempFiles.Kind.SHARE, "jpg").also { f -> f.outputStream().use { img.compress(Bitmap.CompressFormat.JPEG, 90, it) } }
            }
            Share.file(context, tmp, "image/jpeg")
        } catch (e: Exception) { alert(S.appPhotosNoticeShareFailed("${e.message}")) }
    }

    /**
     * Issue #9, #201: the open photo or video saved to the phone's own
     * library (MediaStore, no permission needed on API 29+) as the original
     * file (saveOriginal), so it keeps its date, place and content: the
     * photo sync then finds the same hash and Images still shows it once,
     * at its own date. The Save button spins meanwhile (State.saving), then
     * shows a check mark - no alert any more (owner, 2026-11-13) - for as
     * long as the view model lives, by content (State.savedToPhone): paged
     * back to, it shows it again, and an edit of it can be saved too. The
     * view model's own work, so closing the viewer doesn't cut a big video
     * short. Only a type the phone's library refuses is saved as the
     * picture shown, as a JPEG, as before.
     */
    fun saveToPhotos(context: Context) {
        val st = _state.value
        if (st.saving) return
        val item = st.openIndex?.let { st.items.getOrNull(it) } ?: return
        // Saved already: no second copy.
        if (SaveToPhone.key(item.hash, item.path) in st.savedToPhone) return
        val app = context.applicationContext
        _state.update { it.copy(saving = true) }
        scope.launch {
            try {
                val saved = try { saveOriginal(app, item); true } catch (_: UnsupportedType) { saveShownImage(app, item) }
                if (saved) markSaved(item)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                alert(saveFailed(e))
            } finally {
                _state.update { it.copy(saving = false) }
            }
        }
    }

    /**
     * [item]'s original in the phone's library: its bytes as the device
     * keeps them, in 4 MiB ReadFile pieces (ChunkedDownload), through a temp
     * copy deleted after - named and typed as the device has it, DATE_TAKEN
     * the photo's date as Images shows it. UnsupportedType: the library
     * won't take its type, and nothing was saved. The viewer's Save and the
     * selection's Save to this phone.
     */
    private suspend fun saveOriginal(context: Context, item: Item) {
        val tmp = TempFiles.file(context.cacheDir, TempFiles.Kind.VIEWER, "save")
        try {
            val meta = ChunkedDownload.download(item.path, "", tmp)
            val mime = meta.mime.ifEmpty { item.mime }
            val name = item.path.substringAfterLast('/').ifEmpty { "otc-${System.currentTimeMillis()}" }
            withContext(Dispatchers.IO) {
                insertIntoLibrary(context, name, mime, item.created) { out -> tmp.inputStream().use { it.copyTo(out) } }
            }
        } finally {
            tmp.delete()
        }
    }

    // Saved in the phone's library from here: the viewer shows its check mark.
    private fun markSaved(item: Item) =
        _state.update { it.copy(savedToPhone = it.savedToPhone + SaveToPhone.key(item.hash, item.path)) }

    // The library won't take a file of this type.
    private class UnsupportedType : Exception()

    /**
     * A new entry in the phone's library - hidden (IS_PENDING) until
     * [write] has written all of it, removed if that fails - named [name],
     * of [mime], taken at [takenMs], in Pictures (or Movies) / Off The Cloud.
     */
    private fun insertIntoLibrary(context: Context, name: String, mime: String, takenMs: Long?, write: (java.io.OutputStream) -> Unit) {
        val video = mime.startsWith("video/")
        val collection = if (video) MediaStore.Video.Media.getContentUri(MediaStore.VOLUME_EXTERNAL_PRIMARY)
            else MediaStore.Images.Media.getContentUri(MediaStore.VOLUME_EXTERNAL_PRIMARY)
        val values = ContentValues().apply {
            put(MediaStore.MediaColumns.DISPLAY_NAME, name)
            put(MediaStore.MediaColumns.MIME_TYPE, mime)
            put(MediaStore.MediaColumns.RELATIVE_PATH, saveFolder(mime))
            put(MediaStore.MediaColumns.IS_PENDING, 1)
            if (takenMs != null) put(MediaStore.MediaColumns.DATE_TAKEN, takenMs)
        }
        val resolver = context.contentResolver
        val uri = try {
            resolver.insert(collection, values)
        } catch (_: IllegalArgumentException) {
            throw UnsupportedType()
        } ?: throw TextIOException(S.appFilesUnexpectedResponse())
        try {
            // No entry, or no way to write it, and no word why: the
            // library answered other than asked.
            val out = resolver.openOutputStream(uri) ?: throw TextIOException(S.appFilesUnexpectedResponse())
            out.use(write)
            resolver.update(uri, ContentValues().apply { put(MediaStore.MediaColumns.IS_PENDING, 0) }, null, null)
        } catch (e: Exception) {
            resolver.delete(uri, null, null)
            throw e
        }
    }

    // A type the library refuses: the picture shown, as a JPEG (the save
    // before #201) - [item]'s, whichever photo the viewer shows by now.
    // False when there is none to save yet (the alert says so).
    private suspend fun saveShownImage(context: Context, item: Item): Boolean {
        val img = if (item.mime.startsWith("video/")) null else imageOf(item)
        if (img == null) { alert(S.appPhotosNoticeNotLoaded()); return false }
        withContext(Dispatchers.IO) {
            val stem = item.path.substringAfterLast('/').substringBeforeLast('.').ifEmpty { "otc-${System.currentTimeMillis()}" }
            insertIntoLibrary(context, "$stem.jpg", "image/jpeg", item.created) { img.compress(Bitmap.CompressFormat.JPEG, 92, it) }
        }
        return true
    }

    /**
     * The viewer's Delete. Issue #201: [everyCopy] - "Delete all N copies",
     * for a photo the device holds at several paths. A refusal (a copy in
     * an upload-only folder, content changed since it was shown) deletes
     * nothing: the device's words say why, and the photo stays; changed,
     * the photos are asked for again.
     */
    fun deleteCurrentPhoto(everyCopy: Boolean = false) = scope.launch {
        val idx = _state.value.openIndex ?: return@launch
        val item = _state.value.items.getOrNull(idx) ?: return@launch
        try {
            val resp = call { it.setReqDelFile(delFileFor(item, everyCopy)) }
            if (resp.error) {
                alert(S.appPhotosNoticeDeleteFailed(resp.errorMessage))
                if (deleteChanged(resp)) contentChanged()
                return@launch
            }
        } catch (e: Exception) { alert(S.appPhotosNoticeDeleteFailed("${e.message}")); return@launch }
        // Also on this phone? Asked once the device has deleted it.
        deletedOnDevice(listOf(DeletedOnDevice(item.hash, item.copies, everyCopy)))
        val at = _state.value.items.indexOfFirst { it.id == item.id }
        removeDeleted(setOf(item.path))
        if (_state.value.items.isEmpty()) closeModal() else open(minOf(if (at >= 0) at else idx, _state.value.items.size - 1))
        onDeleted?.invoke()
        countsChanged()
    }

    /**
     * Issue #201: a path held other content than its tile showed, so
     * nothing was deleted: the viewer closes and Images is asked for again
     * from where its search started - the jump's month after a jump (its
     * newer photos above it start over too), else the newest photo - with
     * its months and the open collection's count (the web's reloadGrid).
     * The selection stays. In Files, its folder is listed again.
     */
    private fun contentChanged() {
        if (_state.value.openIndex != null) closeModal()
        if (fixedList) { onDeleted?.invoke(); return }
        // The map's places hold what was deleted.
        places.libraryChanged()
        val jump = jumpBefore
        if (jump != null) {
            searchJob?.cancel()
            searchJob = scope.launch { performJump(jump) }
            reloadDateBuckets()
        } else restartSearch()
        if (_state.value.activeGroup != null) scope.launch { loadGroups() }
    }

    /**
     * Photos the device deleted ([paths]): off the grid and the selection,
     * their thumbnails off the phone, and each one's search (issue #194)
     * counts one photo fewer - one tile per photo since #201. [keepThumbs]:
     * photos still on the device, only out of the open collection.
     */
    private suspend fun removeDeleted(paths: Set<String>, keepThumbs: Boolean = false) {
        val gone = _state.value.items.filter { it.path in paths }
        for (i in gone) {
            if (i.hash.isNotEmpty() && !keepThumbs) thumbs.discard(i.hash)
            if (i.up) upHave = maxOf(0, upHave - 1) else downHave = maxOf(0, downHave - 1)
        }
        // Picks off the grid: only their thumbnails (no search on now counted them).
        val away = pickedAway
        if (!keepThumbs) for ((p, i) in away) if (p in paths && i.hash.isNotEmpty()) thumbs.discard(i.hash)
        pickedAway = away - paths
        _state.update { st -> st.copy(items = st.items.filter { it.path !in paths }, selected = st.selected - paths) }
        // A drag begun meanwhile doesn't bring them back (issue #200).
        dragSelection?.forget { it in paths }
    }

    // Photos deleted from Images: the months' counts (the headers, the
    // scrubber) and the open collection's count follow.
    private fun countsChanged() {
        if (fixedList) return
        places.libraryChanged()
        refillIfEmptied()
        reloadDateBuckets()
        if (_state.value.activeGroup != null) scope.launch { loadGroups() }
    }

    // ---- Photo edit: the editor (PhotoEditor.kt) and Revert to Original ----

    /**
     * The viewer's Edit: the editor opens over the open photo - one the
     * device can edit (PhotoEdit.editable) - or the cut screen over the open
     * video, one the device can cut (VideoEdit.editable, VideoEditor.kt).
     */
    fun openEditor() {
        val st = _state.value
        val item = st.openIndex?.let { st.items.getOrNull(it) } ?: return
        if (!(PhotoEdit.editable(item) || VideoEdit.editable(item)) || st.editBusy != null) return
        _state.update { it.copy(editing = true, editError = null) }
    }

    /** The editor's Cancel (or Discard): it closes, the photo as it was - never while its Save is on its way. */
    fun closeEditor() {
        if (_state.value.editBusy == EditBusy.SAVING) return
        _state.update { it.copy(editing = false, editError = null) }
    }

    /** The editor's error was read: Save can be tried again. */
    fun editErrorShown() = _state.update { it.copy(editError = null) }

    /** The viewer's note about a saved copy has had its few seconds. */
    fun editNoteShown() = _state.update { it.copy(editNote = null) }

    /**
     * How many paths on the device hold the open photo (GetEditState): what
     * Replace Photo and Revert to Original ask about first. 1 when the
     * device can't say - no answer, an error, a device before photo edits -
     * and then nobody is asked about copies.
     */
    suspend fun openCopies(): Int {
        val path = openPath() ?: return 1
        return try {
            PhotoEdit.copies(ask("edit", OTCConnection.LIST_TIMEOUT_MS) { it.setReqGetEditState(GetEditState.newBuilder().setPath(path)) })
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) { 1 }
    }

    /**
     * The editor's Save: EditImage for the open photo as it was shown (its
     * hash) - [turns] quarter turns clockwise, then [crop] of the turned
     * photo; [asCopy]: a new photo next to it, else the photo replaced
     * ([everyCopy]: at every path holding it). Saving… meanwhile, the editor
     * waiting; the view model's own work, so nothing cuts it short. Done,
     * the editor closes: a replaced photo is shown as the device has it now
     * (showEdited), a copy is named in the viewer's note and joins the
     * photos behind (copySaved). Refused, the device's words (else
     * edit.failed) in the editor, which stays open to try again - except
     * "changed": the path holds other content than was shown, so, as after
     * a delete refused for it, the viewer closes saying so and the photos
     * are asked for again.
     */
    fun saveEdit(turns: Int, crop: CropRect, asCopy: Boolean, everyCopy: Boolean = false): Job? =
        saveOpenEdit(
            asCopy, { b, item -> b.setReqEditImage(PhotoEdit.request(item.path, item.hash, turns, crop, asCopy, everyCopy)) },
            // Until its full size comes: the picture the editor showed,
            // turned and cut as the device did it.
            shown = { item -> imageOf(item)?.let { src -> withContext(Dispatchers.Default) { editedPicture(src, turns, crop) } } },
        )

    /**
     * The cut screen's Save (VideoEditor.kt): EditVideo for the open video
     * as it was shown (its hash), from [start] to [end] seconds of a video
     * [length] long (an end at its end goes as 0, VideoEdit.request);
     * [asCopy]: a new video next to it, else the video replaced
     * ([everyCopy]: at every path holding it). The rest is saveEdit's -
     * Saving…, a copy named, a refusal in the cut screen, "changed" - with
     * no picture made on the phone: a replaced video is the device's new
     * content, its stream and thumbnail asked for by its new hash
     * (showEdited, as it opens again). The socket's own time (30 minutes,
     * as a post's publication), as every edit's: the device reads the
     * whole video for it, a minute or more for a long 4K one on a Pi.
     */
    fun saveCut(start: Double, end: Double, length: Double?, asCopy: Boolean, everyCopy: Boolean = false): Job? =
        saveOpenEdit(asCopy, { b, item -> b.setReqEditVideo(VideoEdit.request(item.path, item.hash, start, end, length, asCopy, everyCopy)) })

    // An edit of the open item sent ([request], with the item as shown),
    // and what its answer leads to - saveEdit's, saveCut's. [shown]: the
    // picture a replaced item shows until its own comes (none: the spinner,
    // or its poster).
    private fun saveOpenEdit(asCopy: Boolean, request: (ReqEnvelope.Builder, Item) -> Unit, shown: suspend (Item) -> Bitmap? = { null }): Job? {
        val st = _state.value
        if (st.editBusy != null) return null
        val item = st.openIndex?.let { st.items.getOrNull(it) } ?: return null
        _state.update { it.copy(editBusy = EditBusy.SAVING, editError = null) }
        return scope.launch {
            try {
                when (val answer = editAnswer(S.appPhotosEditFailed()) { request(it, item) }) {
                    is EditAnswer.Done -> if (asCopy) {
                        _state.update { it.copy(editing = false) }
                        copySaved(item, answer.file)
                    } else {
                        val picture = shown(item)
                        _state.update { it.copy(editing = false) }
                        showEdited(item, answer.file, picture)
                    }
                    is EditAnswer.Refused -> if (answer.code == DELETE_CHANGED) {
                        _state.update { it.copy(editing = false) }
                        alert(answer.text)
                        contentChanged()
                    } else _state.update { it.copy(editError = answer.text) }
                }
            } finally {
                _state.update { it.copy(editBusy = null) }
            }
        }
    }

    /**
     * The viewer's Revert to Original: RevertImage for the open photo as it
     * was shown ([everyCopy]: at every path holding the edit), Reverting…
     * meanwhile. Done, the original is shown in the edit's place
     * (showEdited); refused, the device's words (else edit.revert_failed) in
     * the viewer's alert, as a delete's - "changed" closing the viewer and
     * asking for the photos again, as for a delete.
     */
    fun revertOpen(everyCopy: Boolean = false): Job? {
        val st = _state.value
        if (st.editBusy != null) return null
        val item = st.openIndex?.let { st.items.getOrNull(it) } ?: return null
        if (!PhotoEdit.revertable(item)) return null
        _state.update { it.copy(editBusy = EditBusy.REVERTING) }
        return scope.launch {
            try {
                when (val answer = editAnswer(S.appPhotosEditRevertFailed()) { it.setReqRevertImage(PhotoEdit.revertRequest(item.path, item.hash, everyCopy)) }) {
                    is EditAnswer.Done -> showEdited(item, answer.file)
                    is EditAnswer.Refused -> {
                        alert(answer.text)
                        if (answer.code == DELETE_CHANGED) contentChanged()
                    }
                }
            } finally {
                _state.update { it.copy(editBusy = null) }
            }
        }
    }

    // An EditImage or a RevertImage, and what its answer means: [failed]
    // when none came (the connection dropped, no word why).
    private suspend fun editAnswer(failed: UiText, build: (ReqEnvelope.Builder) -> Unit): EditAnswer = try {
        PhotoEdit.answer(call(build), failed)
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) { EditAnswer.Refused("", failed) }

    /**
     * [old] is [f] on the device now - an edit replaced it, or Revert put
     * the original back - and the viewer shows that in its place, by the
     * answer: its new hash brings its own full size and thumbnail - a
     * video's stream too, a cut keeping its path - ([shown] meanwhile, the
     * picture as edited, else the spinner), and its path may
     * be another (a HEIC become a JPEG, and back). What the viewer held of
     * the old content at either path goes, and the hearts and Info are
     * asked for again. Images' tile behind follows it (its thumbnail asked
     * for as it shows); a fixed list's screen lists again what is behind
     * (the folder, a memory's photos, the map) and Images, another screen,
     * asks for its photos again, as Files does when a folder leaves Images.
     */
    private fun showEdited(old: Item, f: PbFile, shown: Bitmap? = null) {
        val at = swapItem(old, f, shown)
        if (at >= 0 && _state.value.openIndex == at) open(at)
        if (fixedList) {
            onDeleted?.invoke()
            ImagesChanged.bump()
        } else {
            // The map's photos and the collections' covers hold the old content.
            places.libraryChanged()
            if (_state.value.activeGroup != null || _state.value.groupsLoaded) scope.launch { loadGroups() }
        }
    }

    // [old] becomes [f] in the grid, where it is ([shown]: its picture
    // until its own comes) - its place kept, its month and date kept where
    // the answer has none, picked if it was - and what was held of the old
    // content at either path goes. Its index, -1 when it isn't there.
    private fun swapItem(old: Item, f: PbFile, shown: Bitmap? = null): Int {
        val at = _state.value.items.indexOfFirst { it.id == old.id }
        val gone = setOf(old.path, f.path)
        hiResOrder.removeAll(gone)
        if (bigThumbFor in gone) stopBigThumb()
        if (at < 0) return at
        val made = itemOf(f, null, ZoneId.systemDefault(), old.up)
        // What the answer leaves out stays as the photo had it.
        val fresh = made.copy(month = made.month ?: old.month, created = made.created ?: old.created, preview = shown)
        _state.update { s ->
            s.copy(
                items = s.items.toMutableList().also { it[at] = fresh },
                hiResImages = s.hiResImages - gone, bigThumbs = s.bigThumbs - gone, thumbKeys = s.thumbKeys - gone,
                favourites = s.favourites - gone, unplayable = s.unplayable - gone,
                selected = if (old.path in s.selected) s.selected - old.path + f.path else s.selected,
            )
        }
        return at
    }

    /**
     * Compress (CompressDialog.kt): the device compressed these photos and
     * videos - each [results]' file is the content now at its path (a new
     * hash, original_removed set, maybe a new name: a PNG becomes .jpg) -
     * and the grid shows each in place of the tile it had, as after an
     * edit; a tile already showing it is left as it is. The map's photos
     * and the collections' covers follow.
     */
    fun compressed(results: List<CompressResult>) {
        var swapped = false
        for (r in results) {
            if (!r.hasFile()) continue
            val old = _state.value.items.firstOrNull { it.path == r.path && it.hash != r.file.hash } ?: continue
            // Every path that held the original holds this now: as many copies.
            val f = if (!r.file.hasCopies() && old.copies != null) r.file.toBuilder().setCopies(old.copies).build() else r.file
            if (swapItem(old, f) >= 0) swapped = true
        }
        if (!swapped || fixedList) return
        places.libraryChanged()
        if (_state.value.activeGroup != null || _state.value.groupsLoaded) scope.launch { loadGroups() }
    }

    /**
     * Save as Copy went through: [f] is the copy, next to [old] in its
     * folder with its date. The viewer stays on the photo and names the
     * copy for a few seconds. Images lists it next to the photo, at its
     * date, where it shows everything (a filter's search wouldn't bring it
     * yet: it has no tags, faces, place nor collection of its own until the
     * device has looked at it), and the months' counts follow; a fixed
     * list's screen lists again what is behind, and Images asks for its
     * photos again.
     */
    private fun copySaved(old: Item, f: PbFile) {
        _state.update { it.copy(editNote = S.appPhotosEditSavedCopy(PhotoEdit.fileName(f.path))) }
        if (fixedList) {
            onDeleted?.invoke()
            ImagesChanged.bump()
            return
        }
        val st = _state.value
        val everything = st.dateOrdered && st.selectedPeople.isEmpty() && st.activeGroup == null && st.activeArea == null
        if (everything && st.items.none { it.path == f.path }) {
            val made = itemOf(f, null, ZoneId.systemDefault(), old.up)
            val copy = made.copy(month = made.month ?: old.month, created = made.created ?: old.created)
            _state.update { s ->
                val at = s.items.indexOfFirst { it.id == old.id }
                if (at < 0) s else s.copy(items = s.items.toMutableList().also { it.add(at + 1, copy) })
            }
        }
        countsChanged()
    }

    fun toggleSelect(path: String) {
        if (path in _state.value.selected) pickedAway = pickedAway - path
        _state.update { st -> st.copy(selected = if (path in st.selected) st.selected - path else st.selected + path) }
    }

    /**
     * Issue #201: picked photos the grid no longer holds - a jump or a
     * reload replaced it while the selection stayed - as they were last
     * shown (keptPicks): what their delete sends (the content they were
     * shown with, every_copy by their copies) and what the copies
     * question counts, until a page shows them again. A photo that
     * changed meanwhile is refused again ("changed"), never deleted
     * unseen - as iOS's pickedAway and the web.
     */
    @Volatile private var pickedAway: Map<String, Item> = emptyMap()

    // The grid is about to be replaced and the selection stays.
    private fun keepPicks() {
        val st = _state.value
        pickedAway = keptPicks(pickedAway, st.items, st.selected)
    }

    /** The picked photos: as the grid shows them, else as last shown - what Delete asks about and sends. */
    fun pickedItems(): List<Item> {
        val st = _state.value
        return pickedByPath(st.items, pickedAway, st.selected).values.toList()
    }

    // Issue #200: the drag to select under way (DragSelect.kt), from a long press.
    private var dragSelection: DragSelection<String>? = null

    // The photos' paths in the grid's order, without copying them.
    private fun pathsOf(items: List<Item>): List<String> = items.keysView { it.path }

    /** A long press on [path]: it is selected, and a drag from it starts. */
    fun beginDragSelect(path: String) {
        val st = _state.value
        val sel = DragSelection(st.selected.toList(), path)
        dragSelection = sel
        sel.apply(pathsOf(st.items), path)?.let { next -> _state.update { it.copy(selected = next.toSet()) } }
    }

    /**
     * The drag reached [to]: every photo from the pressed one to it is
     * selected, besides what was before. False once the drag is over (the
     * pressed photo went away): the selection stays as it was then.
     */
    fun dragSelect(to: String): Boolean {
        val sel = dragSelection ?: return false
        sel.apply(pathsOf(_state.value.items), to)?.let { next -> _state.update { it.copy(selected = next.toSet()) } }
        return !sel.over
    }

    /** Whether the drag goes on: not once the pressed photo has gone from the grid. */
    fun dragGoesOn(): Boolean = dragSelection?.goesOn(pathsOf(_state.value.items)) ?: false

    /** The finger lifted: the selection stays as the drag left it. */
    fun endDragSelect() { dragSelection = null }

    /** Nothing selected any more (the pill's ×, Back, or leaving for People or Collections). */
    fun clearSelection() {
        dragSelection = null // a drag under way ends with it (Back mid-drag)
        pickedAway = emptyMap()
        if (_state.value.selected.isNotEmpty()) _state.update { it.copy(selected = emptySet()) }
    }

    /**
     * The selection's Delete. Issue #201: [everyCopy] - "Delete all N
     * copies" (one photo) or "Delete every copy" (several): every_copy for
     * those the device holds at several paths, a plain delete for the rest.
     * Each sends the content its tile showed. A refusal deletes nothing of
     * that photo: its tile stays, picked, and once all are done the alert
     * says why (deleteRefusalNotes). One whose content changed has the
     * photos asked for again - at the jump after one - with the months and
     * the open collection's count; else what was deleted updates them.
     */
    fun deleteSelected(everyCopy: Boolean = false): Job? {
        val st = _state.value
        val paths = st.selected.toList()
        // One at a time: a second Delete while one runs sent the same paths
        // again, and the refusals for those already gone read as failures.
        if (paths.isEmpty() || st.preparing != null) return null
        // The bar waits, its Delete a spinner, until every one is done.
        _state.update { it.copy(preparing = SelectionActionTask.DELETE) }
        return scope.launch {
            try { deleteEach(st, paths, everyCopy) } finally { _state.update { it.copy(preparing = null) } }
        }
    }

    private suspend fun deleteEach(st: State, paths: List<String>, everyCopy: Boolean) {
        // A pick no longer on the grid (a jump or a reload since): as it was last shown.
        val shown = pickedByPath(st.items, pickedAway, st.selected)
        val deleted = mutableSetOf<String>()
        val refusals = mutableListOf<DeleteRefusal>()
        for (p in paths) {
            // Never shown (nothing kept of it): its path alone.
            val req = shown[p]?.let { delFileFor(it, everyCopy) } ?: DelFile.newBuilder().setPath(p).build()
            try {
                val resp = call { it.setReqDelFile(req) }
                if (resp.error) {
                    refusals += DeleteRefusal(resp.errorCode, resp.errorMessage)
                    continue
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) { refusals += deleteFailed(e, online()); continue }
            deleted += p
        }
        // Also on this phone? Asked about what the device deleted.
        paths.filter { it in deleted }.map { DeletedOnDevice(shown[it]?.hash ?: "", shown[it]?.copies, everyCopy) }
            .takeIf { it.isNotEmpty() }?.let(deletedOnDevice)
        if (deleted.isNotEmpty()) removeDeleted(deleted)
        val notes = deleteRefusalNotes(refusals)
        if (notes.isNotEmpty()) _state.update { it.copy(alert = notes.first(), alertMore = notes.drop(1)) }
        // The grid again (it reloads the counts too), or what was deleted
        // off the counts.
        if (refusals.any { it.code == DELETE_CHANGED }) contentChanged()
        else if (deleted.isNotEmpty()) countsChanged()
    }

    private suspend fun shareLink(): String? {
        val paths = _state.value.selected.toList()
        return try {
            val r = call { it.setReqShareFilesLink(ShareFilesLink.newBuilder().addAllPaths(paths)) }
            if (r.payloadCase == RespEnvelope.PayloadCase.RESP_SHARE_LINK) r.respShareLink.link else null
        } catch (e: Exception) { null }
    }

    fun shareSelected(context: Context) = scope.launch {
        _state.update { it.copy(preparing = SelectionActionTask.SHARE) }
        try { shareLink()?.let { Share.link(context, it) } ?: alert(S.appPhotosNoticeNoShareLink()) }
        finally { _state.update { it.copy(preparing = null) } }
    }

    fun downloadZip(context: Context) = scope.launch {
        _state.update { it.copy(preparing = SelectionActionTask.DOWNLOAD) }
        try { shareLink()?.let { Share.openInBrowser(context, it) } ?: alert(S.appPhotosNoticeNoDownloadLink()) }
        finally { _state.update { it.copy(preparing = null) } }
    }

    // The selection's Save to this phone under way: the pill's Cancel stops it.
    private var saveToPhoneJob: Job? = null

    /**
     * Save to this phone (SaveToPhone.kt, owner 2026-11-13): the picked
     * photos and videos, as the bar acts on them now (pickedItems), saved
     * in this phone's own library one at a time in that order, each as the
     * viewer's Save saves an original (saveOriginal) - a type the library
     * refuses fails here, with no picture in its place. What the library
     * holds already, what this view model saved and a second pick of the
     * same content are left out (SaveToPhone.plan). Meanwhile the bar waits
     * as during a delete, its Download a spinner, and the pill over it says
     * which one is being saved, with Cancel (State.savingToPhone); the view
     * model's own work, so closing the selection or leaving Images doesn't
     * stop it. Then the alert says how many failed and why the first did,
     * else the grid's note what was saved. The selection stays.
     */
    fun saveSelectedToPhone(context: Context) {
        val st = _state.value
        // One at a time: the bar waits for it, and a second can't start.
        if (st.selected.isEmpty() || st.preparing != null || saveToPhoneJob?.isActive == true) return
        val picked = pickedItems()
        val app = context.applicationContext
        _state.update { it.copy(preparing = SelectionActionTask.DOWNLOAD) }
        saveToPhoneJob = scope.launch {
            try {
                val plan = SaveToPhone.plan(picked, onThisPhone(picked), _state.value.savedToPhone)
                val total = plan.save.size
                var saved = 0
                var already = plan.already
                var failed = 0
                var why: UiText? = null
                for ((i, item) in plan.save.withIndex()) {
                    // The viewer's Save took it meanwhile: there already.
                    if (SaveToPhone.key(item.hash, item.path) in _state.value.savedToPhone) { already++; continue }
                    _state.update { it.copy(savingToPhone = SaveToPhone.Progress(i + 1, total)) }
                    try {
                        saveOriginal(app, item)
                        markSaved(item)
                        saved++
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: Exception) {
                        failed++
                        // A type the library won't take: which one, by name.
                        if (why == null) why = if (e is UnsupportedType) S.appPhotosDownloadUnsupported(item.path.substringAfterLast('/')) else saveFailedWhy(e)
                    }
                }
                // app.photos.download.failed, with a detail that is ours to word.
                if (why != null) alert(UiText.Plural(R.plurals.app_photos_download_failed, failed, listOf(failed, total, why)))
                else gridNote(SaveToPhone.note(saved, already), done = true)
            } finally {
                _state.update { it.copy(preparing = null, savingToPhone = null) }
            }
        }
    }

    /** The pill's Cancel: the download under way stops (its copy deleted), what was saved stays, and nothing is said. */
    fun cancelSaveToPhone() {
        saveToPhoneJob?.cancel()
    }

    // The hashes of [items] this phone's library holds (DeletePhoneCopyModel.inLibrary),
    // looked up off the main thread; none when that fails - then none is left out.
    private suspend fun onThisPhone(items: List<Item>): Set<String> = try {
        withContext(Dispatchers.IO) { DeletePhoneCopyModel.inLibrary(items.mapNotNullTo(HashSet()) { it.hash.ifEmpty { null } }) }
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) {
        emptySet()
    }

    fun alert(m: UiText) = _state.update { it.copy(alert = m, alertMore = emptyList()) }
    fun dismissAlert() = _state.update { it.copy(alert = null, alertMore = emptyList()) }

    // Why a save failed: our words, the system's or the device's - and
    // where none came, that the answer wasn't what was asked for. The
    // viewer's Save and the selection's Save to this phone.
    private fun saveFailedWhy(e: Exception): UiText = when (e) {
        is TextIOException -> e.text
        is WSClient.RequestTimeout -> e.text
        else -> e.message?.takeIf { it.isNotEmpty() }?.let { UiText.Raw(it) } ?: S.appFilesUnexpectedResponse()
    }

    // The viewer's Save failed, and why: app.photos.notice.save_failed,
    // with a detail that is ours to word.
    private fun saveFailed(e: Exception): UiText = UiText.Res(R.string.app_photos_notice_save_failed, listOf(saveFailedWhy(e)))

    companion object {
        // While the scrubber is dragged, a month that hasn't loaded shows
        // this many grey tiles at most: enough to read as "a lot", not
        // thousands of views (the web's cMaxPlaceholders).
        const val MAX_PLACEHOLDERS = 300

        /** Whose date buckets: the people, the open collection and the map's area (tags never change them). */
        fun bucketsKeyOf(people: List<String>, groupId: String, area: PlaceArea? = null) =
            "${people.joinToString(",")}|$groupId" + (area?.let { "|${it.south},${it.west},${it.north},${it.east}" } ?: "")
    }
}

/**
 * Runs [attempt] until it succeeds (true), waiting [firstMs] after the first
 * failure and twice as long after each next one, up to [maxMs] - the web's
 * usePageRetry - and only while [stillWanted] after each wait. [waitFirst]:
 * the first attempt failed already (the caller's), so the wait comes first.
 * True once an attempt succeeded, false when it was no longer wanted.
 */
internal suspend fun retryWithBackoff(
    firstMs: Long = 1_000, maxMs: Long = 10_000,
    stillWanted: () -> Boolean = { true },
    sleep: suspend (Long) -> Unit = { delay(it) },
    waitFirst: Boolean = false,
    attempt: suspend () -> Boolean,
): Boolean {
    var wait = firstMs
    var tryNow = !waitFirst
    while (true) {
        if (tryNow && attempt()) return true
        tryNow = true
        sleep(wait)
        if (!stillWanted()) return false
        wait = minOf(wait * 2, maxMs)
    }
}

/**
 * Whether a page that went on with a jump's search (by its token) came from
 * a search the device started again: one that no longer holds the token
 * (unused for five minutes, or a restart) searches again without the jump's
 * cutoff, from the newest photo. A held token comes back as it was sent;
 * the last page of either has none, and then the photos tell - newer than
 * the cutoff, or already on the screen. [files]: each one's date (epoch ms,
 * null without one) and path. The web's lostCutoff.
 */
fun lostCutoff(files: List<Pair<Long?, String>>, token: String, sent: String, cutoffMs: Long, shown: Set<String>): Boolean {
    if (token.isNotEmpty()) return token != sent
    if (files.any { (created, _) -> created != null && created > cutoffMs }) return true
    return files.any { (_, path) -> path in shown }
}

/** An instant (epoch ms) as the protocol's Timestamp. */
internal fun timestampOf(ms: Long): Timestamp =
    Timestamp.newBuilder().setSeconds(Math.floorDiv(ms, 1000L)).setNanos(Math.floorMod(ms, 1000L).toInt() * 1_000_000).build()

// Issue #194: once the person has scrolled up after a jump, a row with a
// photo among the first this many drawn asks for newer ones (the downward
// search's 12 from the end, iOS's and the web's 12 from the top).
internal const val UP_NEAR = 12

/**
 * [page]'s photos not on the grid already ([shown]) - by content where its
 * hash is known (issue #194: between searches a photo's oldest copy can
 * change, and it can then come from either half), else as the same entry.
 */
internal fun withoutShown(page: List<PhotoGalleryViewModel.Item>, shown: List<PhotoGalleryViewModel.Item>): List<PhotoGalleryViewModel.Item> {
    val ids = shown.mapTo(HashSet()) { it.id }
    val hashes = shown.mapNotNullTo(HashSet()) { it.hash.ifEmpty { null } }
    // Nor twice from one page.
    return page.filter { it.id !in ids && (it.hash.isEmpty() || it.hash !in hashes) }.distinctBy { it.hash.ifEmpty { it.id } }
}

/**
 * Issue #201: what deleting [items] from Images asks. PLAIN - the usual
 * confirmation (no copies, or a device that doesn't count them); SINGLE -
 * one photo held at several paths: only this copy, or all of them;
 * SEVERAL - a selection where some have copies: only these, or every copy.
 */
enum class CopiesAsk { PLAIN, SINGLE, SEVERAL }

fun copiesAsk(items: List<PhotoGalleryViewModel.Item>, count: Int = items.size): CopiesAsk = when {
    // [count]: how many are being deleted - a selection can hold picks no
    // longer on the grid (another search since), of which nothing is known.
    count == 1 && items.size == 1 && (items[0].copies ?: 0) > 1 -> CopiesAsk.SINGLE
    count > 1 && items.any { (it.copies ?: 0) > 1 } -> CopiesAsk.SEVERAL
    else -> CopiesAsk.PLAIN
}

/** Issue #201: how many of [items] have other copies on the device (the several-text's count). */
fun withCopies(items: List<PhotoGalleryViewModel.Item>): Int = items.count { (it.copies ?: 0) > 1 }

/**
 * Issue #201: the grid ([items]) is about to be replaced while the
 * selection ([selected]) stays: the picked photos it shows, as shown, join
 * those kept from before ([away]) that are still picked - none once
 * nothing is. Without their picture (Files' viewer only has one).
 */
internal fun keptPicks(
    away: Map<String, PhotoGalleryViewModel.Item>, items: List<PhotoGalleryViewModel.Item>, selected: Set<String>,
): Map<String, PhotoGalleryViewModel.Item> {
    if (selected.isEmpty()) return emptyMap()
    val kept = away.filterTo(LinkedHashMap()) { it.key in selected }
    for (i in items) if (i.path in selected) kept[i.path] = if (i.preview == null) i else i.copy(preview = null)
    return kept
}

/**
 * Issue #201: the picked photos ([selected]) by path - as the grid
 * ([items]) shows them (a page that brought one back: its content now),
 * else as they were last shown ([away], keptPicks). A pick in neither is
 * left out.
 */
internal fun pickedByPath(
    items: List<PhotoGalleryViewModel.Item>, away: Map<String, PhotoGalleryViewModel.Item>, selected: Set<String>,
): Map<String, PhotoGalleryViewModel.Item> {
    val picked = LinkedHashMap<String, PhotoGalleryViewModel.Item>()
    if (selected.isEmpty()) return picked
    for (i in items) if (i.path in selected) picked.putIfAbsent(i.path, i)
    for ((p, i) in away) if (p in selected) picked.putIfAbsent(p, i)
    return picked
}

/**
 * Issue #201: the delete for [item]: its path, with the content shown for
 * it (DelFile.hash: the device refuses it as "changed" if the path holds
 * other content now), and [everyCopy] only where the device counted copies
 * - a device that doesn't would delete just the path while the dialog said all.
 */
fun delFileFor(item: PhotoGalleryViewModel.Item, everyCopy: Boolean): DelFile {
    val b = DelFile.newBuilder().setPath(item.path)
    if (item.hash.isNotEmpty()) b.hash = item.hash
    if (everyCopy && (item.copies ?: 0) > 1) b.everyCopy = true
    return b.build()
}

/** Issue #201: the path holds other content than the tile showed: the grid is asked for again. */
internal fun deleteChanged(resp: RespEnvelope): Boolean = resp.error && resp.errorCode == DELETE_CHANGED

// Issue #201: DelFile's refusals - the path holds other content than the
// tile showed; a copy is in an upload-only folder (every_copy).
internal const val DELETE_CHANGED = "changed"
internal const val DELETE_COPY_UPLOAD_ONLY = "copy_upload_only"

/**
 * Issue #201: a photo of the selection's Delete that wasn't deleted: the
 * device's error_code ("" when no answer came) and its words - or, when no
 * answer came, why in the app's words ([why], [deleteFailed]).
 */
data class DeleteRefusal(val code: String, val said: String, val why: UiText? = null) {
    /** What the note says of it: "Delete failed: " and the device's words, or why no answer came. */
    internal fun note(): UiText = if (why != null) UiText.Res(R.string.app_photos_notice_delete_failed, listOf(why)) else S.appPhotosNoticeDeleteFailed(said)
}

/**
 * A delete that got no answer ([e] thrown: no connection, none in time),
 * Images' and Files': why, in the app's words and language
 * (OTCConnection.describe; [online]: the phone has a network) - the
 * network stack's own English ("Failed to connect to /192.168.1.20:8080",
 * a bare EOFException) used to reach the note, in every language.
 */
internal fun deleteFailed(e: Throwable, online: Boolean): DeleteRefusal = DeleteRefusal("", "", OTCConnection.describe(e, online))

/**
 * Issue #201: what the selection's Delete says about the photos it
 * couldn't delete ([refusals]), as the web's: one - its own words, the
 * device's message as it came ("Delete failed: …"); two or more - summed
 * up per kind: those whose content changed since they were shown and
 * those with a copy in an upload-only folder, each counted
 * (app.photos.notice.delete_changed, delete_copy_upload_only); any other
 * refusal in the device's words, each text once (as iOS's keptText). One
 * paragraph each, in that order; none when everything was deleted.
 */
fun deleteRefusalNotes(refusals: List<DeleteRefusal>): List<UiText> {
    if (refusals.isEmpty()) return emptyList()
    if (refusals.size == 1) return listOf(refusals[0].note())
    val changed = refusals.count { it.code == DELETE_CHANGED }
    val copies = refusals.count { it.code == DELETE_COPY_UPLOAD_ONLY }
    val others = refusals.filter { it.code != DELETE_CHANGED && it.code != DELETE_COPY_UPLOAD_ONLY }.map { it.note() }.distinct()
    return buildList {
        if (changed > 0) add(S.appPhotosNoticeDeleteChanged(changed))
        if (copies > 0) add(S.appPhotosNoticeDeleteCopyUploadOnly(copies))
        addAll(others)
    }
}

/** Favourites: the paths whose hearts are asked for as the photo at [index] shows - its own and its neighbours'. */
internal fun favouritePaths(items: List<PhotoGalleryViewModel.Item>, index: Int): List<String> =
    (index - 1..index + 1).mapNotNull { items.getOrNull(it)?.path }.distinct()

/**
 * Favourites: every tile of [item]'s photo among [items], its own path
 * first - a member is a photo (by its hash), so one heart is all of them.
 */
internal fun samePhoto(items: List<PhotoGalleryViewModel.Item>, item: PhotoGalleryViewModel.Item): List<String> =
    if (item.hash.isEmpty()) listOf(item.path)
    else (listOf(item.path) + items.filter { it.hash == item.hash }.map { it.path }).distinct()

/** Favourites: the paths of [items] whose heart is known to be empty - what leaves its grid as the viewer closes. */
internal fun unfavourited(items: List<PhotoGalleryViewModel.Item>, favourites: Map<String, Boolean>): Set<String> =
    items.filter { favourites[it.path] == false }.mapTo(HashSet()) { it.path }

/**
 * What a SetFavourite answer means: null when the device took it, else the
 * viewer's note - the device's words (the demo device's refusal), else
 * favourite_failed (no answer, an older device's, or none in words).
 */
internal fun favouriteRefusal(resp: RespEnvelope?): UiText? = when {
    resp == null || resp.isUnknownPayload() -> S.appPhotosViewerFavouriteFailed()
    resp.payloadCase == RespEnvelope.PayloadCase.RESP_ACK && resp.respAck.ok -> null
    resp.payloadCase == RespEnvelope.PayloadCase.RESP_ACK -> deviceOr(resp.respAck.errorMsg, S.appPhotosViewerFavouriteFailed())
    resp.error -> deviceOr(resp.errorMessage, S.appPhotosViewerFavouriteFailed())
    else -> S.appPhotosViewerFavouriteFailed()
}

/**
 * Issue #201: where the viewer's Save puts an original of [mime] in the
 * phone's own library - a video with the videos, as the camera's are.
 */
internal fun saveFolder(mime: String): String = if (mime.startsWith("video/")) "Movies/Off The Cloud" else "Pictures/Off The Cloud"

/**
 * What Images shows in the grid's place (the web's PhotoGallery body):
 * GREY - the scrubber's month as grey tiles (dragged, or its jump on its
 * way); SKELETON - grey tiles while the first page is on its way (from the
 * moment a search starts: never a blank page); PROBLEM - the first page
 * failed and is being asked for again ("Couldn't load your photos" with
 * Try again: it stays up through the retries rather than flipping back to
 * grey tiles); EMPTY - nothing to show (emptyKind says which); PHOTOS - the
 * grid, a later page's failure at its end.
 */
enum class GalleryBody { GREY, SKELETON, PROBLEM, EMPTY, PHOTOS }

fun galleryBody(st: PhotoGalleryViewModel.State): GalleryBody = when {
    st.placeholderCount != null -> GalleryBody.GREY
    st.items.isNotEmpty() -> GalleryBody.PHOTOS
    st.pageProblem != null -> GalleryBody.PROBLEM
    st.loading || !st.endReached -> GalleryBody.SKELETON
    else -> GalleryBody.EMPTY
}

/** A person's name as shown: spaces tidied, "" for none (or no person). */
internal fun personName(p: Person?): String = p?.name?.replace(Regex("\\s+"), " ")?.trim() ?: ""

/** RemoveFromPerson: the photos with [hashes] off [personId], to [toPersonId] (null: matched to no one). */
internal fun removeFromPersonRequest(personId: String, hashes: List<String>, toPersonId: String?): RemoveFromPerson =
    RemoveFromPerson.newBuilder().setPersonId(personId).addAllHashes(hashes).also { if (toPersonId != null) it.toPersonId = toPersonId }.build()

/** The most a picture of the owner's own for a person's face may weigh (SetPersonCover.image): the device refuses more. */
internal const val PERSON_COVER_MAX_BYTES = 256 * 1024

/**
 * SetPersonCover for [personId]: the face of theirs in the photo with
 * [hash], a picture of the owner's own ([image]: the crop's JPEG), or,
 * with neither, the device's choice again.
 */
internal fun personCoverRequest(personId: String, hash: String? = null, image: ByteArray? = null): SetPersonCover =
    SetPersonCover.newBuilder().setPersonId(personId).also { b ->
        when {
            hash != null -> b.hash = hash
            image != null -> b.image = com.google.protobuf.ByteString.copyFrom(image)
        }
    }.build()

/** Use this face's photo among [picked]: the one picked, unless it is a video; null otherwise. */
internal fun coverPhoto(picked: Collection<PhotoGalleryViewModel.Item>): PhotoGalleryViewModel.Item? =
    picked.singleOrNull()?.takeIf { !it.mime.startsWith("video/") }

/** Whether [jpeg] is a picture the device takes for a face: a JPEG (its start marker) of at most [PERSON_COVER_MAX_BYTES]. */
internal fun personCoverFits(jpeg: ByteArray): Boolean =
    jpeg.size in 4..PERSON_COVER_MAX_BYTES && jpeg[0] == 0xFF.toByte() && jpeg[1] == 0xD8.toByte()

/**
 * What a SetPersonCover answer means: null when the device took it, else
 * the note - the device's words (a refusal, in the request's language; the
 * demo device's), else cover_failed (no answer, or none in words).
 */
internal fun personCoverRefusal(resp: RespEnvelope?): UiText? = when {
    resp == null -> S.appPhotosPersonCoverFailed()
    resp.payloadCase == RespEnvelope.PayloadCase.RESP_ACK && resp.respAck.ok -> null
    resp.payloadCase == RespEnvelope.PayloadCase.RESP_ACK -> deviceOr(resp.respAck.errorMsg, S.appPhotosPersonCoverFailed())
    resp.error -> deviceOr(resp.errorMessage, S.appPhotosPersonCoverFailed())
    else -> S.appPhotosPersonCoverFailed()
}

/** Not this person's question, for [count] photos off [person] (null: not in the people's list). */
fun notThisPersonTitle(person: Person?, count: Int): UiText {
    val name = personName(person)
    return if (name.isEmpty()) S.appPhotosPersonRemoveTitleUnnamed(count) else S.appPhotosPersonRemoveTitle(name, count)
}

/** The note once [count] photos left [from]: moved to [to] (named, or not), or taken off them. */
fun personTakenOffNote(count: Int, from: Person?, to: Person?): UiText {
    if (to != null) {
        val name = personName(to)
        return if (name.isEmpty()) S.appPhotosPersonMovedUnnamed(count) else S.appPhotosPersonMoved(count, name)
    }
    val name = personName(from)
    return if (name.isEmpty()) S.appPhotosPersonRemovedUnnamed(count) else S.appPhotosPersonRemoved(count, name)
}

/** Why there is nothing to show (the web's empty states; RATING: a rated collection's Show leaves none). */
enum class EmptyKind { COLLECTION, NO_MATCH, RATING, NO_PHOTOS }

fun emptyKind(st: PhotoGalleryViewModel.State): EmptyKind = when {
    st.chips.isNotEmpty() || st.selectedPeople.isNotEmpty() || st.activeArea != null || st.smartText != null -> EmptyKind.NO_MATCH
    st.rates && st.ratingShow != RatingShow.ALL -> EmptyKind.RATING
    st.activeGroup != null -> EmptyKind.COLLECTION
    else -> EmptyKind.NO_PHOTOS
}
