// SPDX-License-Identifier: AGPL-3.0-or-later
package cloud.offthe.otc.data

import android.content.Context
import cloud.offthe.otc.OTCApp
import cloud.offthe.otc.i18n.S
import cloud.offthe.otc.i18n.UiText
import cloud.offthe.otc.i18n.appSettingsSmartSearchDownloadNote
import cloud.offthe.otc.i18n.appSettingsSmartSearchDownloading
import cloud.offthe.otc.net.OTCConnection
import cloud.offthe.otc.proto.GetSettings
import cloud.offthe.otc.proto.RespEnvelope
import cloud.offthe.otc.proto.Settings
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged

/**
 * Where Smart search's model is, as the device's Settings say
 * (Settings.smart_search_model). Since release 152 the device downloads it,
 * about 400 MB, only once Smart search is first turned on. A device before
 * that says nothing - it had the model, or refuses turning Smart search on -
 * and is [Ready]: everything as before. iOS's SmartSearchModelState.
 */
sealed interface SmartSearchModelState {
    /** On the device: Smart search works. */
    data object Ready : SmartSearchModelState

    /** Not on the device, and nothing asked for it: turning Smart search on downloads it. */
    data object Missing : SmartSearchModelState

    /**
     * Being downloaded, [percent] 0-100 - or waiting to try again, with
     * [problem] saying why in the device's words (it tries again by itself).
     */
    data class Downloading(val percent: Int, val problem: String? = null) : SmartSearchModelState

    val isDownloading: Boolean get() = this is Downloading

    /**
     * What Settings' section says under its footer: the download note while
     * the model isn't there, how far the download is - or the device's words
     * for why it waits - while it comes, nothing once it is there.
     */
    fun words(): UiText? = when (this) {
        Ready -> null
        Missing -> S.appSettingsSmartSearchDownloadNote()
        is Downloading -> problem?.let { UiText.Raw(it) } ?: S.appSettingsSmartSearchDownloading(percent)
    }

    /** The progress bar's share (0-1) while downloading; null: no bar. */
    val progress: Float? get() = (this as? Downloading)?.let { it.percent / 100f }

    companion object {
        /** From the device's Settings; absent (a device before release 152): [Ready]. */
        fun of(s: Settings): SmartSearchModelState {
            if (!s.hasSmartSearchModel()) return Ready
            val m = s.smartSearchModel
            return when {
                m.ready -> Ready
                m.downloading -> Downloading(m.percent.coerceIn(0, 100), m.problem.trim().ifEmpty { null })
                else -> Missing
            }
        }

        /**
         * What TalkBack is told as Settings' section changes (a polite live
         * region): when the download starts (or starts again after a
         * problem), runs into a problem, and is done (as 100%) - never at
         * every percent. null: nothing new to say. [before] is null for the
         * first view, which isn't announced. The web's announcement().
         */
        fun announcement(before: SmartSearchModelState?, now: SmartSearchModelState): SmartSearchAnnouncement? {
            if (before == null) return null
            if (now is Downloading) {
                val problem = now.problem
                if (problem != null) return if (before is Downloading && before.problem == problem) null else SmartSearchAnnouncement.Problem(problem)
                return if (before is Downloading && before.problem == null) null else SmartSearchAnnouncement.Progress(now.percent)
            }
            if (now == Ready && before is Downloading) return SmartSearchAnnouncement.Progress(100)
            return null
        }
    }
}

/** What Settings' Smart search section has TalkBack say ([SmartSearchModelState.announcement]). */
sealed interface SmartSearchAnnouncement {
    /** The download started (again) at [percent], or is done (100). */
    data class Progress(val percent: Int) : SmartSearchAnnouncement
    /** Why the download waits, in the device's words. */
    data class Problem(val text: String) : SmartSearchAnnouncement

    fun text(): UiText = when (this) {
        is Progress -> S.appSettingsSmartSearchDownloading(percent)
        is Problem -> UiText.Raw(text)
    }
}

/**
 * Whether Smart search is on (finding photos by a description typed in the
 * search): the signed-in device has it (release 151) and it is on for this
 * user (Settings.smart_search_enabled: off by default in 151, on by default
 * from 152 - never assume either, the device says) - and, with it, where
 * its model is ([model], release 152). Told by the device's Settings -
 * asked once after sign-in with face recognition's (FaceRecognition.watch,
 * the same answer), whenever Settings loads (then every [POLL_EVERY_MS]
 * while the model downloads and Settings shows), and when Images' search
 * gets the focus while the model isn't there ([searchFocused]) -, by Settings'
 * switch, and by a search told "smart_search_off" (turned off on another
 * app) or "smart_search_downloading". PlacesSupport's twin. Only while it is
 * [searchable] does the search offer a text search, and only then is
 * SearchPhotos.text sent: a device before it would ignore the text and
 * answer the whole library.
 *
 * Until the device has answered, the switch this phone had last time
 * stands in (the same prefs file as face recognition's). null (never
 * answered, or Log Out): off. The model isn't kept: [SmartSearchModelState.Ready]
 * until the device says otherwise.
 *
 * Text in photos (release 180, Settings.text_in_photos_enabled: on unless
 * turned off) is kept here too ([textInPhotos]), from the same answers and
 * set at once by its own switch in Settings: while it is on the device
 * answers the words with the photos whose text holds them first, then
 * Smart search's - those photos alone with Smart search off or its model
 * not there yet -, so the text search is offered while either can answer
 * it. A refusal says neither can: Text in photos is off there too
 * ([textRefused]). iOS's SmartSearchSupport.textInPhotos.
 *
 * Notes (release 185, Settings.photo_notes: true on every device that has
 * them, absent before) are kept here as well ([photoNotes]), from the same
 * answers: such a device finds photos by the words of their notes, so it
 * always answers a text - the notes' matches first, alone while neither
 * Smart search nor Text in photos can - and never refuses one, and the
 * search always offers the text there. The viewer shows and edits a
 * photo's note only on such a device (PhotoNote.kt).
 */
object SmartSearchSupport {
    private const val PREFS = "otc_device_state"
    private const val KEY = "smart_search"
    private const val TEXT_KEY = "text_in_photos"
    private const val NOTES_KEY = "photo_notes"

    /** How often Settings asks where the model is while it downloads. */
    const val POLL_EVERY_MS = 3_000L

    /** Images' search asks where the model is, as it gets the focus, at most this often. */
    const val FOCUS_ASK_EVERY_MS = 5_000L

    const val OFF = "smart_search_off"
    const val UNAVAILABLE = "smart_search_unavailable"
    const val DOWNLOADING = "smart_search_downloading"

    private fun prefs() = OTCApp.instance.getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    private val _enabled = MutableStateFlow(remembered())
    /** true or false as the device said (or last said here); null: not known yet. False too on a device before it. */
    val enabled: StateFlow<Boolean?> = _enabled

    private val _model = MutableStateFlow<SmartSearchModelState>(SmartSearchModelState.Ready)
    /** Where the model is: Ready for a device before release 152, and after Log Out. */
    val model: StateFlow<SmartSearchModelState> = _model

    private val _textInPhotos = MutableStateFlow(remembered(TEXT_KEY))
    /** Text in photos' switch: true or false as the device said (or last said here); null: not known yet. False too on a device before it. */
    val textInPhotos: StateFlow<Boolean?> = _textInPhotos

    private val _photoNotes = MutableStateFlow(remembered(NOTES_KEY))
    /** Notes: true on a device that has them, false on one before them, as it said (or last said here); null: not known yet. */
    val photoNotes: StateFlow<Boolean?> = _photoNotes

    private fun remembered(key: String = KEY): Boolean? = try {
        val p = prefs()
        if (p.contains(key)) p.getBoolean(key, false) else null
    } catch (_: Exception) { null }

    /**
     * The free-text search is offered: Smart search on with its model
     * there, or Text in photos on ([text]) - either answers the words -, or
     * a device with notes ([notes]), which always answers them by the
     * photos' notes.
     */
    fun searchable(on: Boolean?, model: SmartSearchModelState, text: Boolean? = null, notes: Boolean? = null): Boolean =
        (on == true && model == SmartSearchModelState.Ready) || text == true || notes == true

    /** [searchable] now. */
    val searchable: Boolean get() = searchable(enabled.value, model.value, textInPhotos.value, photoNotes.value)

    /** [searchable] as it changes. */
    val searchableFlow: Flow<Boolean> get() =
        combine(enabled, model, textInPhotos, photoNotes) { on, m, text, notes -> searchable(on, m, text, notes) }.distinctUntilChanged()

    /**
     * Settings asks again (every [POLL_EVERY_MS]) while the switch is on and
     * the model is on its way: not once it is there, nor with the switch off.
     */
    fun polls(on: Boolean?, model: SmartSearchModelState): Boolean = on == true && model.isDownloading

    /**
     * Whether Images' search getting the focus asks where the model is: on,
     * the model not there yet, and not asked in the last [FOCUS_ASK_EVERY_MS]
     * ([lastAskedMs] null: never) - so the Smart row comes once the model is
     * there, without a visit to Settings.
     */
    fun asksOnFocus(on: Boolean?, model: SmartSearchModelState, lastAskedMs: Long?, nowMs: Long): Boolean =
        on == true && model != SmartSearchModelState.Ready && (lastAskedMs == null || nowMs - lastAskedMs >= FOCUS_ASK_EVERY_MS)

    private var focusAskedAt: Long? = null

    /** Images' search got the focus: asks the device's Settings when [asksOnFocus]. */
    suspend fun searchFocused(nowMs: Long = System.nanoTime() / 1_000_000, ask: suspend () -> Unit = { refresh() }) {
        if (!asksOnFocus(enabled.value, model.value, focusAskedAt, nowMs)) return
        focusAskedAt = nowMs
        ask()
    }

    /** What the device's Settings say: on or off - false for a device before Smart search (no smart_search_enabled). */
    fun verdict(s: Settings): Boolean = s.hasSmartSearchEnabled() && s.smartSearchEnabled

    /** What the device's Settings say of Text in photos: on or off - false for a device before it (no text_in_photos_enabled). */
    fun textVerdict(s: Settings): Boolean = s.hasTextInPhotosEnabled() && s.textInPhotosEnabled

    /** What the device's Settings say of notes: it has them - false for a device before them (no photo_notes). */
    fun notesVerdict(s: Settings): Boolean = s.hasPhotoNotes() && s.photoNotes

    /** A Settings answer: the switch and where the model is - Text in photos' switch, and whether the device has notes. */
    fun deviceSaid(s: Settings) {
        set(verdict(s))
        _model.value = SmartSearchModelState.of(s)
        setTextInPhotos(textVerdict(s))
        setPhotoNotes(notesVerdict(s))
    }

    /** Whether the device has notes, as its Settings said. */
    fun setPhotoNotes(on: Boolean) {
        try { prefs().edit().putBoolean(NOTES_KEY, on).apply() } catch (_: Exception) {}
        _photoNotes.value = on
    }

    /** The device's answer: its Settings, Settings' switch acknowledged, or a search told "smart_search_off". */
    fun set(on: Boolean) {
        try { prefs().edit().putBoolean(KEY, on).apply() } catch (_: Exception) {}
        _enabled.value = on
    }

    /** Text in photos' switch: the device's Settings, or Settings' switch acknowledged. */
    fun setTextInPhotos(on: Boolean) {
        try { prefs().edit().putBoolean(TEXT_KEY, on).apply() } catch (_: Exception) {}
        _textInPhotos.value = on
    }

    /**
     * The device refused a search's words (any of [Refused]): with Text in
     * photos on it would have answered them by the photos' text, so it is
     * off there - turned off on another app. Not known (null) stays so.
     */
    fun textRefused() {
        if (_textInPhotos.value == true) setTextInPhotos(false)
    }

    /**
     * Turned on where the model isn't, or a search told
     * "smart_search_downloading": on its way, until the device says more.
     */
    fun modelRequested() {
        if (!_model.value.isDownloading) _model.value = SmartSearchModelState.Downloading(0)
    }

    /** Asks the device's Settings, with no effect here; null when they didn't come. */
    suspend fun askSettings(): Settings? = try {
        val resp = OTCConnection.request { it.setReqGetSettings(GetSettings.getDefaultInstance()) }
        if (resp.payloadCase == RespEnvelope.PayloadCase.RESP_SETTINGS) resp.respSettings else null
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) { null }

    /** Asks the device's Settings again: the switch, and where the model is. Returns them, or null when they didn't come. */
    suspend fun refresh(): Settings? = askSettings()?.also { deviceSaid(it) }

    /** Why the device refused a search's words. */
    enum class Refused {
        /** Turned off (on another app): the switch goes off here too. */
        OFF,
        /** The device can't search by description: the switch stays. */
        UNAVAILABLE,
        /** The model is still on its way (release 152): the switch stays, and the device is asked where the model is. */
        DOWNLOADING,
    }

    /** A refusal: the device's words (null when it gave none), and why. */
    data class Refusal(val words: String?, val why: Refused)

    /** A SearchPhotos answer that refuses the text; null for any other answer. */
    fun refusal(resp: RespEnvelope?): Refusal? {
        if (resp == null || !resp.error) return null
        val why = when (resp.errorCode) {
            OFF -> Refused.OFF
            UNAVAILABLE -> Refused.UNAVAILABLE
            DOWNLOADING -> Refused.DOWNLOADING
            else -> return null
        }
        return Refusal(resp.errorMessage.ifEmpty { null }, why)
    }

    /** Log Out: the next device says for itself. */
    fun reset() {
        try { prefs().edit().remove(KEY).remove(TEXT_KEY).remove(NOTES_KEY).apply() } catch (_: Exception) {}
        _enabled.value = null
        _model.value = SmartSearchModelState.Ready
        _textInPhotos.value = null
        _photoNotes.value = null
        focusAskedAt = null
    }
}
