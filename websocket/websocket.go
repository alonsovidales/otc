// SPDX-License-Identifier: AGPL-3.0-or-later

package websocket

import (
	"context"
	crand "crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alonsovidales/otc/bridgeaccess"
	"github.com/alonsovidales/otc/cfg"
	"github.com/alonsovidales/otc/container"
	"github.com/alonsovidales/otc/dao"
	"github.com/alonsovidales/otc/devtext"
	"github.com/alonsovidales/otc/diskspace"
	facerecognition "github.com/alonsovidales/otc/face_recognition"
	filesmanager "github.com/alonsovidales/otc/files_manager"
	"github.com/alonsovidales/otc/i18n"
	"github.com/alonsovidales/otc/lantls"
	"github.com/alonsovidales/otc/log"
	"github.com/alonsovidales/otc/mediastream"
	"github.com/alonsovidales/otc/network"
	"github.com/alonsovidales/otc/profile"
	pb "github.com/alonsovidales/otc/proto/generated"
	"github.com/alonsovidales/otc/push"
	"github.com/alonsovidales/otc/session"
	"github.com/alonsovidales/otc/settings"
	"github.com/alonsovidales/otc/social"
	"github.com/alonsovidales/otc/staticassets"
	"github.com/alonsovidales/otc/status"
	"github.com/alonsovidales/otc/storage"
	"github.com/alonsovidales/otc/supervisor"
	"github.com/alonsovidales/otc/tailscalefunnel"
	"github.com/alonsovidales/otc/updater"
	"github.com/alonsovidales/otc/wsframe"
	"github.com/google/uuid"
	gorilla "github.com/gorilla/websocket"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	CEndpoint        = "/ws"
	cWorkerSleepSecs = 120

	// cCodeNotAuthenticated is Ack.code on the "you have no session here"
	// reply (issue #105). Clients key their sign-out handling off this
	// rather than the prose beside it.
	cCodeNotAuthenticated = "not_authenticated"

	// cCodeDuplicatedFile is RespEnvelope.error_code on an UploadFile,
	// FinishUpload or LinkFile refused because the path already holds
	// other content (filesmanager.ErrDuplicatedFile). The message beside
	// it stays as it was, ending in "Duplicated file", which is what apps
	// released before the code match. A BeginUpload, an UploadFile, a
	// FinishUpload or a LinkFile without override whose name another
	// file's differs from only by spaces at its end carries it too, with
	// its own message (filesmanager.SpacesNameError).
	cCodeDuplicatedFile = "duplicated_file"

	// cCodeCopyUploadOnly is RespEnvelope.error_code on a DelFile with
	// every_copy refused as a whole (issue #201,
	// filesmanager.CopyUploadOnlyError): a copy is in an upload-only
	// folder, which the message names, and nothing was deleted.
	cCodeCopyUploadOnly = "copy_upload_only"

	// cCodeContentChanged is RespEnvelope.error_code on a DelFile refused
	// because its hash (the content the client showed) is no longer what
	// the path holds (issue #201, filesmanager.ContentChangedError):
	// nothing was deleted, and the client refreshes before asking again.
	cCodeContentChanged = "changed"

	// Photo and video edits (EditImage, EditVideo, RevertImage):
	// cCodeNotEditable is content the device doesn't edit (a camera raw, an
	// animation; a video in a format it can't cut), or an update not
	// finished; cCodeNotEdited a revert of content that is no edit;
	// cCodeTooShort a cut keeping less than half a second. Nothing was
	// changed; the message says why.
	cCodeNotEditable = "not_editable"
	cCodeNotEdited   = "not_edited"
	cCodeTooShort    = "too_short"

	// Bridge connection pool. A connection is consumed for as long as the
	// bridge-side client that picked it up keeps its socket open — see
	// bridge/websocket/websocket.go's default case, which pins one pool
	// connection to a client for that client's *entire* session (every
	// message after the first reuses the same pairing), not just its first
	// request. A previous version of this comment claimed each connection
	// was released after one request; that hasn't been true since the
	// bridge started pinning connections for a whole session, and sizing
	// the pool as if it were (5 ready, assuming they'd cycle back quickly)
	// is exactly what caused "No available connections in the pool" under
	// completely ordinary use — a phone app, a Mac app, and a browser tab
	// each hold one connection for as long as they're open, not just for
	// the length of one round trip.
	//
	// Rather than dialing a fixed number once at startup and hoping it's
	// enough, this device keeps cBridgePoolTarget() ready at all times:
	// whenever the count of still-open (not yet consumed) connections
	// drops to cBridgePoolLowWater(), it opens enough more to reach target
	// again (see ensureBridgePool).
	//
	// cDefaultBridgePoolTarget is deliberately generous given the
	// per-session (not per-request) consumption above — it only costs one
	// idle websocket per spare slot. [otc] bridge-pool-target overrides it
	// for a device that legitimately needs more concurrent sessions than
	// that (a household with several people/devices talking to it through
	// the bridge at once).
	cDefaultBridgePoolTarget = 20
	cBridgePoolRefillBatch   = 4
)

// bridgeConnPool tracks this device's own accounting of its bridge
// connections — not the bridge's, which is separate, server-side state.
// available is how many of the connections this device has open right now
// are just sitting idle in the bridge's pool, not yet consumed for a
// relay; pending is how many dial+auth attempts are in flight or waiting
// out a retry backoff (counted toward the target too, so a slow dial or a
// sleeping retry doesn't cause a second, redundant refill - during an
// outage those used to pile up into hundreds of retry loops, and the pool
// grew to the bridge's per-device cap once it came back).
type bridgeConnPool struct {
	mu        sync.Mutex
	available int
	pending   int
	// consecutiveFailures drives the retry backoff below. Reset to zero
	// by every successful registration, so a device that is simply
	// reconnecting after a blip pays no penalty.
	consecutiveFailures int
	// wake is closed by the next successful registration, ending every
	// retry's backoff at once: the bridge is reachable again, and the
	// slots those retries hold should be filled now, not minutes later.
	wake chan struct{}
	// idle are the connections counted in available: registered, not yet
	// taken for a relay - what networkChanged closes.
	idle map[io.Closer]struct{}
}

// Retry backoff for failed bridge dials/registrations (see
// failedBridgeDial). This used to be a flat 0-3s retry, forever, with no
// regard for *why* the attempt failed - and some failures are permanent:
// a subdomain claimed by another registration answers "Invalid Secret"
// every time, and a device already at the bridge's per-device connection
// cap is refused every time. Retrying those ~1.5 times a second achieves
// nothing and actively hurts: one device in that state produced 2167
// rejected registrations in three minutes, which is what kept the bridge
// pinned at its cap and starved every other device - cala among them,
// which is how this was found.
//
// Exponential with jitter instead, so a transient failure still recovers
// in about a second while a permanent one settles into a background poke
// every few minutes.
var (
	cBridgeRetryBase = time.Second
	cBridgeRetryMax  = 5 * time.Minute
)

// bridgeRetryDelay is the wait before the nth consecutive retry, capped
// and jittered (jitter matters here because a device opens its whole pool
// at once - without it, 20 connections would fail and retry in lockstep
// forever).
func bridgeRetryDelay(consecutiveFailures int) time.Duration {
	delay := cBridgeRetryBase
	for i := 0; i < consecutiveFailures && delay < cBridgeRetryMax; i++ {
		delay *= 2
	}
	if delay > cBridgeRetryMax {
		delay = cBridgeRetryMax
	}
	// Full jitter over the computed window.
	return time.Duration(rand.Float64() * float64(delay))
}

// Manager Structure that provides HTTP access to manage all the different
// groups and shards on each grorup
type Manager struct {
	baseUrl      string
	dao          *dao.Dao
	upgrader     gorilla.Upgrader
	filesManager *filesmanager.Manager
	settings     *settings.Settings
	profile      *profile.Profile
	social       *social.Social
	push         *push.Push
	bridgePool   bridgeConnPool
	// sup is nil on a spawned child (see supervisor.ChildEnvVar) - only
	// the primary instance manages users, so every user-management RPC
	// below checks this is non-nil before doing anything (see
	// ReqGetInstanceRole's own doc comment for why that's not just a
	// cosmetic UI-side check).
	sup *supervisor.Supervisor
	// Issue #182: the bridge answering that this device's name is unknown.
	leave leaveState
	// staticPath (issue #95) is this instance's own built web assets
	// directory - the same one api.API serves directly over plain HTTP,
	// now also reachable over this connection via ReqGetStaticAsset so the
	// bridge can fetch a device's current assets on a browser's behalf
	// instead of keeping its own separate, driftable copy. See
	// staticassets.Resolve for the actual path-safety guarantee.
	staticPath string
	// activeConns counts real inbound client connections only (Listen,
	// below) - NOT this device's own outbound bridge-pool relay
	// connections (openBridgeConn), which use the same handleConnection
	// but aren't "usage" in the sense issue #82's per-user metrics mean.
	// Backs the primary's Users panel's "active connections" figure via
	// api's /internal/metrics endpoint.
	activeConns atomic.Int64
	// Issue #110: mints and serves the short-lived tokens behind
	// /media/<token>, the URL a video player streams from.
	media *mediastream.Server
	// Guards the one-shot thumbnail backfill (startBackfillOnce).
	backfillOnce sync.Once
	// pushSync runs syncPushRegistrationsToBridge one at a time (see
	// requestPushSync).
	pushSync struct {
		mu             sync.Mutex
		running, dirty bool
	}
	// Issue #190: the home-network TLS listener GetLocalEndpoint reports
	// (see SetLocalEndpoint). localSet tells a nil local (no listener)
	// from one api hasn't set yet.
	local    atomic.Pointer[lantls.Endpoint]
	localSet atomic.Bool
	// live is every connection being served, with what closes it: a
	// password change ends the others signed in (passwordChanged). liveMu
	// also orders a sign-in against a change (signIn).
	liveMu sync.Mutex
	live   map[*connHandler]func()
	// Issue #207 (unavailable.go): unavailable is the device without its
	// storage, answering every request storage_unavailable; bridgeHost
	// and poolTarget are its relay and pool size ("" and 0: [otc]'s); and
	// closed, once it stops, keeps its pool from dialling again.
	unavailable bool
	bridgeHost  string
	poolTarget  int
	closed      atomic.Bool
	// identity is the copy of this instance's bridge identity kept on the
	// boot disk for that mode (unavailable.go): its file, and what it last
	// wrote.
	identity struct {
		mu    sync.Mutex
		file  string
		saved bridgeIdentity
	}
}

// startBackfillOnce kicks off the missing-thumbnail repair the first
// time anyone signs in on this process. It needs the owner's key, so it
// can't run at startup, and it only ever needs to run once per process -
// see BackfillMissingThumbnails for what it repairs and why it exists.
func (mg *Manager) startBackfillOnce(ses *session.Session) {
	mg.backfillOnce.Do(func() {
		go func() {
			// Rating (release 163): the key pair a comment left through a
			// shared link is sealed to, made at the first sign-in that
			// finds it missing - rating a photo or sharing a rated
			// gallery makes it too (files_manager/rating.go).
			if err := mg.filesManager.EnsureRatingKeys(ses); err != nil && !errors.Is(err, dao.ErrSchemaBehind) {
				log.Error("could not make the rating key pair:", err)
			}
			// Issue #192: what an interrupted keep-out or show-again left,
			// first - it records in pending_analysis what goes back to
			// the analysis, which the resume below then queues.
			mg.filesManager.ReconcileOutOfImages(ses)
			// What a restart interrupted goes back in the processing lanes
			// first; the backfill leaves those files to them.
			mg.filesManager.ResumePendingAnalysis(ses)
			mg.filesManager.BackfillMissingThumbnails(ses)
			// Release 111: the small thumbnails, and big ones within the
			// cap on their longest side, for what was stored before -
			// once per device, in the background (thumbnail_pass.go).
			mg.filesManager.FitStoredThumbnails(ses)
			// Dates taken: what was stored before gets the date its
			// metadata says it was taken where its own is a later copy's -
			// once per database, before what goes by date below
			// (date_taken.go).
			mg.filesManager.BackfillDatesTaken(ses)
			// Places: the positions of what was stored before - once per
			// database, from the metadata alone (location_backfill.go).
			mg.filesManager.BackfillLocations(ses)
			// On this day: how what was stored before looks - from the
			// thumbnails, behind the uploads and the lanes (quality.go).
			mg.filesManager.BackfillQuality(ses)
			// People: the looks of the faces found before release 157,
			// after the photos' own (above), and everyone's face chosen
			// again from them (face_covers.go).
			mg.filesManager.BackfillFaceQuality(ses)
			// Smart search: what was stored before, described while it is
			// on (smart_search.go).
			mg.filesManager.BackfillEmbeddings(ses)
			// Text in photos and Pets: what was stored before, read and
			// looked at while each is on, once their models are here -
			// after Smart search, whose descriptions say which photos may
			// show a pet; last, as it waits for the models' download
			// (vision_backfill.go).
			mg.filesManager.BackfillVision(ses)
		}()
	})
	// Smart search: what its model's download left for a sign-in - every
	// sign-in, not only the first (smart_model.go) - never holding up the
	// answer. The same for Text in photos and Pets (vision_models.go).
	go mg.filesManager.SmartSearchSignedIn(ses)
	go mg.filesManager.VisionSignedIn(ses)
}

// Media is read by api's /media/{token} handler.
func (mg *Manager) Media() *mediastream.Server { return mg.media }

// ActiveConnections is read by api's /internal/metrics handler.
func (mg *Manager) ActiveConnections() int64 {
	return mg.activeConns.Load()
}

// fileSize is dao.FileSize, reachable where a parameter named dao hides
// the package.
var fileSize = dao.FileSize

// reconcileRatingSources gives the ratings stored before release 169 (or
// since by an older binary) their source's row: each link's visitors see
// theirs only (dao.ReconcileRatingSources). At start, before anything is
// served.
func reconcileRatingSources(d *dao.Dao) {
	if d == nil {
		return
	}
	if err := d.ReconcileRatingSources(); err != nil && !errors.Is(err, dao.ErrSchemaBehind) {
		log.Error("could not give the collections' ratings their sources:", err)
	}
}

func Init(baseUrl string, dao *dao.Dao, filesManager *filesmanager.Manager, sup *supervisor.Supervisor, staticPath string) (mg *Manager) {
	log.Debug("Init Websocket")
	initDemoMode()
	st, err := settings.Init(dao)
	if err != nil {
		log.Fatal("Error loading the settings", err)
	}
	pr, err := profile.Init(dao, st.Domain())
	if err != nil {
		log.Fatal("Error loading the profile", err)
	}
	ps, err := push.Init(dao)
	if err != nil {
		log.Fatal("Error initializing push notifications", err)
	}
	// Before the friend sync and the API can write a post's files.
	social.RemovePartialWrites(cfg.GetStr("otc", "unenc-storage-path"))
	mg = &Manager{
		baseUrl:      baseUrl,
		dao:          dao,
		filesManager: filesManager,
		sup:          sup,
		staticPath:   staticPath,
		media: mediastream.NewServer(
			mediastream.NewStore(),
			cfg.GetStr("otc", "storage-path"),
			cfg.GetStr("otc", "unenc-storage-path"),
		),
		settings: st,
		profile:  pr,
		push:     ps,
		social:   social.Init(dao, filesManager, st, pr, ps),
	}
	// No other site's page (origin.go), the device's own name on the
	// bridge among its names; Listen checks first.
	mg.upgrader = gorilla.Upgrader{CheckOrigin: mg.originAllowed}
	// Each rated link's visitors see their own ratings (release 169):
	// before anything is served, the bridge's pool included.
	reconcileRatingSources(dao)
	// Profile pictures within dao.MaxProfilePictureBytes (pictures.go): the
	// owner's own made small, the friends' stored before the cap dropped.
	go mg.fitStoredPictures()

	// Issue #62: whenever this device's own Push instance (used for social
	// notifications) prunes a stale subscription/token, re-sync the
	// bridge's copy too, so it doesn't keep a dead entry around between
	// explicit register/unregister calls. Async: sendWebPush/sendApns run
	// from the background friend-sync loop and shouldn't block on a
	// bridge round-trip.
	ps.OnChange = mg.requestPushSync
	ps.RelayMobile = mg.relayMobileToBridge
	// Localization: the language pushes are written in (push.Lang).
	ps.Language = st.PushLanguage
	// Pushes leave the friend sync's path: about one sync page of events
	// across a few friends fits before Notify falls back to sending inline.
	ps.StartAsync(256)

	// Issue #103: a local-only user's instance has no bridge-addr at all
	// (see supervisor.bridgeAddrFor), and dialing "wss:///ws" forever
	// would just be a hot retry loop against nothing. No relay configured
	// means no relay - the instance still serves normally on its own port.
	if !bridgeConfigured() {
		log.Info("no bridge-addr configured - this instance stays local-only")
		// Issue #207: no copy of an identity it no longer registers with.
		if wd, err := os.Getwd(); err == nil {
			forgetIdentity(wd)
		}
	} else {
		// The bridge's addresses, kept beside the run marker: a resolver
		// that stops answering (a home link saturated by an update's
		// downloads) no longer keeps the device off the bridge. The
		// identity's copy for the device without its storage beside them.
		if wd, err := os.Getwd(); err == nil {
			wsframe.KeepAddressesIn(filepath.Join(wd, ".bridge-addresses.json"))
			mg.identity.file = filepath.Join(wd, cIdentityFile)
		}
		mg.ensureBridgePool()
		// A cable plugged in or out, another Wi-Fi network: the pool's
		// idle connections went with the old route.
		go mg.watchNetwork(nil)
		// The users' addresses, on the primary: those created before the
		// bridge took them (user_domains.go).
		if sup != nil {
			go registerUserDomainsAtStart(dao)
		}
	}

	// Issue #62: re-sync on every startup too, not just on the next
	// register - the bridge's own copy of this device's push registrations
	// could otherwise stay stale forever after a bridge-side DB reset, or
	// simply never exist at all for a device that registered tokens before
	// this feature shipped.
	mg.requestPushSync()

	// Updates, the mirror's disks and the Wi-Fi: machine_alerts.go.
	startMachineAlerts(dao, ps, sup)

	// Stored videos reach ffmpeg (thumbnails, tags, metadata) through this
	// device's own stream on loopback: a short-lived media token over the
	// segmented file, so ffmpeg's range requests decrypt only what they
	// read - never the whole video in memory, never a plaintext temp file.
	if filesManager != nil && cfg.HasSection("otc-api") {
		port := cfg.GetInt("otc-api", "port")
		filesManager.SetVideoSource(func(ses *session.Session, file *pb.File) (string, func(), error) {
			token, _, err := mg.media.Store().Issue(mediastream.Resource{
				Kind: mediastream.KindLibraryFile, Path: file.Path, Hash: file.Hash,
				Mime: file.Mime, Size: fileSize(file), Keys: ses,
			})
			if err != nil {
				return "", func() {}, err
			}
			return fmt.Sprintf("http://127.0.0.1:%d/media/%s", port, token), func() { mg.media.Store().Revoke(token) }, nil
		})
	}

	rand.Seed(time.Now().UnixNano())

	go mg.backgroundWorker()

	return
}

// backgroundWorker Used to process all the tasks in background to sync with
// friend devices and so on
func (mg *Manager) backgroundWorker() {
	log.Debug("Background Worker")
	// Once, before the first friend sync (which may find a post's file
	// already there and use it): the plaintext copies of posts that were
	// never made (social/post_files.go). Off the start's path.
	if cfg.HasSection("otc") {
		mg.social.SweepUnusedPostFiles(cfg.GetStr("otc", "unenc-storage-path"))
	}
	for true {
		// Update friendship status
		mg.social.SyncWithFriends()
		time.Sleep(time.Duration(cWorkerSleepSecs) * time.Second)
	}
}

func (mg *Manager) closeWithError(conn *gorilla.Conn, id int32, err error) {
	log.Error("closing socket with error:", err)
	// Acknoledge the authentication
	respAuth := &pb.RespEnvelope{
		Id: id,
		Payload: &pb.RespEnvelope_RespAck{
			RespAck: &pb.Ack{
				Ok:       false,
				ErrorMsg: i18n.DevErrErrorDetail(err.Error()).Render(""),
			},
		},
	}
	resp, _ := proto.Marshal(respAuth)
	if err := conn.WriteMessage(gorilla.BinaryMessage, resp); err != nil {
		log.Error("error responding, closing the connection:", err)
	}
	conn.Close()

}

// bridgePoolTarget reads [otc] bridge-pool-target, falling back to
// cDefaultBridgePoolTarget if that section/key is absent — deliberately
// optional config, not a required one, so existing deployments don't need
// an ini change just to pick up a new default. Reads the raw string and
// parses it here rather than going through cfg.GetInt: that logs an error
// on every call whenever the key is simply absent (the expected common
// case for an optional key), not only on a genuinely malformed value,
// which would otherwise spam the log every time ensureBridgePool runs.
func bridgePoolTarget() int {
	if cfg.HasSection("otc") {
		if s := cfg.GetStr("otc", "bridge-pool-target"); s != "" {
			if v, err := strconv.Atoi(s); err == nil && v > 0 {
				return v
			}
		}
	}
	return cDefaultBridgePoolTarget
}

// bridgePoolLowWater is how low (available+pending together) the pool has
// to drop before ensureBridgePool tops it back up — cBridgePoolRefillBatch
// short of the target, same reasoning as before sizing became configurable.
func bridgePoolLowWater() int {
	return bridgePoolTarget() - cBridgePoolRefillBatch
}

// ensureBridgePool tops the bridge connection pool back up to
// bridgePoolTarget() whenever it's dropped to bridgePoolLowWater() or below
// (available+pending together, so a dial already in flight counts toward
// the target and doesn't trigger a redundant second batch). Always opens
// exactly enough to reach the target, not a fixed cBridgePoolRefillBatch —
// which happens to be the same thing in the steady-state case this was
// designed around (one connection trickling down to the next at a time
// puts total at exactly the low water mark, cBridgePoolRefillBatch short
// of target), but matters at startup, where total starts at 0 and a fixed
// batch would leave the pool stuck below target forever (nothing re-checks
// until a connection already in the pool gets consumed - see
// openBridgeConn - which idle, never-consumed connections would never
// trigger on their own).
//
// Called once at startup, and again every time a connection is actually
// consumed for a relay (see openBridgeConn) — NOT on a failed dial/auth
// attempt, which schedules its own jittered retry instead (see
// failedBridgeDial) rather than competing with this for the same refill.
func (mg *Manager) ensureBridgePool() {
	if mg.closed.Load() {
		return
	}
	target := mg.bridgePoolTarget()
	// A pool smaller than a batch refills once it is empty.
	lowWater := max(target-cBridgePoolRefillBatch, 0)

	mg.bridgePool.mu.Lock()
	total := mg.bridgePool.available + mg.bridgePool.pending
	var toOpen int
	if total <= lowWater {
		toOpen = target - total
		mg.bridgePool.pending += toOpen
	}
	mg.bridgePool.mu.Unlock()

	for i := 0; i < toOpen; i++ {
		go mg.openBridgeConn()
	}
}

// openBridgeConn dials, registers, and then serves exactly one bridge
// connection for its whole single-use lifetime — one client's entire
// session, not just one request (see the pool constants' doc comment
// above). The caller (ensureBridgePool, or failedBridgeDial's own
// retry) has already accounted for this attempt in pending before spawning
// it — this function's job is just to move that accounting forward
// correctly as the attempt succeeds, fails, or the connection is
// eventually consumed.
// bridgeConfigured reports whether this instance has a relay to talk to at
// all (issue #103). Empty for a local-only additional user - see
// supervisor.bridgeAddrFor - and every path that dials out has to check
// it, not just the connection pool: without this they each fail forever
// against "wss:///ws" ("dial tcp :443: connect: connection refused"),
// which is noise at best and a hot retry loop at worst.
func bridgeConfigured() bool {
	// HasSection first because cfg.GetStr is fatal when the config isn't
	// loaded at all - this predicate gets called from enough places
	// (including one that runs during Init) that it should answer "no
	// relay" rather than take the process down.
	if !cfg.HasSection("otc") {
		return false
	}
	return cfg.GetStr("otc", "bridge-addr") != ""
}

// bridgeAccess is issue #145's status answer. withProviders asks the
// bridge which account sign-ins it offers - only worth the round trip when
// the device isn't on it yet.
func (mg *Manager) bridgeAccess(withProviders bool, lang string) *pb.RespBridgeAccess {
	out := &pb.RespBridgeAccess{Enabled: bridgeaccess.Enabled(), Bridge: bridgeaccess.Bridge(), LocalAddress: localAddress()}
	if out.Enabled {
		out.Domain = mg.settings.Domain()
		return out
	}
	out.Pending, out.Error = bridgeaccess.Status(lang)
	out.LeftReason = bridgeaccess.LeftReason()
	if withProviders && !out.Pending {
		out.Providers = bridgeaccess.Providers()
	}

	return out
}

func (mg *Manager) openBridgeConn() {
	if mg.closed.Load() {
		mg.bridgePool.mu.Lock()
		mg.bridgePool.pending--
		mg.bridgePool.mu.Unlock()
		return
	}
	u := url.URL{Scheme: "wss", Host: mg.bridgeAddr(), Path: "/ws"}
	log.Debug("Connecting to bridge:", u)
	h := http.Header{}
	h.Set("Sec-WebSocket-Protocol", "protobuf")
	c, err := dialBridge(u.String(), h)
	if err != nil {
		log.Error("dialing websocket:", err)
		mg.failedBridgeDial()
		return
	}
	log.Debug("Connected to bridge...")
	defer c.Close()

	// AUTH the connection
	// One read: never one identity's secret with another's domain (issue #171).
	ownerUuid, domain, secret := mg.settings.Identity()
	msg := &pb.ReqEnvelope{
		Id: 1,
		Payload: &pb.ReqEnvelope_ReqBridgeRegister{
			ReqBridgeRegister: &pb.BridgeRegister{
				OwnerUuid: ownerUuid,
				Domain:    domain,
				Secret:    secret,
			},
		},
	}
	b, _ := proto.Marshal(msg)
	if err := c.WriteMessage(gorilla.BinaryMessage, b); err != nil {
		log.Error("write:", err)
		mg.failedBridgeDial()
		return
	}

	// We should get back the Ack
	_, data, err := c.ReadMessage()
	if err != nil {
		log.Error("read:", err)
		mg.failedBridgeDial()
		return
	}

	var respAck pb.RespEnvelope
	if err := proto.Unmarshal(data, &respAck); err != nil {
		log.Error("error unmarshaling bridge register response:", err)
		mg.failedBridgeDial()
		return
	}

	// The bridge answers a rejected registration (e.g. a stale/mismatched
	// shared secret, or this device already at its connection cap - see
	// [bridge] max-connections-per-device on the bridge side) with
	// Error=true and no RespBridgeAckOnboard payload at all - asserting the
	// type unconditionally used to panic here and take the whole process
	// down with it (crash-looping every few seconds instead of just
	// backing off and retrying like every other failure path here).
	if respAck.Error {
		log.Error("bridge rejected registration:", respAck.ErrorMessage)
		if respAck.ErrorCode == cCodeDomainNotRegistered {
			mg.nameUnknownOnBridge()
		}
		mg.failedBridgeDial()
		return
	}
	mg.nameKnownOnBridge()
	onboard, ok := respAck.Payload.(*pb.RespEnvelope_RespBridgeAckOnboard)
	if !ok || onboard.RespBridgeAckOnboard == nil {
		log.Error("unexpected bridge register response:", respAck.Payload)
		mg.failedBridgeDial()
		return
	}
	if !onboard.RespBridgeAckOnboard.Ok {
		mg.failedBridgeDial()
		return
	}
	// Issue #207: the identity the bridge took, kept on the boot disk for
	// the device without its storage.
	mg.keepIdentity(ownerUuid, domain, secret)

	log.Debug("Authenticated in the bridge, waiting for messages...")
	mg.bridgePool.mu.Lock()
	mg.bridgePool.pending--
	if mg.closed.Load() {
		// Stopped while this one registered (unavailable.go's Stop closes
		// the idle ones under this lock): closed by the defer.
		mg.bridgePool.mu.Unlock()
		return
	}
	mg.bridgePool.available++
	if mg.bridgePool.idle == nil {
		mg.bridgePool.idle = map[io.Closer]struct{}{}
	}
	mg.bridgePool.idle[c.Conn] = struct{}{}
	// A working registration clears the backoff, so the next transient
	// failure starts from a one-second retry again rather than inheriting
	// whatever penalty an earlier outage built up.
	mg.bridgePool.consecutiveFailures = 0
	if mg.bridgePool.wake != nil {
		close(mg.bridgePool.wake)
		mg.bridgePool.wake = nil
	}
	mg.bridgePool.mu.Unlock()

	// Blocks for this connection's entire lifetime in the pool - returns
	// once the bridge has consumed it for its one relay (or the underlying
	// socket otherwise drops).
	// From here the bridge relays a client over it: no deadline (the read
	// limit is set per message by the serve loop) - waiting in the pool it
	// stays as long as it takes, and a client paired on it may stay idle
	// for as long as it likes once signed in; one that never signs in ends
	// once idle (anon_sessions.go).
	c.SetReadDeadline(time.Time{})
	c.SetWriteDeadline(time.Time{})
	// Issue #170: the bridge keeps the connection for the client's whole
	// session, so it stops being available at the client's first message,
	// not when the session ends - counted then, with ~20 sessions open
	// nothing was ever refilled and the next client found the device
	// unreachable. The refill happens right away (no jitter), since a
	// connection being taken is normal traffic.
	taken := false
	mg.serveConnection(c.Conn, nil, func() {
		taken = true
		mg.bridgePool.mu.Lock()
		mg.bridgePool.available--
		delete(mg.bridgePool.idle, c.Conn)
		mg.bridgePool.mu.Unlock()
		mg.ensureBridgePool()
	})
	if !taken {
		// Dropped while still waiting in the pool (closed by
		// networkChanged too).
		mg.bridgePool.mu.Lock()
		mg.bridgePool.available--
		delete(mg.bridgePool.idle, c.Conn)
		mg.bridgePool.mu.Unlock()
		mg.ensureBridgePool()
	}
}

// failedBridgeDial accounts for one attempt that never became available
// (a dial error, a rejected registration, ...) and retries it after a
// jittered backoff (bridgeRetryDelay) — keeping a persistent failure
// (e.g. a stale secret) from turning into a tight retry loop hammering the
// bridge. The attempt keeps its pending slot while it waits, so
// ensureBridgePool sees it and doesn't open a replacement of its own; a
// successful registration elsewhere ends the wait early (see wake).
func (mg *Manager) failedBridgeDial() {
	mg.bridgePool.mu.Lock()
	mg.bridgePool.consecutiveFailures++
	delay := bridgeRetryDelay(mg.bridgePool.consecutiveFailures)
	failures := mg.bridgePool.consecutiveFailures
	if mg.bridgePool.wake == nil {
		mg.bridgePool.wake = make(chan struct{})
	}
	wake := mg.bridgePool.wake
	mg.bridgePool.mu.Unlock()

	if failures == 1 || failures%20 == 0 {
		log.Info("bridge dial failed (", failures, "in a row ), next retry in", delay.Round(time.Second))
	}

	go func() {
		t := time.NewTimer(delay)
		select {
		case <-t.C:
		case <-wake:
			t.Stop()
		}
		if mg.dropSurplusBridgeRetry() {
			return
		}
		mg.openBridgeConn()
	}()
}

// dropSurplusBridgeRetry gives up a waiting retry's slot when the pool is
// already over its target (a target lowered meanwhile), instead of dialing.
func (mg *Manager) dropSurplusBridgeRetry() bool {
	mg.bridgePool.mu.Lock()
	defer mg.bridgePool.mu.Unlock()
	if mg.closed.Load() || mg.bridgePool.available+mg.bridgePool.pending > mg.bridgePoolTarget() {
		mg.bridgePool.pending--
		return true
	}
	return false
}

// bridgePoolTarget is this manager's pool size: [otc]'s, or the smaller
// one the device without its storage keeps (unavailable.go).
func (mg *Manager) bridgePoolTarget() int {
	if mg.poolTarget > 0 {
		return mg.poolTarget
	}
	return bridgePoolTarget()
}

// bridgeAddr is the relay this manager registers with: [otc]
// bridge-addr, or the one an identity kept for the device without its
// storage names.
func (mg *Manager) bridgeAddr() string {
	if mg.bridgeHost != "" {
		return mg.bridgeHost
	}
	return cfg.GetStr("otc", "bridge-addr")
}

// regenerateBridgeSecret backs the Settings page's self-service
// "Regenerate" button (issue #40 follow-up): a short-lived, one-off dial to
// the bridge (unlike OpenBridge's long-lived pool connections) that proves
// ownership with the CURRENT secret and gets a fresh one back. The bridge
// only replaces it if the current one still matches its own record — see
// RotateSecret's compare-and-swap on the bridge side.
func (mg *Manager) regenerateBridgeSecret() (newSecret string, err error) {
	if !bridgeConfigured() {
		return "", errors.New("this instance has no bridge access, so there is no bridge secret to regenerate") // i18n-ignore: no request reaches it (the device rotates its secret itself)
	}
	u := url.URL{Scheme: "wss", Host: cfg.GetStr("otc", "bridge-addr"), Path: "/ws"}
	h := http.Header{}
	h.Set("Sec-WebSocket-Protocol", "protobuf")
	c, err := wsframe.Dial(u.String(), h)
	if err != nil {
		return "", fmt.Errorf("dialing bridge: %w", err) // i18n-ignore: no request reaches it
	}
	defer c.Close()

	// One read: never one identity's secret with another's domain (issue #171).
	ownerUuid, domain, secret := mg.settings.Identity()
	msg := &pb.ReqEnvelope{
		Id: 1,
		Payload: &pb.ReqEnvelope_ReqRotateBridgeSecret{
			ReqRotateBridgeSecret: &pb.RotateBridgeSecret{
				OwnerUuid: ownerUuid,
				Domain:    domain,
				Secret:    secret,
			},
		},
	}
	b, err := proto.Marshal(msg)
	if err != nil {
		return "", err
	}
	if err := c.WriteMessage(gorilla.BinaryMessage, b); err != nil {
		return "", fmt.Errorf("writing to bridge: %w", err) // i18n-ignore: no request reaches it
	}

	_, data, err := c.ReadMessage()
	if err != nil {
		return "", fmt.Errorf("reading from bridge: %w", err) // i18n-ignore: no request reaches it
	}
	var resp pb.RespEnvelope
	if err := proto.Unmarshal(data, &resp); err != nil {
		return "", err
	}
	if resp.Error {
		return "", errors.New(resp.ErrorMessage)
	}
	ack, ok := resp.Payload.(*pb.RespEnvelope_RespRotateBridgeSecretAck)
	if !ok || ack.RespRotateBridgeSecretAck == nil {
		return "", errors.New("unexpected bridge response") // i18n-ignore: no request reaches it
	}

	return ack.RespRotateBridgeSecretAck.NewSecret, nil
}

// syncPushRegistrationsToBridge sends this device's current, full set of
// push registrations to the bridge (issue #62: alert the owner if this
// device goes unreachable) — see push's own package doc for why the bridge
// needs a copy of this at all, and its own doc comment on why it's always
// the complete current set rather than an incremental diff. A one-off
// connection, same pattern as regenerateBridgeSecret above, not a pooled
// relay connection — this has nothing to do with client traffic.
//
// Fire-and-forget: every caller goes through requestPushSync, since a
// failed sync isn't worth slowing down (or failing) whatever
// register/startup path triggered it, and there's nowhere better to
// surface the error to — the next successful sync (the very next
// register, or this device's own next restart) naturally catches the
// bridge back up.
// relayMobileToBridge asks the bridge to deliver a phone push (iOS through
// APNs, Android through FCM - issue #125) to this device's
// own registered phones - see BridgeNotify's doc comment in messages.proto
// for why the key never lives here and why no tokens are sent. Same one-off
// connection pattern as syncPushRegistrationsToBridge below. Returns
// whether the bridge accepted it; false lets push fall back (to nothing,
// on a device without its own key - the intended state).
func (mg *Manager) relayMobileToBridge(title, body string, t push.Target) bool {
	if !bridgeConfigured() {
		return false
	}
	u := url.URL{Scheme: "wss", Host: cfg.GetStr("otc", "bridge-addr"), Path: "/ws"}
	h := http.Header{}
	h.Set("Sec-WebSocket-Protocol", "protobuf")
	c, err := wsframe.Dial(u.String(), h)
	if err != nil {
		log.Error("error dialing bridge to relay a push:", err)
		return false
	}
	defer c.Close()

	// One read: never one identity's secret with another's domain (issue #171).
	ownerUuid, domain, secret := mg.settings.Identity()
	b, err := proto.Marshal(&pb.ReqEnvelope{
		Id: 1,
		Payload: &pb.ReqEnvelope_ReqBridgeNotify{
			ReqBridgeNotify: &pb.BridgeNotify{
				OwnerUuid:   ownerUuid,
				Domain:      domain,
				Secret:      secret,
				Title:       title,
				Body:        body,
				Kind:        t.Kind,
				PubUuid:     t.PubUUID,
				CommentUuid: t.CommentUUID,
			},
		},
	})
	if err != nil {
		log.Error("error marshaling push relay:", err)
		return false
	}
	if err := c.WriteMessage(gorilla.BinaryMessage, b); err != nil {
		log.Error("error writing push relay to bridge:", err)
		return false
	}
	_, data, err := c.ReadMessage()
	if err != nil {
		log.Error("error reading push relay ack from bridge:", err)
		return false
	}
	var resp pb.RespEnvelope
	if err := proto.Unmarshal(data, &resp); err != nil {
		log.Error("error decoding push relay ack:", err)
		return false
	}
	if resp.Error {
		log.Error("bridge refused to relay a push:", resp.ErrorMessage)
		return false
	}
	ack, ok := resp.Payload.(*pb.RespEnvelope_RespBridgeNotifyAck)
	return ok && ack.RespBridgeNotifyAck.Ok
}

// requestPushSync runs syncPushRegistrationsToBridge without blocking, one
// at a time: the bridge replaces the whole set, so two syncs racing could
// land an older snapshot last (a logged-out phone left registered).
// Requests made during a run are merged into one more run, which reads the
// DB after all of them.
func (mg *Manager) requestPushSync() {
	mg.pushSync.mu.Lock()
	if mg.pushSync.running {
		mg.pushSync.dirty = true
		mg.pushSync.mu.Unlock()
		return
	}
	mg.pushSync.running = true
	mg.pushSync.mu.Unlock()
	go func() {
		for {
			mg.syncPushRegistrationsToBridge()
			mg.pushSync.mu.Lock()
			if !mg.pushSync.dirty {
				mg.pushSync.running = false
				mg.pushSync.mu.Unlock()
				return
			}
			mg.pushSync.dirty = false
			mg.pushSync.mu.Unlock()
		}
	}()
}

func (mg *Manager) syncPushRegistrationsToBridge() {
	// Nothing to sync push registrations *to* on a local-only instance,
	// and this runs on every push-subscription change - so without this it
	// logs a failed dial every time (caught live on a local-only user).
	if !bridgeConfigured() {
		return
	}
	regs, ok := mg.pushRegistrations()
	if !ok {
		return
	}

	u := url.URL{Scheme: "wss", Host: cfg.GetStr("otc", "bridge-addr"), Path: "/ws"}
	h := http.Header{}
	h.Set("Sec-WebSocket-Protocol", "protobuf")
	c, err := wsframe.Dial(u.String(), h)
	if err != nil {
		log.Error("error dialing bridge for push-registrations sync:", err)
		return
	}
	defer c.Close()

	msg := &pb.ReqEnvelope{
		Id:      1,
		Payload: &pb.ReqEnvelope_ReqUpdatePushRegistrations{ReqUpdatePushRegistrations: regs},
	}
	b, err := proto.Marshal(msg)
	if err != nil {
		log.Error("error marshaling push-registrations sync:", err)
		return
	}
	if err := c.WriteMessage(gorilla.BinaryMessage, b); err != nil {
		log.Error("error writing push-registrations sync to bridge:", err)
		return
	}

	_, data, err := c.ReadMessage()
	if err != nil {
		log.Error("error reading push-registrations sync ack from bridge:", err)
		return
	}
	var resp pb.RespEnvelope
	if err := proto.Unmarshal(data, &resp); err != nil {
		log.Error("error unmarshaling push-registrations sync ack:", err)
		return
	}
	if resp.Error {
		log.Error("bridge rejected push-registrations sync:", resp.ErrorMessage)
	}
}

// pushRegistrations is the whole set syncPushRegistrationsToBridge sends:
// this device's identity, every registration, the VAPID keypair and the
// push language. ok is false when it couldn't be read (logged).
func (mg *Manager) pushRegistrations() (regs *pb.UpdatePushRegistrations, ok bool) {
	apnsTokens, err := mg.dao.ListApnsTokens()
	if err != nil {
		log.Error("error listing APNs tokens for bridge push-registrations sync:", err)
		return nil, false
	}
	// Issue #125. Not fatal: a device whose schema doesn't have the table
	// yet must still keep its iOS and web registrations in sync.
	fcmTokens, err := mg.dao.ListFcmTokens()
	if err != nil {
		log.Error("error listing FCM tokens for bridge push-registrations sync:", err)
		fcmTokens = nil
	}
	webPushSubs, err := mg.dao.ListWebPushSubscriptions()
	if err != nil {
		log.Error("error listing web push subscriptions for bridge push-registrations sync:", err)
		return nil, false
	}
	vapidPub, vapidPriv, err := mg.dao.GetVapidKeys()
	if err != nil {
		log.Error("error loading VAPID keys for bridge push-registrations sync:", err)
		return nil, false
	}

	pbSubs := make([]*pb.WebPushSub, len(webPushSubs))
	for i, s := range webPushSubs {
		pbSubs[i] = &pb.WebPushSub{Endpoint: s.Endpoint, P256Dh: s.P256dh, Auth: s.Auth}
	}

	// One read: never one identity's secret with another's domain (issue #171).
	ownerUuid, domain, secret := mg.settings.Identity()
	return &pb.UpdatePushRegistrations{
		OwnerUuid:       ownerUuid,
		Domain:          domain,
		Secret:          secret,
		ApnsTokens:      apnsTokens,
		FcmTokens:       fcmTokens,
		WebPushSubs:     pbSubs,
		VapidPublicKey:  vapidPub,
		VapidPrivateKey: vapidPriv,
		// Localization: what the bridge writes its own pushes for this
		// device in (push.ResolveLanguage), read as the registrations are.
		Language: mg.settings.PushLanguage(),
	}, true
}

func (mg *Manager) Listen(w http.ResponseWriter, r *http.Request) {
	// Before the upgrader's own check, so a refusal is counted, not logged
	// as an error each time (anonlog.go).
	if !mg.originAllowed(r) {
		log.Debug("socket refused from another site's page:", r.Header.Get("Origin"))
		anonLog.note(cAnonOrigin)
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")

	// A socket that hasn't signed in holds one of its address's slots
	// (anon_sessions.go) until it does or it ends: past them, refused
	// before the upgrade.
	slot, ok := directAnon.take(clientAddr(r))
	if !ok {
		log.Debug("socket refused, too many open before sign-in from", clientAddr(r))
		anonLog.note(cAnonTooMany)
		w.Header().Set("Retry-After", "30")
		http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		return
	}
	defer slot.release()

	conn, err := mg.upgrader.Upgrade(w, r, nil)
	if err != nil {
		// Anyone's plain request to /ws (the upgrader has answered it).
		log.Debug("error trying to upgrade the websocket:", err)
		anonLog.note(cAnonNotUpgraded)
		return
	}

	defer conn.Close()

	mg.activeConns.Add(1)
	defer mg.activeConns.Add(-1)

	mg.serve(conn, r, nil, slot)
}

// connHandler holds one WebSocket connection's per-connection state.
// Requests on a connection are now processed concurrently (see
// handleConnection) rather than one at a time, so every field below that
// gets set during the connection's lifetime (as opposed to fixed at
// construction, like mg) is guarded by mu — a request reading ch.session
// while the Auth request that sets it is still in flight is a real
// possibility now, not just a theoretical one, and needs an actual
// happens-before relationship (not just "it'll usually already be set by
// the time this runs"), or it's a data race regardless of how unlikely to
// misbehave in practice.
const (
	// cMaxInFlight caps one connection's requests handled at once.
	cMaxInFlight = 32
	// cMaxInFlightAnon is cMaxInFlight before the connection signs in or
	// authenticates as a friend. Nothing sent before that comes more than
	// a few at a time (GetPubKey, Auth or AuthWithToken, GetProfile, the
	// bridge's BridgeClientInfo, the /shared page's items, a friend's
	// handshake); the rest wait to be read, none is refused.
	cMaxInFlightAnon = 4
	// cAnonFrameFree is how much of a message from such a connection is
	// read outside anonFrameBudget: every request it sends but a friend
	// request with a picture.
	cAnonFrameFree = 64 << 10
	// cAnonFrameBudget bounds what all of them hold above that at once.
	cAnonFrameBudget = 64 << 20
	// cPreAuthReadLimit is the largest message accepted before a
	// connection signs in (or authenticates as a friend) - enough for
	// every pre-auth request, a friend request's profile picture included.
	cPreAuthReadLimit = 8 << 20
	// cOwnerReadLimit is the largest message from a signed-in owner: the
	// apps send a file in one message, up to 1000 MB.
	cOwnerReadLimit = 1000<<20 + 1<<20
	// cMaxFriendDomain is the longest a DNS name can be;
	// social_friendship.domain holds at most 128, so nothing longer can
	// match a friendship.
	cMaxFriendDomain = 253
)

// friendDomainTooLong: a friend request's domain no friendship can have.
// Answered as an unknown domain is, before it is logged or looked up -
// the pre-auth read limit let a megabytes-long one into the log, enough
// of them to rotate its whole history away.
func friendDomainTooLong(d string) bool { return len(d) > cMaxFriendDomain }

// frameBudget bounds the memory of large incoming messages across every
// connection (see wsframe): a fifth of the machine's memory.
var frameBudget = func() *wsframe.Budget {
	total := filesmanager.MemTotalBytes()
	if total <= 0 {
		total = 4 << 30
	}
	return wsframe.NewBudget(total / 5)
}()

// anonFrameBudget is frameBudget for the connections that haven't signed in
// or authenticated as a friend (frameRules): of their part, strangers can
// only ever hold a little, and never the owner's.
var anonFrameBudget = wsframe.NewBudget(cAnonFrameBudget)

// readLimit is the largest message this connection may send next.
func (ch *connHandler) readLimit() int64 {
	ch.mu.RLock()
	defer ch.mu.RUnlock()
	if ch.session != nil {
		return cOwnerReadLimit
	}
	return cPreAuthReadLimit
}

// anonymous: nobody has signed in on this connection nor authenticated as a
// friend on it (yet - neither is ever undone).
func (ch *connHandler) anonymous() bool {
	ch.mu.RLock()
	defer ch.mu.RUnlock()
	return ch.session == nil && ch.friendProfile == nil
}

// frameRules is how the next message of this connection is read: its
// largest size, how much of it is read outside the budget, and which
// budget holds the rest (wsframe.ReadFree). A stranger's message is
// budgeted past cAnonFrameFree, in anonFrameBudget: it used to be read
// whole into an 8 MiB buffer below 4 MiB, 32 at a time per socket.
func (ch *connHandler) frameRules() (limit, free int64, budget *wsframe.Budget) {
	if ch.anonymous() {
		return cPreAuthReadLimit, cAnonFrameFree, anonFrameBudget
	}
	return ch.readLimit(), wsframe.DefaultFree, frameBudget
}

// A feed page reserves cFeedPostBytes a post (a few big thumbnails, their
// longest side max-thumbnail-width-px: ~105 KB each, 250 KB at most
// measured), for at most cFeedReserveMaxPosts posts.
const (
	cFeedPostBytes       = 256 << 10
	cFeedReserveMaxPosts = 1000
)

// reserveMemory holds the content budget a request that answers with file
// content needs (a file, a post's media, a share link's part), until its
// reply is on the wire. Never nil. owner and friend say who this
// connection is: a request its caller may not make is answered with an
// error and holds nothing - an anonymous peer's GetThumbnails, or a part
// of a share link that doesn't exist, used to take the budget the owner's
// downloads wait on.
func (ch *connHandler) reserveMemory(env *pb.ReqEnvelope, owner, friend bool) func() {
	fm := ch.mg.filesManager
	if fm == nil {
		return func() {}
	}
	none := func() {}
	switch p := env.Payload.(type) {
	case *pb.ReqEnvelope_ReqGetFile:
		if !owner {
			return none
		}
		return fm.ReserveForDownload(p.ReqGetFile.Path, p.ReqGetFile.Hash)
	case *pb.ReqEnvelope_ReqGetPublicationMedia:
		if !owner && !friend {
			return none
		}
		return fm.ReservePublicationMedia(p.ReqGetPublicationMedia.Hash)
	case *pb.ReqEnvelope_ReqGetSharedGalleryItem:
		if !fm.SharedGalleryKnown(p.ReqGetSharedGalleryItem.Uuid, p.ReqGetSharedGalleryItem.Secret) {
			return none
		}
		// Issue #180: like a share link's parts.
		n := int64(p.ReqGetSharedGalleryItem.Length)
		if n <= 0 || n > filesmanager.MaxChunk {
			n = filesmanager.MaxChunk
		}
		return fm.ReserveBytes(n * 2)
	case *pb.ReqEnvelope_ReqGetThumbnails:
		if !owner {
			return none
		}
		// The Files grid: a batch of thumbnails, at most about 8 MB.
		return fm.ReserveBytes(16 << 20)
	case *pb.ReqEnvelope_ReqGetSocialPublications:
		// A feed page's thumbnails are read whole, then marshalled again.
		// Only a signed-in owner or a friend is served one.
		friend := ch.getFriendProfile() != nil
		if ch.getSession() == nil && !friend {
			return func() {}
		}
		n := int64(p.ReqGetSocialPublications.Total)
		if friend && n > int64(dao.MaxFriendFeedPage) {
			n = int64(dao.MaxFriendFeedPage) // what dao serves a friend
		}
		if n <= 0 {
			return func() {}
		}
		if n > cFeedReserveMaxPosts {
			n = cFeedReserveMaxPosts // acquire clamps to the budget anyway
		}
		return fm.ReserveBytes(n * cFeedPostBytes * 2)
	case *pb.ReqEnvelope_ReqDownloadSharedLink:
		if !fm.SharedLinkKnown(p.ReqDownloadSharedLink.Uuid) {
			return none
		}
		// Issue #166: reachable by anyone with a link - one part at a time.
		n := int64(p.ReqDownloadSharedLink.Length)
		if n <= 0 || n > filesmanager.MaxChunk {
			n = filesmanager.MaxChunk
		}
		return fm.ReserveBytes(n * 2)
	case *pb.ReqEnvelope_ReqGetMediaRange:
		if n := ch.mediaRangeNeed(p.ReqGetMediaRange); n > 0 {
			return fm.ReserveBytes(n)
		}
	case *pb.ReqEnvelope_ReqGetStaticAsset:
		if n := ch.staticAssetNeed(p.ReqGetStaticAsset); n > 0 {
			return fm.ReserveBytes(n)
		}
	}
	return none
}

// mediaRangeNeed is what a span of a stream holds while it is answered:
// the span read (at most mediastream.MaxRangeBytes) and the reply packed
// around it. Nothing for a token that names nothing: the bridge asks for
// spans on behalf of anyone with a link.
func (ch *connHandler) mediaRangeNeed(req *pb.ReqGetMediaRange) int64 {
	if ch.mg.media == nil {
		return 0
	}
	if _, ok := ch.mg.media.Store().Resolve(req.Token); !ok {
		return 0
	}
	n := req.Length
	if n <= 0 || n > mediastream.MaxRangeBytes {
		n = mediastream.MaxRangeBytes
	}
	return 2 * n
}

// staticAssetNeed is what a static file holds while it is answered: read
// whole, then packed into the reply (the web app's script is ~1.3 MB). For
// anyone, through the bridge; nothing for a path that names no file.
func (ch *connHandler) staticAssetNeed(req *pb.ReqGetStaticAsset) int64 {
	path, err := staticassets.Resolve(ch.mg.staticPath, req.Path)
	if err != nil {
		return 0
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return 2 * info.Size()
}

// pureDownload: a request that only reads content (and reserves the
// budget for it), with no effect worth having once its reply can't be
// delivered. Not ReqDownloadSharedLink: its first part counts an opening
// of the link, which the owner sees.
func pureDownload(env *pb.ReqEnvelope) bool {
	switch env.Payload.(type) {
	case *pb.ReqEnvelope_ReqGetFile, *pb.ReqEnvelope_ReqGetPublicationMedia,
		*pb.ReqEnvelope_ReqGetThumbnails, *pb.ReqEnvelope_ReqGetSharedGalleryItem,
		*pb.ReqEnvelope_ReqGetMediaRange:
		return true
	}
	return false
}

// tooManyAttemptsAck refuses a password attempt while its address (or the
// device) is locked out (issue #117), saying when to try again, in lang.
func tooManyAttemptsAck(secs int32, lang string) *pb.Ack {
	return &pb.Ack{
		Ok:   false,
		Code: "too_many_attempts",
		ErrorMsg: sayOr(lang, fmt.Sprintf("Too many attempts. Try again in %d seconds.", secs), // i18n-ignore: the English as it always read (no grouping)
			i18n.DevAuthTooManyAttempts(int(secs))),
		RetryAfterSeconds: secs,
	}
}

// cFailedPasswordDelay is how long a wrong password waits for its answer
// (a sign-in's, or ChangeKey's old one). A var for tests.
var cFailedPasswordDelay = time.Second

// lockedOutAttempt notes a password refused unread because addr is locked
// out: counted (anonlog.go), the address at Debug only - a stranger
// retrying at once wrote a line each.
func lockedOutAttempt(addr string, retry time.Duration) {
	log.Debug("password attempt refused, address locked out:", addr, "for", retry.Round(time.Second))
	anonLog.note(cAnonLockedOut)
}

// addr is the address the password-attempt limit is kept for.
func (ch *connHandler) addr() string {
	ch.mu.RLock()
	defer ch.mu.RUnlock()
	return ch.remoteAddr
}

type connHandler struct {
	mg *Manager

	// Issue #117: who is on the other end, for the password-attempt limit.
	// For a direct connection, the peer's address. For one this device
	// dialled out to the bridge, it starts empty and is filled in by the
	// bridge's BridgeClientInfo once a client has been paired with it -
	// which is the only way it can be set from the wire (fromBridge).
	remoteAddr string
	fromBridge bool
	// screen: the device's own browser, which may hold a screen key
	// (screen_key.go). Set at construction, never changed.
	screen bool
	// clientInfoSet: the bridge's BridgeClientInfo has been applied. It
	// comes once, first; any later one would be a client trying to pick
	// its own address for the password-attempt limit.
	clientInfoSet bool
	// In a container (container.Enabled) only, for the first owner
	// password (containerGate): the direct connection's own peer address,
	// whatever its headers say, and whether it came through a proxy or
	// from another site's page (indirect). Set at construction, never
	// changed.
	peer    string
	proxied bool

	mu            sync.RWMutex
	session       *session.Session
	friendProfile *profile.Profile
	// sessionGen is the password generation session was signed in under
	// (session.PasswordGeneration): what its tokens are issued for.
	sessionGen uint64
	// keyMu serialises taking this connection's key (getOrCreatePrivKey),
	// apart from mu so waiting for one never holds up other requests.
	keyMu sync.Mutex
	// gone is closed once no reply can reach the peer (serve): a key
	// still waited for is no longer taken.
	gone <-chan struct{}
	// privKey is an ephemeral RSA keypair generated per WebSocket connection.
	// Its public half is handed out via GetPubKey/PubKey so the client can
	// RSA-OAEP encrypt the password before it crosses the bridge, which only
	// ever sees the already-encrypted ciphertext.
	privKey *rsa.PrivateKey
}

func (ch *connHandler) getSession() *session.Session {
	ch.mu.RLock()
	defer ch.mu.RUnlock()
	return ch.session
}

// setSession makes s this connection's session in the current password
// generation, unchecked: a request signs in with signIn.
func (ch *connHandler) setSession(s *session.Session) {
	gen := session.PasswordGeneration()
	ch.mu.Lock()
	defer ch.mu.Unlock()
	ch.session, ch.sessionGen = s, gen
}

// signIn makes ses this connection's session, signed in under the
// password generation gen (taken before the password or token was
// checked) - unless the password changed meanwhile: false then, and
// nothing changes. Under liveMu, so a password change either finds this
// connection signed in, and ends it, or comes first.
func (ch *connHandler) signIn(ses *session.Session, gen uint64) bool {
	ch.mg.liveMu.Lock()
	defer ch.mg.liveMu.Unlock()
	if gen != session.PasswordGeneration() {
		return false
	}
	ch.mu.Lock()
	ch.session, ch.sessionGen = ses, gen
	ch.mu.Unlock()
	return true
}

// sessionGeneration is the password generation this connection signed in
// under.
func (ch *connHandler) sessionGeneration() uint64 {
	ch.mu.RLock()
	defer ch.mu.RUnlock()
	return ch.sessionGen
}

// track adds a connection being served to mg.live, with what closes it;
// untrack takes it out once it is done.
func (mg *Manager) track(ch *connHandler, closeConn func()) {
	mg.liveMu.Lock()
	defer mg.liveMu.Unlock()
	if mg.live == nil {
		mg.live = map[*connHandler]func(){}
	}
	mg.live[ch] = closeConn
}

func (mg *Manager) untrack(ch *connHandler) {
	mg.liveMu.Lock()
	defer mg.liveMu.Unlock()
	delete(mg.live, ch)
}

// passwordChanged follows a password change made on by: a new password
// generation (every session token goes, none is issued or redeemed for a
// sign-in from before), by carries on in it, and every other connection
// signed in - with the old password, or a token it gave - is closed: its
// clients sign in again, with the new one. What such a connection had
// already read still runs, as it would have a moment earlier. A friend's
// connection never signed in with the password and stays. Returns how many
// were closed.
func (mg *Manager) passwordChanged(by *connHandler) int {
	mg.liveMu.Lock()
	gen := session.PasswordChanged()
	by.mu.Lock()
	by.sessionGen = gen
	by.mu.Unlock()
	var closers []func()
	for ch, closeConn := range mg.live {
		if ch != by && ch.getSession() != nil {
			closers = append(closers, closeConn)
		}
	}
	mg.liveMu.Unlock()
	for _, closeConn := range closers {
		closeConn()
	}
	return len(closers)
}

func (ch *connHandler) getFriendProfile() *profile.Profile {
	ch.mu.RLock()
	defer ch.mu.RUnlock()
	return ch.friendProfile
}

func (ch *connHandler) setFriendProfile(p *profile.Profile) {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	ch.friendProfile = p
}

func (ch *connHandler) getPrivKey() *rsa.PrivateKey {
	ch.mu.RLock()
	defer ch.mu.RUnlock()
	return ch.privKey
}

// getOrCreatePrivKey returns this connection's keypair, generating it on
// first call. The check-then-generate-then-set has to happen under one
// lock, not as separate getPrivKey/setPrivKey calls, since two GetPubKey
// requests racing each other would otherwise both see nil and each
// generate their own keypair, with whichever sets ch.privKey last silently
// winning — the client that got the other one back would then fail every
// decrypt on this connection.
//
// Issue #173: the key comes from rsaKeyPool, not generated here under
// ch.mu - a 2048-bit key takes a Pi up to a couple of seconds, which held
// every other request on the connection, and any number of connections
// could each start one. Under its own lock, so only a second GetPubKey
// on this connection waits.
func (ch *connHandler) getOrCreatePrivKey() (*rsa.PrivateKey, error) {
	ch.keyMu.Lock()
	defer ch.keyMu.Unlock()
	ch.mu.RLock()
	key := ch.privKey
	ch.mu.RUnlock()
	if key != nil {
		return key, nil
	}
	key, err := takeRSAKey(ch.addr(), ch.gone)
	if err != nil {
		return nil, err
	}
	ch.mu.Lock()
	ch.privKey = key
	ch.mu.Unlock()
	return key, nil
}

// rsaKeyPool holds a few connection keys made ahead of time by a single
// generator (issue #173): a client asking for one gets it at once, and
// however many connections ask, the device only ever makes one key at a
// time - a flood of connections waits for keys instead of taking every
// core.
var (
	rsaKeyPool     = make(chan *rsa.PrivateKey, cRSAKeyPoolSize)
	rsaKeyPoolOnce sync.Once
)

const cRSAKeyPoolSize = 4

// errPeerGone: the connection a key was waited for has gone.
var errPeerGone = errors.New("the connection has gone") // i18n-ignore: never a reply - no reply reaches a peer that has gone

// takeRSAKey is a connection key for a connection from addr, given back
// unused (errPeerGone) when gone closes first. Keys come in turn by
// address (keyTurns): a connection waits behind at most cKeyWaitsPerAddr
// of each other address's, so anyone opening connections that each ask
// for a key - and hanging up, which used to leave the wait in line and the
// key made for nobody - can't put every other address's sign-in behind
// all of theirs.
func takeRSAKey(addr string, gone <-chan struct{}) (*rsa.PrivateKey, error) {
	rsaKeyPoolOnce.Do(func() {
		go func() {
			for {
				key, err := rsa.GenerateKey(crand.Reader, 2048)
				if err != nil {
					log.Error("could not generate a connection key:", err)
					time.Sleep(time.Second)
					continue
				}
				rsaKeyPool <- key
			}
		}()
	})
	return takeKey(rsaKeyPool, keyTurns, addr, gone)
}

// takeKey is takeRSAKey's turn and wait, from pool. A connection already
// gone is answered before anything else (select picks at random among
// what is ready).
func takeKey(pool <-chan *rsa.PrivateKey, turns *addrTurns, addr string, gone <-chan struct{}) (*rsa.PrivateKey, error) {
	if closedChan(gone) {
		return nil, errPeerGone
	}
	release, ok := turns.wait(anonBucket(addr), gone)
	if !ok {
		return nil, errPeerGone
	}
	defer release()
	if closedChan(gone) {
		return nil, errPeerGone
	}
	select {
	case key := <-pool:
		return key, nil
	case <-gone:
		return nil, errPeerGone
	}
}

// closedChan reports whether c is closed (a nil one never is).
func closedChan(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// cKeyWaitsPerAddr is how many connections of one address wait for a key
// at once; the rest wait their turn behind them.
const cKeyWaitsPerAddr = 1

// keyTurns lets each address (anonBucket) have cKeyWaitsPerAddr
// connections waiting for a key at once.
var keyTurns = &addrTurns{per: cKeyWaitsPerAddr}

type addrTurns struct {
	per   int
	mu    sync.Mutex
	turns map[string]*addrTurn
}

type addrTurn struct {
	slots chan struct{}
	users int
}

// wait waits for addr's turn, or for gone (ok false); release ends it.
func (a *addrTurns) wait(addr string, gone <-chan struct{}) (release func(), ok bool) {
	a.mu.Lock()
	if a.turns == nil {
		a.turns = map[string]*addrTurn{}
	}
	t := a.turns[addr]
	if t == nil {
		t = &addrTurn{slots: make(chan struct{}, a.per)}
		a.turns[addr] = t
	}
	t.users++
	a.mu.Unlock()
	leave := func() {
		a.mu.Lock()
		if t.users--; t.users == 0 {
			delete(a.turns, addr)
		}
		a.mu.Unlock()
	}
	select {
	case t.slots <- struct{}{}:
		return func() { <-t.slots; leave() }, true
	case <-gone:
		leave()
		return nil, false
	}
}

// decryptSecret decrypts an RSA-OAEP(SHA-256) ciphertext produced by a
// client using the public key returned from GetPubKey on this same
// connection. It's used for Auth.key and ChangeKey.old_key/new_key.
func (ch *connHandler) decryptSecret(ciphertext []byte) (string, error) {
	plain, err := ch.decryptSecretBytes(ciphertext)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// sealedOr is a secret a client sends sealed (RSA-OAEP under this
// connection's key, like Auth's): sealed opened when there is one, else
// plain - what clients sent in the clear before the sealed field existed
// (ReqBridgeSignIn.password, ReqSetupTailscale.auth_key).
func (ch *connHandler) sealedOr(sealed []byte, plain string) (string, error) {
	if len(sealed) == 0 {
		return plain, nil
	}
	return ch.decryptSecret(sealed)
}

// decryptSecretBytes is decryptSecret as bytes, for a secret the caller
// zeroes once it is done with it (JoinWifi's Wi-Fi password).
func (ch *connHandler) decryptSecretBytes(ciphertext []byte) ([]byte, error) {
	privKey := ch.getPrivKey()
	if privKey == nil {
		return nil, devtext.New(i18n.DevAuthNoPublicKey())
	}
	plain, err := rsa.DecryptOAEP(sha256.New(), crand.Reader, privKey, ciphertext, nil)
	if err != nil {
		return nil, devtext.New(i18n.DevAuthDecryptFailed())
	}
	return plain, nil
}

// issueMediaURL backs issue #110's ReqGetMediaURL: it authorizes the
// request against this connection, then mints a short-lived token for
// exactly the file that was asked for.
//
// An empty url is a real answer, not a failure: it means "this one isn't
// worth streaming, fetch it the old way". Below MinStreamableSize the old
// way is genuinely faster - the whole file already arrives in one socket
// round trip, where streaming would spend this call as an extra round
// trip before a single byte moved.
func (ch *connHandler) issueMediaURL(req *pb.ReqGetMediaURL) (url string, size int64, mime string, expiresAtMs int64, err error) {
	res := mediastream.Resource{}
	reuseKey := ""

	switch {
	case req.PubUuid != "" && req.Hash != "":
		// The hash becomes a path below: only ever a content hash.
		if !dao.IsContentHash(req.Hash) {
			return "", 0, "", 0, devtext.New(i18n.DevFilesMediaNotFound())
		}
		// Authorized the same way ReqGetPublicationMedia is: the
		// publication has to actually carry this hash. Without that
		// check a token could be minted for any file on the device by
		// naming its hash next to a publication the caller can see.
		pubMime, found, mErr := ch.mg.dao.PublicationFileMime(req.PubUuid, req.Hash)
		if mErr != nil || !found {
			return "", 0, "", 0, devtext.New(i18n.DevFilesMediaNotFound())
		}
		// Issue #174: a friend only streams the owner's own posts.
		if ch.getSession() == nil && !ch.ownPublication(req.PubUuid) {
			return "", 0, "", 0, devtext.New(i18n.DevFilesMediaNotFound())
		}
		info, sErr := os.Stat(fmt.Sprintf("%s/%s", cfg.GetStr("otc", "unenc-storage-path"), req.Hash))
		if sErr != nil {
			return "", 0, "", 0, devtext.New(i18n.DevFilesMediaNotFound())
		}
		res = mediastream.Resource{
			Kind:    mediastream.KindPublicationMedia,
			PubUuid: req.PubUuid,
			Hash:    req.Hash,
			Mime:    mediastream.SafeType(pubMime),
			Size:    info.Size(),
		}
		// The same unencrypted bytes for the owner and every friend.
		reuseKey = "pub:" + req.PubUuid + "/" + req.Hash

	case req.Path != "":
		// A library path is the owner's own file - a friend reading the
		// feed has no business reaching one, and only a real session can
		// decrypt it anyway.
		ses := ch.getSession()
		if ses == nil {
			return "", 0, "", 0, devtext.New(i18n.DevErrNotAuthenticated())
		}
		file, fErr := ch.mg.dao.GetFileByPath(req.Path)
		if fErr != nil {
			return "", 0, "", 0, devtext.New(i18n.DevFilesFileNotFound())
		}
		res = mediastream.Resource{
			Kind: mediastream.KindLibraryFile,
			Path: req.Path,
			Hash: file.Hash,
			Mime: file.Mime,
			Size: dao.FileSize(file),
			Keys: ses,
		}
		// One file, as it is now, and only ever the owner's (every session
		// here is): asked again within the reuse window, the same token -
		// the demo device's public password let anyone mint one per ask.
		reuseKey = fmt.Sprintf("file:%q:%s", req.Path, file.Hash)

	default:
		return "", 0, "", 0, devtext.New(i18n.DevFilesNothingToStream())
	}

	return ch.streamURL(reuseKey, res)
}

// streamURL mints a stream for res - or answers "fetch it the usual way"
// (an empty url) for a file not worth streaming. A non-empty reuseKey
// names res exactly, for every caller allowed it: asking again within
// mediastream.ReuseWindow gets the same token rather than a new one.
func (ch *connHandler) streamURL(reuseKey string, res mediastream.Resource) (url string, size int64, mime string, expiresAtMs int64, err error) {
	// Both of these answer "don't stream this, fetch it the usual way",
	// which every client already handles - an empty url is a normal
	// reply, not an error.
	if !mediastream.IsStreamable(res.Mime) {
		return "", res.Size, res.Mime, 0, nil
	}
	if res.Size < mediastream.MinStreamableSize {
		return "", res.Size, res.Mime, 0, nil
	}

	token, expiresAt, tErr := ch.mg.media.Store().IssueShared(reuseKey, res)
	if tErr != nil {
		log.Error("error issuing a media token:", tErr)
		return "", 0, "", 0, devtext.New(i18n.DevFilesStreamFailed())
	}

	// Relative on purpose: the browser is already on the device's own
	// origin (directly on the LAN, or the device's subdomain through the
	// bridge), and a relative URL is correct in both without this code
	// having to know which one it's talking to. The native apps resolve
	// it against the address they're already connected to.
	return "/media/" + token, res.Size, res.Mime, expiresAt.UnixMilli(), nil
}

// safePostFiles hands out a post's files with a type that can't run script
// in this device's origin (mediastream.SafeType): a friend's device chose
// the type of its posts' files, the friend sync keeps only safe ones since
// the 2026-10 review, and rows stored before are made safe here. Returns
// files.
func safePostFiles(files []*pb.File) []*pb.File {
	for _, f := range files {
		f.Mime = mediastream.SafeType(f.Mime)
	}
	return files
}

// ownPublication reports whether pubUuid is one of the device owner's own
// posts - all a friend may read the media of (issue #174): the friends'
// posts cached here are theirs to share, not this device's.
func (ch *connHandler) ownPublication(pubUuid string) bool {
	_, own, found, err := ch.mg.dao.PublicationOwner(pubUuid)
	return err == nil && found && own
}

func tailscaleStatusResponse(state tailscalefunnel.State, errMessage string) *pb.RespTailscaleStatus {
	return &pb.RespTailscaleStatus{
		Installed: state.Installed,
		LoggedIn:  state.LoggedIn,
		FunnelOn:  state.FunnelOn,
		PublicUrl: state.PublicURL,
		LoginUrl:  state.LoginURL,
		Error:     errMessage,
	}
}

// buildUpdateInfo answers issue #94's "is there a new version" question.
//
// A manifest that can't be reached is reported as check_error rather than
// as an RPC error: the device's own installed version and the outcome of
// any previous update are still worth showing, and "GitHub was
// unreachable just now" is a different thing from "this failed".
func buildUpdateInfo(lang string) *pb.RespUpdateInfo {
	status := updater.CurrentStatus()
	out := &pb.RespUpdateInfo{
		CurrentVersion: int32(updater.InstalledVersion()),
		State:          status.State,
		Message:        status.Text(lang),
		LastUpdated:    status.Updated,
	}
	if container.Enabled() {
		containerUpdateInfo(out, lang)
	}
	// Automatic updates: said only where the device can update itself.
	if updater.AutoSupported() {
		on := updater.AutoEnabled()
		out.AutoUpdate = &on
	}

	info, err := updater.Check()
	if err != nil {
		log.Debug("could not check for updates:", err)
		out.CheckError = err.Error()
		return out
	}

	out.LatestVersion = int32(info.LatestVersion)
	out.CurrentLabel = info.CurrentLabel
	out.LatestLabel = info.LatestLabel
	if info.ImageCheckFailed {
		// A container whose registry couldn't be asked: not "up to date",
		// as nothing pending would otherwise read.
		out.CheckError = "could not ask the registry whether the newer releases' images are published" // i18n-ignore: check_error, which the apps only test for, never show
	}
	for _, release := range info.Pending {
		out.Pending = append(out.Pending, &pb.UpdateRelease{
			Version: int32(release.Version),
			Summary: release.Description,
			Kind:    release.Kind,
			Label:   release.Label,
		})
	}

	return out
}

// lang, here and in the two handlers below, is the request's language
// (requestLang): "" for today's English. Replies are written in it
// (replies.go); a request without one gets today's English, byte for byte.
func (ch *connHandler) processNonAuthRequest(env *pb.ReqEnvelope, lang string) (resp *pb.RespEnvelope, closeConn bool) {
	resp = &pb.RespEnvelope{
		Id: env.Id,
	}

	switch p := env.Payload.(type) {
	// Issue #95: the bridge fetches this device's own static web assets
	// through here now (over the same tunnel any other request already
	// uses) instead of keeping its own separate, driftable copy - see
	// staticassets.Resolve for the actual security guarantee. Answers
	// with the exact same generic "not found" either way (a genuinely
	// missing file or a rejected path), never anything path- or
	// filesystem-shaped, to a request that - reached through the bridge -
	// could be coming from anyone on the internet, not just this device's
	// own signed-in owner.
	case *pb.ReqEnvelope_ReqGetMediaRange:
		// Issue #110: how the bridge reads a span of a device's media on
		// a browser's behalf. Unauthenticated at this tier on purpose,
		// exactly like ReqGetStaticAsset below - the token in the
		// request IS the credential, minted over an authenticated socket
		// for one specific file and expiring on its own (see
		// mediastream). Nothing here can name a file: a caller can only
		// present a token and get back what that token was minted for.
		req := p.ReqGetMediaRange
		content, total, mime, rErr := ch.mg.media.Range(req.Token, req.Offset, req.Length)
		if rErr != nil {
			// Same flat answer for an expired token and a bad offset -
			// there's nothing an unauthenticated caller should learn
			// from the difference.
			if !errors.Is(rErr, mediastream.ErrUnknownToken) {
				log.Error("error reading media range:", rErr)
			}
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesMediaNotFound().Render(lang)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespMediaRange{
			RespMediaRange: &pb.RespMediaRange{
				Content:   content,
				Offset:    req.Offset,
				TotalSize: total,
				Mime:      mime,
			},
		}

	case *pb.ReqEnvelope_ReqGetStaticAsset:
		staticAssetReply(ch.mg.staticPath, p.ReqGetStaticAsset.Path, lang, resp)

	case *pb.ReqEnvelope_ReqGetPubKey:
		privKey, err := ch.getOrCreatePrivKey()
		if errors.Is(err, errPeerGone) {
			// No reply reaches it.
			log.Debug("a connection went before its key came")
			resp.Error = true
			resp.ErrorMessage = i18n.DevAuthKeypairFailed().Render(lang)
			break
		}
		if err != nil {
			log.Error("error generating connection keypair:", err)
			resp.Error = true
			resp.ErrorMessage = i18n.DevAuthKeypairFailed().Render(lang)
			break
		}

		pubDER, err := x509.MarshalPKIXPublicKey(&privKey.PublicKey)
		if err != nil {
			log.Error("error marshaling public key:", err)
			resp.Error = true
			resp.ErrorMessage = i18n.DevAuthPublicKeyFailed().Render(lang)
			break
		}

		secretDefined, err := ch.mg.dao.IsSecretDefined()
		if err != nil {
			log.Error("error checking if secret is defined:", err)
			resp.Error = true
			resp.ErrorMessage = i18n.DevAuthDeviceStateFailed().Render(lang)
			break
		}

		resp.Payload = &pb.RespEnvelope_RespPubKey{
			RespPubKey: &pb.PubKey{
				PublicKey:   pubDER,
				IsNewDevice: !secretDefined,
				// Issue #85: lets the pre-auth setup wizard skip the
				// storage/WiFi steps on an additional user's instance -
				// see the field's own comment in messages.proto.
				IsPrimary:    ch.mg.sup != nil,
				Demo:         demoMode,
				DemoPassword: demoPasswordShown(),
				Container:    container.Enabled(),
			},
		}

	case *pb.ReqEnvelope_ReqGetFriendshipStatus:
		if friendDomainTooLong(p.ReqGetFriendshipStatus.Domain) {
			resp.Payload = &pb.RespEnvelope_RespFriendshipStatus{
				RespFriendshipStatus: &pb.FriendshipStatusReply{NotFound: true},
			}
			break
		}
		// Debug, as every request anyone can make before signing in
		// (anonlog.go): a friend's device asks every sync.
		log.Debug("Getting friendship status", p.ReqGetFriendshipStatus.Domain)
		fr, err := ch.mg.social.GetFriendship(p.ReqGetFriendshipStatus.Domain, p.ReqGetFriendshipStatus.Secret)
		log.Debug("Getting friendship status err:", err)
		if errors.Is(err, sql.ErrNoRows) {
			// Issue #25: "we hold nothing for you" is an answer, not a
			// failure - see FriendshipStatus.not_found.
			resp.Payload = &pb.RespEnvelope_RespFriendshipStatus{
				RespFriendshipStatus: &pb.FriendshipStatusReply{NotFound: true},
			}
		} else if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialFriendshipLookupFailed(err.Error()).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespFriendshipStatus{
				RespFriendshipStatus: &pb.FriendshipStatusReply{
					Status: fr.Status,
				},
			}
		}

	case *pb.ReqEnvelope_ReqAuthAsFriend:
		var err error
		var friendship *pb.Friendship
		if friendDomainTooLong(p.ReqAuthAsFriend.Domain) {
			err = sql.ErrNoRows
		} else {
			friendship, err = ch.mg.social.GetFriendship(
				p.ReqAuthAsFriend.Domain,
				p.ReqAuthAsFriend.Secret)
		}

		if err != nil || friendship == nil || friendship.Status != pb.FriendShipStatus_Accepted {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok:       false,
					ErrorMsg: i18n.DevSocialNotAccepted().Render(lang),
				},
			}
			return resp, true
		}
		log.Info("Authenticated as friend")
		// Heard from (see social.cRelinkFreshness).
		if err := ch.mg.dao.TouchFriend(p.ReqAuthAsFriend.Domain); err != nil {
			log.Error("could not record contact with", p.ReqAuthAsFriend.Domain, ":", err)
		}
		ch.setFriendProfile(profile.InitFromPb(ch.mg.dao, friendship.OriginProfile))

		resp.Payload = &pb.RespEnvelope_RespAck{
			RespAck: &pb.Ack{
				Ok: true,
			},
		}

	case *pb.ReqEnvelope_ReqFriendshipInterDelete:
		// Issue #25: the other device deleted the friendship; its secret is
		// what authorises dropping our copy (see ExternalFriendshipDelete).
		if friendDomainTooLong(p.ReqFriendshipInterDelete.Domain) {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{Ok: false, ErrorMsg: i18n.DevSocialNotFoundError().Render(lang)},
			}
			return resp, true
		}
		// Its secret checked, ExternalFriendshipDelete logs the deletion.
		log.Debug("Friendship deleted by the other side:", p.ReqFriendshipInterDelete.Domain)
		if err := ch.mg.social.ExternalFriendshipDelete(p.ReqFriendshipInterDelete.Domain, p.ReqFriendshipInterDelete.Secret, p.ReqFriendshipInterDelete.ForgetMe); err != nil {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{Ok: false, ErrorMsg: i18n.DevErrErrorDetail(devtext.Text(lang, err)).Render(lang)},
			}
			return resp, true
		}
		resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}

	case *pb.ReqEnvelope_ReqDidSendFriendshipReq:
		var err error
		var friendship *pb.Friendship
		if friendDomainTooLong(p.ReqDidSendFriendshipReq.Domain) {
			err = sql.ErrNoRows
		} else {
			friendship, err = ch.mg.social.GetFriendship(
				p.ReqDidSendFriendshipReq.Domain,
				p.ReqDidSendFriendshipReq.Secret)
		}

		// Issue #102: this is the anti-spoofing check behind
		// ExternalFriendshipRequest - a friend's device calls back here to
		// confirm we actually hold a friendship record for its domain+secret
		// before it accepts a request claiming to be from us. The previous
		// `&&` only rejected when BOTH err was set and friendship was nil;
		// GetFriendship never actually returns any other combination today,
		// but that made the check accidentally rely on that implementation
		// detail rather than being correct on its own terms. Use `||` like
		// the equivalent ReqAuthAsFriend check above.
		if err != nil || friendship == nil {
			errMsg := i18n.DevSocialNotFound().Render(lang)
			if err != nil {
				errMsg = i18n.DevErrErrorDetail(devtext.Text(lang, err)).Render(lang)
			}
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok:       false,
					ErrorMsg: errMsg,
				},
			}
			return resp, true
		}
		log.Info("Authenticated session")

		resp.Payload = &pb.RespEnvelope_RespAck{
			RespAck: &pb.Ack{
				Ok: true,
			},
		}

	case *pb.ReqEnvelope_ReqFriendshipInterRequest:
		// A request with no profile is no device's: every one sends its
		// own (SendFriendshipReq). It used to be read unchecked, and a few
		// bytes from anyone made a panic and a stack trace in the log each
		// time.
		origin := p.ReqFriendshipInterRequest.GetOriginProfile()
		if friendDomainTooLong(p.ReqFriendshipInterRequest.Domain) || origin == nil {
			// Before ExternalFriendshipRequest, whose errors quote the
			// domain into the log and the reply.
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{Ok: false, ErrorMsg: i18n.DevSocialRequestRefusedError().Render(lang)},
			}
			return resp, true
		}
		var err error
		err = ch.mg.social.ExternalFriendshipRequest(
			p.ReqFriendshipInterRequest.Domain,
			p.ReqFriendshipInterRequest.Secret,
			origin.GetName(),
			origin.GetText(),
			origin.GetImage())

		// Issue #140: re-linked an accepted friendship - tell the sender
		// so it doesn't sit on "pending" until the next sync.
		if errors.Is(err, social.ErrFriendsAgain) {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true, Code: "accepted"}}
			return resp, true
		}
		if err != nil {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok:       false,
					ErrorMsg: i18n.DevErrErrorDetail(devtext.Text(lang, err)).Render(lang),
				},
			}
			return resp, true
		}
		log.Info("Authenticated session")

		resp.Payload = &pb.RespEnvelope_RespAck{
			RespAck: &pb.Ack{
				Ok: true,
			},
		}

	case *pb.ReqEnvelope_ReqAuth:
		addr := ch.addr()
		// Issue #117: refused outright while this address is locked out,
		// before the password is even looked at.
		if retry, blocked := session.Attempts.Blocked(addr); blocked {
			lockedOutAttempt(addr, retry)
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: tooManyAttemptsAck(int32(retry.Seconds()+0.999), lang)}
			return resp, true
		}

		// The generation the password is checked under: a change that
		// comes meanwhile leaves this sign-in out (signIn).
		gen := session.PasswordGeneration()
		var ses *session.Session
		// Checked again, and the outcome recorded, in turn with every other
		// password check (see Attempt): guesses queued behind a failure are
		// refused once the limit trips, without an Argon2 derivation each.
		retry, blocked, locked, err := session.Attempts.Attempt(addr, func() error {
			key, err := ch.decryptSecret(p.ReqAuth.Key)
			if err != nil {
				return err
			}
			ses, err = session.New(p.ReqAuth.Uuid, key, p.ReqAuth.Create, ch.mg.dao)
			return err
		})
		if blocked {
			lockedOutAttempt(addr, retry)
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: tooManyAttemptsAck(int32(retry.Seconds()+0.999), lang)}
			return resp, true
		}

		if errors.Is(err, session.ErrPasswordTooShort) {
			// Choosing the first password, not guessing one: no delay, not
			// counted toward the lockout, and the reason is said. No Code:
			// the phone apps take any sign-in code for the bridge's "device
			// unreachable" and would keep retrying behind that screen.
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{Ok: false, ErrorMsg: devtext.Text(lang, err)},
			}
			return resp, true
		}
		if err != nil {
			// Deliberate delay on a failed auth attempt: was `time.Sleep(1)`,
			// which is 1 *nanosecond* (time.Sleep takes a Duration, i.e.
			// nanoseconds) — no throttling at all against repeated guesses.
			time.Sleep(cFailedPasswordDelay)
			ack := &pb.Ack{Ok: false, ErrorMsg: i18n.DevErrErrorDetail(devtext.Text(lang, err)).Render(lang)}
			// Issue #117: the attempt that spends the allowance is answered
			// with the lockout itself, so the client can say when to retry.
			if locked > 0 {
				log.Info("too many failed password attempts from", addr, "- locked out for", locked)
				ack = tooManyAttemptsAck(int32(locked.Seconds()), lang)
			}
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: ack}
			return resp, true
		}
		if !ch.signIn(ses, gen) {
			// The password was changed while this one was checked: no
			// guess, but nothing to sign in with either.
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: false, ErrorMsg: i18n.DevAuthSessionExpired().Render(lang)}}
			return resp, true
		}
		ch.mg.startBackfillOnce(ses)
		log.Info("Authenticated session")

		// One-off self-healing sweep for any face row written before
		// encryption-at-rest was added for it - see MigrateLegacyFace
		// Encryption's doc comment. Backgrounded, and a no-op after the
		// first sign-in of the process whose pass succeeded: it must never
		// delay the auth response.
		go ch.mg.filesManager.MigrateLegacyFaceEncryption(ch.getSession())

		resp.Payload = &pb.RespEnvelope_RespAck{
			RespAck: &pb.Ack{
				Ok: true,
			},
		}

	// Issue #117: the bridge telling this relay who it now serves. Only from
	// a connection this device opened to the bridge - a direct client
	// naming an address for itself is ignored, and told nothing.
	case *pb.ReqEnvelope_ReqBridgeClientInfo:
		if ch.fromBridge {
			ch.mu.Lock()
			if ch.clientInfoSet {
				log.Debug("ignoring a repeated BridgeClientInfo on a bridge connection")
			} else {
				ch.remoteAddr = p.ReqBridgeClientInfo.RemoteAddr
				ch.clientInfoSet = true
			}
			ch.mu.Unlock()
		} else {
			log.Debug("ignoring BridgeClientInfo on a direct connection from", ch.addr())
		}
		resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}

	case *pb.ReqEnvelope_ReqAuthWithToken:
		// Issue #101: the token-redemption counterpart to ReqAuth above -
		// see session/tokens.go's doc comment for why a browser holds one
		// of these instead of the real password. RedeemToken hands back
		// the exact *Session a real password login already built, so
		// there's no vault/Argon2id work to redo here at all.
		var ses *session.Session
		var gen uint64
		var ok bool
		if p.ReqAuthWithToken.Screen {
			// The device's own screen's key (session/screenkey.go), from
			// that screen only. A vault that can't be read is no verdict
			// on the key: answered as the storage missing, which the web
			// app waits out and keeps the key through.
			var err error
			if ch.screen {
				ses, gen, ok, err = session.RedeemScreenKey(p.ReqAuthWithToken.Token, ch.mg.dao)
			}
			if err != nil {
				log.Error("error reading the vault for the screen's key:", err)
				resp.Error = true
				resp.ErrorCode = CodeStorageUnavailable
				resp.ErrorMessage = i18n.DevErrStorageUnavailable().Render(lang)
				break
			}
		} else {
			ses, gen, ok = session.RedeemToken(p.ReqAuthWithToken.Token)
		}
		if ok {
			ok = ch.signIn(ses, gen)
		}
		if !ok {
			// Deliberately does NOT close the connection, unlike ReqAuth's
			// own failure path above: an expired token is the completely
			// ordinary case here (every tab that sits untouched for an
			// hour), and the client's very next move is to fall back to
			// the sign-in form - which needs this connection to ask
			// GetPubKey/IsNewDevice over. Closing it out from under those
			// left them waiting on a response that could never arrive, and
			// the app rendered an empty page instead of the sign-in form
			// (caught live on pit). There's nothing to throttle here
			// either: unlike a guessable password, these are 256 random
			// bits.
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok:       false,
					ErrorMsg: i18n.DevAuthSessionExpired().Render(lang),
				},
			}
			break
		}
		ch.mg.startBackfillOnce(ses)
		if p.ReqAuthWithToken.Screen {
			log.Info("Authenticated session via the screen's key")
		} else {
			log.Info("Authenticated session via token")
		}

		resp.Payload = &pb.RespEnvelope_RespAck{
			RespAck: &pb.Ack{
				Ok: true,
			},
		}

	// Issue #180: a shared gallery, for anyone with its link. Every
	// failure is the same answer, so a guess learns nothing.
	case *pb.ReqEnvelope_ReqOpenSharedGallery:
		log.Debug("Open shared gallery")
		g, err := ch.mg.filesManager.OpenSharedGallery(p.ReqOpenSharedGallery.Uuid, p.ReqOpenSharedGallery.Secret)
		if err != nil {
			resp.Error, resp.ErrorMessage = true, devtext.Text(lang, filesmanager.ErrNoSuchGallery)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespSharedGallery{RespSharedGallery: g}

	// Rating (release 163): a visitor rating one of a gallery's photos.
	// Public like the gallery's other requests - a link that doesn't open
	// gets their one answer - and limited per address (rating.go).
	case *pb.ReqEnvelope_ReqRateSharedGalleryItem:
		log.Debug("Rate shared gallery item")
		ch.rateSharedGalleryItem(p.ReqRateSharedGalleryItem, resp, lang)

	case *pb.ReqEnvelope_ReqGetSharedGalleryItem:
		r := p.ReqGetSharedGalleryItem
		data, size, mime, err := ch.mg.filesManager.ReadSharedGalleryItem(r.Uuid, r.Secret, int(r.Index), r.Part, r.Offset, int(r.Length))
		if err != nil {
			resp.Error, resp.ErrorMessage = true, devtext.Text(lang, filesmanager.ErrNoSuchGallery)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespFileChunk{RespFileChunk: &pb.FileChunk{Mime: mime, Size: size, Offset: r.Offset, Data: data}}

	case *pb.ReqEnvelope_ReqGetSharedGalleryStream:
		r := p.ReqGetSharedGalleryStream
		res, err := ch.mg.filesManager.SharedGalleryStream(r.Uuid, r.Secret, int(r.Index))
		if err != nil {
			resp.Error, resp.ErrorMessage = true, devtext.Text(lang, filesmanager.ErrNoSuchGallery)
			break
		}
		// The uuid and secret were checked above; a gallery has one secret.
		url, size, mime, exp, err := ch.streamURL(fmt.Sprintf("gallery:%s/%d", r.Uuid, r.Index), res)
		if err != nil {
			resp.Error, resp.ErrorMessage = true, devtext.Text(lang, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespMediaUrl{RespMediaUrl: &pb.RespMediaURL{Url: url, TotalSize: size, Mime: mime, ExpiresAtUnixMs: exp}}

	case *pb.ReqEnvelope_ReqDownloadSharedLink:
		log.Debug("Download link")

		if r := p.ReqDownloadSharedLink; r.Length > 0 {
			data, size, err := ch.mg.filesManager.OpenSharedLinkRange(r.Uuid, r.Secret, r.Offset, int(r.Length))
			if err != nil {
				resp.Error = true
				resp.ErrorMessage = sharedLinkFailure(lang, err)
				break
			}
			// Issue #180: the list in Settings counts downloads - one per
			// download, at its first part.
			if r.Offset == 0 {
				ch.mg.filesManager.CountSharedLinkOpen(r.Uuid)
			}
			resp.Payload = &pb.RespEnvelope_RespFileChunk{RespFileChunk: &pb.FileChunk{
				Mime: "application/zip", Size: size, Offset: r.Offset, Data: data,
			}}
			break
		}
		fileContent, err := ch.mg.filesManager.OpenSharedLink(p.ReqDownloadSharedLink.Uuid, p.ReqDownloadSharedLink.Secret)

		if err != nil {
			resp.Error = true
			resp.ErrorMessage = sharedLinkFailure(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespSharedFiles{
				RespSharedFiles: &pb.SharedFiles{
					Content: fileContent,
				},
			}
		}

	case *pb.ReqEnvelope_ReqGetProfile:
		log.Debug("Get profile")

		resp.Payload = &pb.RespEnvelope_RespProfile{
			RespProfile: &pb.Profile{
				Name:  ch.mg.profile.Name(),
				Image: ch.mg.profile.Image(),
				Text:  ch.mg.profile.Text(),
			},
		}

	default:
		return nil, false
	}

	return
}

func (ch *connHandler) processAuthAsFriendRequest(env *pb.ReqEnvelope, lang string) (resp *pb.RespEnvelope, closeConn bool) {
	resp = &pb.RespEnvelope{
		Id: env.Id,
	}

	// Issue #174: a friend's access is checked on every request, not only
	// when its device signed in - an unfriended device kept its open
	// connection. While this device waits for that friend to delete what it
	// shared ("leaving"), the friend gets its events (the request is one)
	// and nothing else.
	friend := ch.getFriendProfile()
	isFriend := friend != nil && ch.getSession() == nil
	if isFriend {
		accepted, leaving, err := ch.mg.dao.FriendshipAccess(friend.Domain())
		if err != nil || !accepted {
			return notAuthenticatedResponse(env.Id, lang), true
		}
		if _, events := env.Payload.(*pb.ReqEnvelope_ReqGetEvents); leaving && !events {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialNoLongerFriends().Render(lang)
			return resp, false
		}
	}

	switch p := env.Payload.(type) {

	case *pb.ReqEnvelope_ReqGetEvents:
		log.Info("Getting events")
		requester := ""
		if isFriend {
			requester = friend.Domain()
		}
		events, err := ch.mg.social.GetEvents(ch.mg.profile, p.ReqGetEvents.Since.AsTime(), p.ReqGetEvents.Total, requester)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialEventsFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespEvents{
				RespEvents: &pb.Events{
					Events: events,
				},
			}
		}

	case *pb.ReqEnvelope_ReqGetMediaUrl:
		// Issue #110: hands back a URL a video player can stream from,
		// instead of the whole file. Same tier as ReqGetPublicationMedia
		// below, because a friend watching a video in the feed needs
		// this exactly as much as the owner does - but a library path is
		// the owner's own file, so that half is session-only (checked
		// inside).
		url, size, mime, expiresAt, err := ch.issueMediaURL(p.ReqGetMediaUrl)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = devtext.Text(lang, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespMediaUrl{
			RespMediaUrl: &pb.RespMediaURL{
				Url:             url,
				TotalSize:       size,
				Mime:            mime,
				ExpiresAtUnixMs: expiresAt,
			},
		}

	case *pb.ReqEnvelope_ReqGetPublicationMedia:
		// Issue #107: the bytes a feed client needs to actually play a
		// video (or show a full-size image) from the timeline. Same tier
		// as ReqGetSocialPublicationFiles below - a friend reading the
		// feed needs this exactly as much as the owner does.
		req := p.ReqGetPublicationMedia
		if isFriend && !ch.ownPublication(req.PubUuid) {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialMediaNotAvailable().Render(lang)
			break
		}
		content, mime, err := ch.mg.social.GetPublicationMedia(req.PubUuid, req.Hash)
		if errors.Is(err, filesmanager.ErrTooLarge) {
			// Played from its stream (GetMediaURL) instead; a friend's
			// device keeps its thumbnail.
			log.Info("a post's file is too large to send whole:", req.Hash)
			resp.Error = true
			resp.ErrorMessage = devtext.Text(lang, err)
			contentCode(resp, err)
		} else if err != nil {
			log.Error("error reading publication media:", err)
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialMediaNotAvailable().Render(lang)
		} else {
			// Rows stored before friends' types were checked too
			// (safePostFiles).
			media := &pb.File{Hash: req.Hash, Mime: mediastream.SafeType(mime), Content: content}
			dao.SetFileSize(media, int64(len(content)))
			resp.Payload = &pb.RespEnvelope_RespFile{RespFile: media}
		}

	case *pb.ReqEnvelope_ReqGetSocialPublicationFiles:
		log.Info("Getting social publication")
		if isFriend && !ch.ownPublication(p.ReqGetSocialPublicationFiles.Uuid) {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialNoSuchPost().Render(lang)
			break
		}
		files, err := ch.mg.social.GetPublicationFiles(p.ReqGetSocialPublicationFiles.Uuid)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialPostsFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespSocialPublicationFiles{
				RespSocialPublicationFiles: &pb.SocialPublicationFiles{
					Files: safePostFiles(files),
				},
			}
		}

	case *pb.ReqEnvelope_ReqGetSocialPublications:
		log.Info("Getting social publications")
		publications, err := ch.mg.social.GetPublications(ch.mg.profile, p.ReqGetSocialPublications.Since.AsTime(), p.ReqGetSocialPublications.Total, ch.getFriendProfile() != nil, p.ReqGetSocialPublications.ExcludeUuids)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialPostsFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			for _, pub := range publications.Publications {
				safePostFiles(pub.Files)
			}
			resp.Payload = &pb.RespEnvelope_RespSocialPublications{
				RespSocialPublications: publications,
			}
		}

	default:
		return nil, false
	}

	return
}

func (ch *connHandler) processAuthRequest(env *pb.ReqEnvelope, lang string) (resp *pb.RespEnvelope, closeConn bool) {
	resp = &pb.RespEnvelope{
		Id: env.Id,
	}
	// Read once, up front: requests on a connection are now processed
	// concurrently (see handleConnection), so ses could otherwise be
	// read multiple times as this function runs, each call independently
	// locking - fine for correctness (it's not going to change again once
	// set), but there's no reason to pay for repeated locking within a
	// single request's handling.
	ses := ch.getSession()

	switch p := env.Payload.(type) {
	case *pb.ReqEnvelope_ReqNewSocialPublication:
		log.Info("New social publication")

		uuid, err := ch.mg.social.NewPublication(ses, p.ReqNewSocialPublication.Text, p.ReqNewSocialPublication.Paths, p.ReqNewSocialPublication.Trims)

		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialPostFailed(devtext.Text(lang, err)).Render(lang)
			contentCode(resp, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespNewSocial{
				RespNewSocial: &pb.NewSocial{
					Uuid: uuid,
				},
			}
		}

	case *pb.ReqEnvelope_ReqNewSocialComment:
		log.Info("Getting social publications")
		err := ch.mg.social.NewSocialComment(ch.mg.profile, p.ReqNewSocialComment.PubUuid, p.ReqNewSocialComment.Comment)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialCommentFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok: true,
				},
			}
		}

	case *pb.ReqEnvelope_ReqDelSocialPublication:
		log.Info("Deleting social publication:", p.ReqDelSocialPublication.PubUuid)
		err := ch.mg.social.DeletePublication(p.ReqDelSocialPublication.PubUuid)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialDeletePostFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok: true,
				},
			}
		}

	case *pb.ReqEnvelope_ReqDelSocialComment:
		log.Info("Deleting social comment:", p.ReqDelSocialComment.CommentUuid)
		err := ch.mg.social.DeleteComment(p.ReqDelSocialComment.CommentUuid)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialDeleteCommentFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok: true,
				},
			}
		}

	case *pb.ReqEnvelope_ReqDeleteFriendship:
		// Issue #25.
		log.Info("Delete friendship:", p.ReqDeleteFriendship.Domain)
		r := p.ReqDeleteFriendship
		if err := ch.mg.social.DeleteFriendship(r.Domain, r.DeleteTheirData, r.AskThemToDeleteMine); err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialDeleteFriendshipFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	case *pb.ReqEnvelope_ReqChangeFriendStatus:
		log.Info("Change friend status:", p.ReqChangeFriendStatus.Domain, p.ReqChangeFriendStatus.Status)
		err := ch.mg.social.ChangeFriendStatus(p.ReqChangeFriendStatus.Domain, p.ReqChangeFriendStatus.Status)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialChangeStatusFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok: true,
				},
			}
		}

	case *pb.ReqEnvelope_ReqLikePublication:
		log.Info("Liking publication", ch.mg.profile.Domain(), "-", p.ReqLikePublication.PubUuid)
		_, err := ch.mg.social.NewLikePublication(ch.mg.profile, p.ReqLikePublication.PubUuid)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialLikePostFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok: true,
				},
			}
		}

	case *pb.ReqEnvelope_ReqLikeComment:
		log.Info("Liking comment", ch.mg.profile.Domain(), "-", p.ReqLikeComment.CommentUuid)
		_, err := ch.mg.social.NewLikePublicationComment(ch.mg.profile, p.ReqLikeComment.CommentUuid)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialLikeCommentFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok: true,
				},
			}
		}

	case *pb.ReqEnvelope_ReqGetPublicationLikers:
		log.Info("Getting publication likers", p.ReqGetPublicationLikers.PubUuid)
		likers, err := ch.mg.social.GetPublicationLikers(p.ReqGetPublicationLikers.PubUuid)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialPostLikersFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespLikers{
				RespLikers: &pb.Likers{
					Likers: likers,
				},
			}
		}

	case *pb.ReqEnvelope_ReqGetCommentLikers:
		log.Info("Getting comment likers", p.ReqGetCommentLikers.CommentUuid)
		likers, err := ch.mg.social.GetCommentLikers(p.ReqGetCommentLikers.CommentUuid)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialCommentLikersFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespLikers{
				RespLikers: &pb.Likers{
					Likers: likers,
				},
			}
		}

	case *pb.ReqEnvelope_ReqFriendshipsList:
		log.Info("Friendship list request")
		friendships, err := ch.mg.social.GetFriendships()
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialFriendshipsFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			log.Debug("Sending back list of frnedships", len(friendships))
			// The secret is the credential AuthAsFriend accepts, for this
			// device and the friend's alike: it never goes to a client (no
			// client reads it). Cloned, so a cached row would keep its own.
			for i, f := range friendships {
				c := proto.Clone(f).(*pb.Friendship)
				c.Secret = ""
				friendships[i] = c
			}
			resp.Payload = &pb.RespEnvelope_RespFriendships{
				RespFriendships: &pb.Friendships{
					Friendships: friendships,
				},
			}
		}

	case *pb.ReqEnvelope_ReqFriendshipRequest:
		log.Info("Friendship request:", p.ReqFriendshipRequest.Domain)
		err := ch.mg.social.SendFriendshipReq(p.ReqFriendshipRequest.Domain)
		// An Ack either way: every client shows an Ack's error text, while
		// a bare envelope error came out as "Unexpected response" on the
		// web (issue #140).
		if errors.Is(err, social.ErrFriendsAgain) {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true, Code: "accepted"}}
		} else if err != nil {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: false, ErrorMsg: i18n.DevSocialRequestFailed(devtext.Text(lang, err)).Render(lang)}}
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok: true,
				},
			}
		}

	// Issue #180: shared galleries and the list of share links.
	case *pb.ReqEnvelope_ReqPreviewSharedGallery:
		pv, err := ch.mg.filesManager.PreviewSharedGallery(p.ReqPreviewSharedGallery.Source)
		if err != nil {
			resp.Error, resp.ErrorMessage = true, errText(lang, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespSharedGalleryPreview{RespSharedGalleryPreview: pv}

	case *pb.ReqEnvelope_ReqCreateSharedGallery:
		log.Info("Create shared gallery")
		r := p.ReqCreateSharedGallery
		job, err := ch.mg.filesManager.StartRatedSharedGallery(ses, r.Source, r.Description, r.TtlHours, ch.mg.settings.Domain(), r.LowRes, r.Rating)
		if err != nil {
			resp.Error, resp.ErrorMessage = true, errText(lang, err)
			contentCode(resp, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespSharedGalleryJob{RespSharedGalleryJob: job}

	case *pb.ReqEnvelope_ReqGetSharedGalleryJob:
		job, ok := filesmanager.SharedGalleryJobState(p.ReqGetSharedGalleryJob.JobId, lang)
		if !ok {
			resp.Error, resp.ErrorMessage = true, i18n.DevFilesNoSuchJob().Render(lang)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespSharedGalleryJob{RespSharedGalleryJob: job}

	case *pb.ReqEnvelope_ReqListSharedLinks:
		links, err := ch.mg.filesManager.ListSharedLinks(ses)
		if err != nil {
			resp.Error, resp.ErrorMessage = true, errText(lang, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespSharedLinks{RespSharedLinks: &pb.SharedLinks{Links: links}}

	case *pb.ReqEnvelope_ReqDeleteSharedLink:
		log.Info("Delete shared link")
		if err := ch.mg.filesManager.DeleteSharedLinkNow(p.ReqDeleteSharedLink.Uuid); err != nil {
			resp.Error, resp.ErrorMessage = true, errText(lang, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}

	case *pb.ReqEnvelope_ReqShareFilesLink:
		log.Debug("Sharing files with path:", p.ReqShareFilesLink.Paths)
		link, err := ch.mg.filesManager.GetSharedLink(ses, p.ReqShareFilesLink.Paths, ch.mg.settings.Domain())
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesShareLinkFailed(devtext.Text(lang, err)).Render(lang)
			contentCode(resp, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespShareLink{
				RespShareLink: &pb.ShareLink{
					Link: link,
				},
			}
		}

	case *pb.ReqEnvelope_ReqUploadFile:
		log.Debug("Uploading file with path:", p.ReqUploadFile.Path)
		pbFile, err := ch.mg.filesManager.UploadFile(ses, p.ReqUploadFile.Path, p.ReqUploadFile.Content, p.ReqUploadFile.ForceOverride, p.ReqUploadFile.Created, p.ReqUploadFile.Modified, p.ReqUploadFile.CloudId)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesUploadFailed(devtext.Text(lang, err)).Render(lang)
			if errors.Is(err, filesmanager.ErrDuplicatedFile) {
				resp.ErrorCode = cCodeDuplicatedFile
			}
			contentCode(resp, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespFile{
				RespFile: pbFile,
			}
		}

	// Chunked transfers: a file moves in pieces of at most 4 MB, so no
	// message holds a whole file (see files_manager/chunked.go).
	case *pb.ReqEnvelope_ReqReadFile:
		r := p.ReqReadFile
		file, data, size, err := ch.mg.filesManager.ReadFile(ses, r.Path, r.Hash, r.Offset, int(r.Length))
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesReadFailed(devtext.Text(lang, err)).Render(lang)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespFileChunk{RespFileChunk: &pb.FileChunk{
			Path: file.Path, Hash: file.Hash, Mime: file.Mime, Size: size, Offset: r.Offset, Data: data,
			Created: file.Created, Modified: file.Modified,
		}}

	// Issue #205: an upload begun with its sha256 outlives this
	// connection, and a BeginUpload of the same path, size and sha256 from
	// any connection goes on from UploadStarted.received; the connection
	// that began it last is the one that drives it (ch, the owner).
	case *pb.ReqEnvelope_ReqBeginUpload:
		r := p.ReqBeginUpload
		id, received, err := ch.mg.filesManager.BeginUpload(ses, r.Path, r.Size, r.ForceOverride, r.Created, r.Modified, r.CloudId, r.Sha256, ch)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesUploadStartFailed(devtext.Text(lang, err)).Render(lang)
			// A name another file's differs from only by spaces at its
			// end, without override (filesmanager.SpacesNameError): the
			// clients take it from any step of an upload.
			if errors.Is(err, filesmanager.ErrDuplicatedFile) {
				resp.ErrorCode = cCodeDuplicatedFile
			}
			contentCode(resp, err)
			break
		}
		log.Debug("Chunked upload of", r.Path, "-", r.Size, "bytes, from", received)
		resp.Payload = &pb.RespEnvelope_RespUploadStarted{RespUploadStarted: &pb.UploadStarted{UploadId: id, Received: received}}

	case *pb.ReqEnvelope_ReqUploadChunk:
		r := p.ReqUploadChunk
		received, err := ch.mg.filesManager.UploadChunk(ses, r.UploadId, r.Offset, r.Data, ch)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesUploadReceiveFailed(devtext.Text(lang, err)).Render(lang)
			if errors.Is(err, filesmanager.ErrOutOfOrder) {
				resp.ErrorCode = "out_of_order"
			}
			contentCode(resp, err)
		}
		resp.Payload = &pb.RespEnvelope_RespUploadProgress{RespUploadProgress: &pb.UploadProgress{Received: received}}

	case *pb.ReqEnvelope_ReqFinishUpload:
		file, err := ch.mg.filesManager.FinishUpload(ses, p.ReqFinishUpload.UploadId, p.ReqFinishUpload.Sha256, ch)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesUploadFinishFailed(devtext.Text(lang, err)).Render(lang)
			if errors.Is(err, filesmanager.ErrDuplicatedFile) {
				resp.ErrorCode = cCodeDuplicatedFile
			}
			contentCode(resp, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespFile{RespFile: file}

	case *pb.ReqEnvelope_ReqHasFile:
		exists, err := ch.mg.filesManager.HasFile(p.ReqHasFile.Hash, p.ReqHasFile.CloudId)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesHashCheckFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespFileExists{
				RespFileExists: &pb.FileExists{Exists: exists},
			}
		}

	case *pb.ReqEnvelope_ReqHasCloudIds:
		found, err := ch.mg.filesManager.HasCloudIDs(p.ReqHasCloudIds.CloudIds)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesCloudIdsFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			out := &pb.CloudIdsFound{}
			for id, hash := range found {
				out.Files = append(out.Files, &pb.CloudIdFile{CloudId: id, Hash: hash})
			}
			resp.Payload = &pb.RespEnvelope_RespCloudIdsFound{RespCloudIdsFound: out}
		}

	case *pb.ReqEnvelope_ReqHasHashes:
		// Free up space: a phone deletes its copies of what this answers.
		found, err := ch.mg.filesManager.HasHashes(p.ReqHasHashes.Hashes)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesHashCheckFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespHashesFound{RespHashesFound: &pb.HashesFound{Hashes: found}}
		}

	case *pb.ReqEnvelope_ReqLinkFile:
		log.Debug("Linking file with path:", p.ReqLinkFile.Path, "to hash:", p.ReqLinkFile.Hash)
		pbFile, err := ch.mg.filesManager.LinkFile(ses, p.ReqLinkFile.Path, p.ReqLinkFile.Hash, p.ReqLinkFile.ForceOverride, p.ReqLinkFile.Created, p.ReqLinkFile.Modified, p.ReqLinkFile.CloudId)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesLinkFailed(devtext.Text(lang, err)).Render(lang)
			if errors.Is(err, filesmanager.ErrDuplicatedFile) {
				resp.ErrorCode = cCodeDuplicatedFile
			}
		} else {
			resp.Payload = &pb.RespEnvelope_RespFile{
				RespFile: pbFile,
			}
		}

	case *pb.ReqEnvelope_ReqGetFile:
		log.Debug("Get file with path:", p.ReqGetFile.Path)
		pbFile, err := ch.mg.filesManager.GetFile(ses, p.ReqGetFile.Path, p.ReqGetFile.Hash)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesRetrieveFailed(devtext.Text(lang, err)).Render(lang)
			contentCode(resp, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespFile{
				RespFile: pbFile,
			}
		}

	// Issue #41: "More info" in the photo gallery — camera/EXIF metadata
	// computed live from the file's own bytes, nothing persisted.
	case *pb.ReqEnvelope_ReqGetFileInfo:
		log.Debug("Get file info with path:", p.ReqGetFileInfo.Path)
		info, err := ch.mg.filesManager.GetFileInfo(ses, p.ReqGetFileInfo.Path)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesInfoFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespFileInfo{
				RespFileInfo: info,
			}
		}

	case *pb.ReqEnvelope_ReqDelFile:
		log.Debug("Del file by path:", p.ReqDelFile.Path, "every copy:", p.ReqDelFile.GetEveryCopy(), "shown hash:", p.ReqDelFile.GetHash())
		// Issue #116: a directory path deletes everything under it.
		// Issue #201: every_copy deletes every path holding a file's
		// content, or nothing; hash, when set, must still be a file's
		// content, or nothing is deleted.
		var err error
		if p.ReqDelFile.GetEveryCopy() {
			err = ch.mg.filesManager.DelEveryCopy(ses, p.ReqDelFile.Path, p.ReqDelFile.GetHash())
		} else {
			err = ch.mg.filesManager.DelPath(ses, p.ReqDelFile.Path, p.ReqDelFile.GetHash())
		}
		var copyLocked *filesmanager.CopyUploadOnlyError
		var changed *filesmanager.ContentChangedError
		if errors.As(err, &copyLocked) {
			// Its message names a folder: never at Info (issue #156).
			log.Info("a delete of every copy was refused: a copy is in an upload-only folder")
			log.Debug("the upload-only folder holding a copy:", copyLocked.Folder)
			resp.Error = true
			resp.ErrorCode = cCodeCopyUploadOnly
			resp.ErrorMessage = devtext.Text(lang, err)
		} else if errors.As(err, &changed) {
			log.Info("a delete was refused: the path holds other content than the client showed")
			resp.Error = true
			resp.ErrorCode = cCodeContentChanged
			resp.ErrorMessage = devtext.Text(lang, err)
		} else if err != nil {
			// This used to only ever reach the client, never the server's
			// own log — tracking down a real "Delete failed" report meant
			// searching the log for an error that was never actually
			// written there, only sent over the wire.
			log.Error("error trying to delete a file:", err)
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesDeleteFailed(devtext.Text(lang, err)).Render(lang)
			if errors.Is(err, filesmanager.ErrUploadOnly) {
				resp.ErrorCode = "upload_only"
				resp.ErrorMessage = devtext.Text(lang, err)
			}
		} else {
			log.Debug("Deleted file by path:", p.ReqDelFile.Path)
			// Acknoledge the Deletion
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok: true,
				},
			}
		}

	// Photo edits: turn and crop a photo, put its original back, and what
	// the edit's Save asks first (files_manager/edit_image.go).
	case *pb.ReqEnvelope_ReqEditImage:
		log.Debug("Edit image:", p.ReqEditImage.Path, "turns:", p.ReqEditImage.QuarterTurns, "copy:", p.ReqEditImage.AsCopy, "every copy:", p.ReqEditImage.EveryCopy)
		file, err := ch.mg.filesManager.EditImage(ses, p.ReqEditImage, lang)
		if err != nil {
			editError(resp, lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespFile{RespFile: file}
		}

	// Video edits: a cut by time, copied as it is (files_manager/edit_video.go).
	case *pb.ReqEnvelope_ReqEditVideo:
		log.Debug("Edit video:", p.ReqEditVideo.Path, "from:", p.ReqEditVideo.StartSecs, "to:", p.ReqEditVideo.EndSecs, "copy:", p.ReqEditVideo.AsCopy, "every copy:", p.ReqEditVideo.EveryCopy)
		file, err := ch.mg.filesManager.EditVideo(ses, p.ReqEditVideo, lang)
		if err != nil {
			editError(resp, lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespFile{RespFile: file}
		}

	case *pb.ReqEnvelope_ReqRevertImage:
		log.Debug("Revert image:", p.ReqRevertImage.Path, "every copy:", p.ReqRevertImage.EveryCopy)
		file, err := ch.mg.filesManager.RevertImage(ses, p.ReqRevertImage.Path, p.ReqRevertImage.Hash, p.ReqRevertImage.EveryCopy)
		if err != nil {
			editError(resp, lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespFile{RespFile: file}
		}

	case *pb.ReqEnvelope_ReqGetEditState:
		state, err := ch.mg.filesManager.EditState(p.ReqGetEditState.Path)
		if err != nil {
			log.Error("could not tell a photo's edit state:", err)
			resp.Error = true
			resp.ErrorMessage = devtext.Text(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespEditState{RespEditState: state}
		}

	// Settings › Largest files: every content by its size, a page at a
	// time (files_manager/largest.go). Same callers as ListFiles.
	case *pb.ReqEnvelope_ReqListLargestFiles:
		log.Debug("Largest files after:", p.ReqListLargestFiles.After, "limit:", p.ReqListLargestFiles.Limit)
		files, token, err := ch.mg.filesManager.ListLargestFiles(p.ReqListLargestFiles.After, p.ReqListLargestFiles.Limit)
		if err != nil {
			log.Error("error listing the largest files:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespListOfFiles{RespListOfFiles: &pb.ListOfFiles{Files: files, Token: token}}
		}

	// Compress: what each file can become, then the job that makes it so
	// and deletes the originals (files_manager/compress.go, compress_job.go).
	case *pb.ReqEnvelope_ReqGetCompressOptions:
		log.Debug("Compress options of", len(p.ReqGetCompressOptions.Items), "file(s)")
		options, err := ch.mg.filesManager.CompressOptions(ses, p.ReqGetCompressOptions.Items, lang)
		if err != nil {
			compressError(resp, lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespCompressOptions{RespCompressOptions: options}
		}

	case *pb.ReqEnvelope_ReqCompressFiles:
		log.Debug("Compress", len(p.ReqCompressFiles.Tasks), "file(s)")
		job, err := ch.mg.filesManager.CompressFiles(ses, p.ReqCompressFiles.Tasks, lang)
		if err != nil {
			compressError(resp, lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespCompressJob{RespCompressJob: job}
		}

	case *pb.ReqEnvelope_ReqGetCompressJob:
		job, err := ch.mg.filesManager.CompressJob(p.ReqGetCompressJob.Id, lang)
		if err != nil {
			compressError(resp, lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespCompressJob{RespCompressJob: job}
		}

	// Issue #132: upload-only folders and the versions they keep.
	case *pb.ReqEnvelope_ReqSetUploadOnly:
		log.Debug("Set upload only:", p.ReqSetUploadOnly.Path, p.ReqSetUploadOnly.UploadOnly)
		if err := ch.mg.filesManager.SetUploadOnly(p.ReqSetUploadOnly.Path, p.ReqSetUploadOnly.UploadOnly); err != nil {
			resp.Error = true
			var locked *filesmanager.LockedByParentError
			if errors.As(err, &locked) {
				// Issue #186: said as it is - every client shows the
				// message of an error reply.
				resp.ErrorCode = "locked_by_parent"
				resp.ErrorMessage = devtext.Text(lang, err)
			} else {
				resp.ErrorMessage = i18n.DevFilesFolderUpdateFailed(devtext.Text(lang, err)).Render(lang)
			}
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	// Issue #192: folders kept out of Images.
	case *pb.ReqEnvelope_ReqSetOutOfImages:
		log.Debug("Set out of Images:", p.ReqSetOutOfImages.Path, p.ReqSetOutOfImages.OutOfImages)
		if err := ch.mg.filesManager.SetOutOfImages(ses, p.ReqSetOutOfImages.Path, p.ReqSetOutOfImages.OutOfImages); err != nil {
			resp.Error = true
			var byParent *filesmanager.OutOfImagesByParentError
			if errors.As(err, &byParent) {
				// As locked_by_parent: every client shows the message.
				resp.ErrorCode = "out_of_images_by_parent"
				resp.ErrorMessage = devtext.Text(lang, err)
			} else {
				resp.ErrorMessage = i18n.DevFilesFolderUpdateFailed(devtext.Text(lang, err)).Render(lang)
			}
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	case *pb.ReqEnvelope_ReqListOutOfImages:
		folders, err := ch.mg.filesManager.OutOfImagesFolders()
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesOutOfImagesListFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespOutOfImagesFolders{RespOutOfImagesFolders: &pb.OutOfImagesFolders{Paths: folders}}
		}

	case *pb.ReqEnvelope_ReqListFileVersions:
		versions, err := ch.mg.filesManager.FileVersions(p.ReqListFileVersions.Path)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesVersionsFailed(devtext.Text(lang, err)).Render(lang)
		} else {
			resp.Payload = &pb.RespEnvelope_RespFileVersions{RespFileVersions: &pb.FileVersions{Versions: versions}}
		}

	case *pb.ReqEnvelope_ReqListFiles:
		log.Debug("List of file by path:", p.ReqListFiles.Path, p.ReqListFiles.Recursive)
		files, err := ch.mg.filesManager.ListFiles(ses, p.ReqListFiles.Path, p.ReqListFiles.Recursive)
		var folderOut bool
		if err == nil {
			// Issue #192: the explorers' banner. ListFiles has just read
			// the folders, so this is from memory.
			folderOut, err = ch.mg.filesManager.IsOutOfImages(p.ReqListFiles.Path, true)
		}
		if err != nil {
			log.Error("error trying to list files:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			log.Debug("Files to return:", len(files))

			resp.Payload = &pb.RespEnvelope_RespListOfFiles{
				RespListOfFiles: &pb.ListOfFiles{
					Files: files,
					// Issue #192: older devices leave it false, and the
					// explorers then show no control.
					OutOfImagesSupported: true,
					FolderOutOfImages:    folderOut,
				},
			}
		}

	case *pb.ReqEnvelope_ReqGetFolderUsage:
		// Issue #195: Files' Storage view, asked only while it is open -
		// ListFiles never sizes folders. Same callers as ListFiles: the
		// owner, and each user on their own instance; never a friend.
		log.Debug("Folder usage:", p.ReqGetFolderUsage.Path)
		usage, err := ch.mg.filesManager.FolderUsage(p.ReqGetFolderUsage.Path)
		if err != nil {
			log.Error("error measuring a folder's usage:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespFolderUsage{RespFolderUsage: usage}
		}

	case *pb.ReqEnvelope_ReqSearchFiles:
		// The top bar's search: files and folders by path, filled in as
		// ListFiles fills them. The text is Debug only, like every
		// search term.
		log.Debug("Search files:", p.ReqSearchFiles.Query, p.ReqSearchFiles.Limit)
		files, err := ch.mg.filesManager.SearchFiles(p.ReqSearchFiles.Query, p.ReqSearchFiles.Limit)
		if err != nil {
			log.Error("error trying to search files:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespListOfFiles{
				RespListOfFiles: &pb.ListOfFiles{Files: files, OutOfImagesSupported: true},
			}
		}

	case *pb.ReqEnvelope_ReqGetThumbnails:
		files, askAgainFrom := ch.mg.filesManager.Thumbnails(ses, p.ReqGetThumbnails.Paths, p.ReqGetThumbnails.SmallThumbnails)
		resp.Payload = &pb.RespEnvelope_RespListOfFiles{
			RespListOfFiles: &pb.ListOfFiles{Files: files, AskAgainFrom: askAgainFrom},
		}

	case *pb.ReqEnvelope_ReqGetTags:
		log.Info("Get Tags")
		tags, err := ch.mg.dao.GetTags()
		if err != nil {
			log.Error("error trying to get tags:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			log.Debug("Available tags:", len(tags))

			resp.Payload = &pb.RespEnvelope_RespTagsList{
				RespTagsList: &pb.TagsList{
					Tags: tags,
				},
			}
		}

	case *pb.ReqEnvelope_ReqSearchPhotos:
		log.Debug("Search by text:", p.ReqSearchPhotos.Tags)
		// Issue #77: the date scrubber's "jump to date" - Before is only
		// set while dragging the scrubber, nil the rest of the time.
		var before *time.Time
		if p.ReqSearchPhotos.Before != nil {
			t := p.ReqSearchPhotos.Before.AsTime()
			before = &t
		}
		// Issue #194: scrolling up after a jump - the photos after this
		// instant, oldest first, said so in the answer (oldest_first).
		var newerThan *time.Time
		if p.ReqSearchPhotos.NewerThan != nil {
			t := p.ReqSearchPhotos.NewerThan.AsTime()
			newerThan = &t
		}
		// Smart search: ranked by the text, within the other filters.
		text := p.ReqSearchPhotos.Text
		// Rating (release 163): a rated collection filtered and sorted by
		// its photos' stars - ranked, as a tag search.
		rating := ratingQuery(p.ReqSearchPhotos)
		files, token, err := ch.mg.filesManager.ImageSearchRated(rating, text, ch.placesArea(p.ReqSearchPhotos.Area), ses, "", p.ReqSearchPhotos.Tags, p.ReqSearchPhotos.Token, p.ReqSearchPhotos.IncludeVideos, p.ReqSearchPhotos.PersonIds, p.ReqSearchPhotos.GroupId, before, newerThan, p.ReqSearchPhotos.Have, p.ReqSearchPhotos.Limit, p.ReqSearchPhotos.SmallThumbnails, p.ReqSearchPhotos.OmitThumbnails)
		if code, message, refused := smartSearchRefusal(lang, err); refused {
			log.Debug("a text search refused:", code)
			resp.Error = true
			resp.ErrorCode = code
			resp.ErrorMessage = message
		} else if err != nil {
			log.Error("error trying to list files:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			log.Debug("Files to return:", len(files))
			smart := strings.TrimSpace(text) != ""

			resp.Payload = &pb.RespEnvelope_RespListOfFiles{
				RespListOfFiles: &pb.ListOfFiles{
					Files: files,
					Token: token,
					// Every page of a newer_than search, the last and an
					// empty one too: how a client tells this device from
					// one before #194, which answers newest first. A text
					// search is never one, nor a rated collection's ranked
					// by its rating (asked only then: rare).
					OldestFirst: newerThan != nil && !smart && (rating == nil || !ch.mg.filesManager.GroupRated(p.ReqSearchPhotos.GroupId)),
					// A text search while photos the device held are still
					// being described.
					SmartSearchReading: smart && ch.mg.filesManager.SmartSearchReading(),
				},
			}
		}

	case *pb.ReqEnvelope_ReqRandomPhotos:
		// A slideshow's photos in a random order (the web app's
		// Slideshow): a collection's or the library's, a page of a round.
		r := p.ReqRandomPhotos
		files, token, total, err := ch.mg.filesManager.RandomPhotos(ses, r.GroupId, r.Seed, r.After, r.Limit, r.SmallThumbnails)
		if err != nil {
			log.Error("error trying to list a slideshow's photos:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespListOfFiles{
				RespListOfFiles: &pb.ListOfFiles{Files: files, Token: token, RandomTotal: total},
			}
		}

	case *pb.ReqEnvelope_ReqPhotoDateBuckets:
		buckets, err := ch.mg.filesManager.PhotoDateBucketsWithin(ch.placesArea(p.ReqPhotoDateBuckets.Area), p.ReqPhotoDateBuckets.Tags, p.ReqPhotoDateBuckets.PersonIds, p.ReqPhotoDateBuckets.GroupId, p.ReqPhotoDateBuckets.IncludeVideos)
		if err != nil {
			log.Error("error trying to compute photo date buckets:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			pbBuckets := make([]*pb.PhotoDateBucket, len(buckets))
			for i, b := range buckets {
				pbBuckets[i] = &pb.PhotoDateBucket{Month: b.Month, Count: int32(b.Count)}
			}
			resp.Payload = &pb.RespEnvelope_RespPhotoDateBuckets{
				RespPhotoDateBuckets: &pb.RespPhotoDateBuckets{Buckets: pbBuckets},
			}
		}

	// Places, the map in Images.
	case *pb.ReqEnvelope_ReqGetPhotoPlaces:
		req := p.ReqGetPhotoPlaces
		places, err := ch.mg.filesManager.PhotoPlaces(req.Zoom, req.Tiles, req.Tags, req.PersonIds, req.GroupId, req.IncludeVideos)
		if errors.Is(err, filesmanager.ErrPlacesOff) {
			log.Debug("the map asked for while Places is off")
			resp.Error = true
			resp.ErrorCode = cCodePlacesOff
			resp.ErrorMessage = i18n.DevFilesPlacesOff().Render(lang)
		} else if err != nil {
			log.Error("error grouping the photos for the map:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespPhotoPlaces{RespPhotoPlaces: places}
		}

	// On this day (Memories): the best photos of earlier years' same days.
	case *pb.ReqEnvelope_ReqGetMemories:
		memories, err := ch.mg.filesManager.Memories(ses, p.ReqGetMemories)
		if errors.Is(err, filesmanager.ErrMemoriesOff) {
			log.Debug("the memories asked for while On this day is off")
			resp.Error = true
			resp.ErrorCode = cCodeMemoriesOff
			resp.ErrorMessage = i18n.DevFilesMemoriesOff().Render(lang)
		} else if err != nil {
			log.Error("error choosing the memories:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespMemories{RespMemories: memories}
		}

	// On this day: hide something from the memories, or show it again.
	case *pb.ReqEnvelope_ReqHideMemory:
		req := p.ReqHideMemory
		var err error
		if req.ShowAll {
			err = ch.mg.filesManager.ShowAllMemories()
		} else {
			err = ch.mg.filesManager.HideMemory(hiddenMemory(req), req.Show)
		}
		if err != nil {
			log.Error("error hiding a memory, or showing it again:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	// Issue #78: notifications.
	case *pb.ReqEnvelope_ReqListNotifications:
		limit := int(p.ReqListNotifications.Limit)
		if limit <= 0 {
			limit = 50
		}
		notifications, err := ch.mg.social.ListNotifications(limit)
		if err != nil {
			log.Error("error listing notifications:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			localizeAlerts(ch.mg.dao, lang, notifications)
			resp.Payload = &pb.RespEnvelope_RespNotifications{
				RespNotifications: &pb.RespNotifications{Notifications: notifications},
			}
		}

	case *pb.ReqEnvelope_ReqGetNotificationCount:
		count, err := ch.mg.dao.UnacknowledgedNotificationCount()
		if err != nil {
			log.Error("error counting unacknowledged notifications:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespNotificationCount{
				RespNotificationCount: &pb.RespNotificationCount{UnacknowledgedCount: int32(count)},
			}
		}

	case *pb.ReqEnvelope_ReqMarkNotificationsAcknowledged:
		if err := ch.mg.dao.MarkAllNotificationsAcknowledged(); err != nil {
			log.Error("error acknowledging notifications:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	case *pb.ReqEnvelope_ReqGetPublication:
		pub, err := ch.mg.social.GetPublication(ch.mg.profile, p.ReqGetPublication.PubUuid)
		if err != nil {
			log.Error("error fetching publication:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			safePostFiles(pub.Files)
			resp.Payload = &pb.RespEnvelope_RespPublication{
				RespPublication: &pb.RespPublication{Publication: pub},
			}
		}

	// Issue #82: multiple users on one device - every case below except
	// ReqGetInstanceRole refuses to act unless ch.mg.sup is set (this is
	// the primary instance). See supervisor's own package doc for why a
	// child never even attempts to run one of these itself.

	case *pb.ReqEnvelope_ReqGetInstanceRole:
		resp.Payload = &pb.RespEnvelope_RespInstanceRole{
			RespInstanceRole: &pb.RespInstanceRole{IsPrimary: ch.mg.sup != nil},
		}

	case *pb.ReqEnvelope_ReqListUsers:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		users, err := ch.mg.dao.ListUsers()
		if err != nil {
			log.Error("error listing users:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespUsers{RespUsers: &pb.RespUsers{Users: users, CanAdd: proto.Bool(deviceMemory().ExtraUsersAllowed())}}
		}

	case *pb.ReqEnvelope_ReqCreateUser:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		if !deviceMemory().ExtraUsersAllowed() {
			// Release 160: a 2 GB device runs its owner's library only
			// (memory_tiers.go).
			log.Info("a new user was refused: this device has too little memory for another")
			resp.Error = true
			resp.ErrorCode = cCodeUsersUnavailable
			resp.ErrorMessage = i18n.DevUsersNeedMemory().Render(lang)
			break
		}
		users, passwordSet, err := ch.createUser(p.ReqCreateUser)
		if err != nil {
			log.Error("error creating user:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespUsers{RespUsers: &pb.RespUsers{Users: users, PasswordSet: proto.Bool(passwordSet), CanAdd: proto.Bool(true)}}
		}

	case *pb.ReqEnvelope_ReqDeleteUser:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		if err := ch.deleteUser(p.ReqDeleteUser); err != nil {
			log.Error("error deleting user:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	case *pb.ReqEnvelope_ReqSetUserActive:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		if err := ch.setUserActive(p.ReqSetUserActive); err != nil {
			log.Error("error setting user active flag:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	case *pb.ReqEnvelope_ReqGetUserMetrics:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		metrics, err := ch.getUserMetrics(p.ReqGetUserMetrics.Uuid)
		if err != nil {
			log.Error("error fetching user metrics:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespUserMetrics{RespUserMetrics: metrics}
		}

	case *pb.ReqEnvelope_ReqGetStatus:
		log.Debug("Requested status")
		st, err := status.GetStatus(lang)

		if err != nil {
			log.Error("error trying to retrive status:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			log.Debug("Current status:", st)
			// Issue #183: a pending major or critical update, for the
			// apps' banner (critical) and badges.
			if a := updater.CurrentAlert(); a != nil {
				st.UpdateAlert = &pb.UpdateAlert{Level: a.Level, Version: a.Version, Summary: a.Summary}
			}
			// Localization: the user's language, so every app picks up a
			// change made in another one ("" = Automatic; always set, so
			// an app tells this device from one that predates it). Not on
			// a demo device: each visitor keeps their own, as with an
			// older device.
			if !demoMode {
				st.Language = proto.String(ch.mg.settings.Language())
			}
			st.Demo = demoMode
			if demoMode {
				demoPiStatus(st, time.Now())
			}
			// Settings › Storage: the disks the mirror could take, to be
			// erased at the owner's word - the machine's, so the primary
			// instance's owner only (none in a container: raidwatch).
			if ch.mg.sup != nil && !demoMode {
				st.MirrorCandidates = mirrorCandidatesProto()
			}
			// Release 152: what this instance is working through on its
			// library, in the request's language (files_manager's
			// background.go).
			st.BackgroundTasks = ch.mg.filesManager.BackgroundTasks(lang)

			resp.Payload = &pb.RespEnvelope_RespStatus{
				RespStatus: st,
			}
		}

	case *pb.ReqEnvelope_ReqChangeKey:
		log.Info("Change key")
		oldKey, err := ch.decryptSecret(p.ReqChangeKey.OldKey)
		var newKey string
		if err == nil {
			newKey, err = ch.decryptSecret(p.ReqChangeKey.NewKey)
		}
		if err != nil {
			// Nothing was checked: no attempt.
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
			break
		}
		// The old password is checked as a sign-in checks one (issue
		// #117): the same address's attempts, the same delay - a session
		// someone else got hold of must not guess it at leisure, then
		// change it.
		addr := ch.addr()
		retry, blocked, locked, err := session.Attempts.Attempt(addr, func() error {
			return ses.ChangeKey(oldKey, newKey)
		})
		switch {
		case blocked:
			lockedOutAttempt(addr, retry)
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: tooManyAttemptsAck(int32(retry.Seconds()+0.999), lang)}
		case errors.Is(err, session.ErrPasswordTooShort):
			// An Ack, so every client shows the reason: for a bare error
			// they only say "Unexpected response".
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{Ok: false, Code: "password_too_short", ErrorMsg: devtext.Text(lang, err)},
			}
		case err != nil:
			log.Error("error trying to change secret key:", err)
			time.Sleep(cFailedPasswordDelay) // as a failed sign-in
			if locked > 0 {
				log.Info("too many failed password attempts from", addr, "- locked out for", locked)
				resp.Payload = &pb.RespEnvelope_RespAck{RespAck: tooManyAttemptsAck(int32(locked.Seconds()), lang)}
				break
			}
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		default:
			// Every other device and tab signed in with the old password
			// (or a token from then) is signed out; this one stays.
			closed := ch.mg.passwordChanged(ch)
			log.Info("password changed: every session token dropped,", closed, "other connections signed out")
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok: true,
				},
			}
		}

	case *pb.ReqEnvelope_ReqIssueSessionToken:
		// Issue #101: called right after a password-based Auth, after a
		// ChangeKey (ses itself is unaffected by a password change - it
		// re-wraps the same vault secret, see Session.ChangeKey - but the
		// change ends every token, so the client's must be replaced: the
		// web app asks at once), and after redeeming a token, to keep
		// rotating a fresh one into the client's storage. None for a
		// connection signed in before a password change.
		if p.ReqIssueSessionToken.Screen {
			// The device's own screen's key (session/screenkey.go): no
			// expiry, through restarts. Any other connection, or a device
			// that keeps none, is refused - the web app then keeps a
			// session token.
			if !ch.screen {
				resp.Error = true
				resp.ErrorMessage = i18n.DevAuthTokenFailed().Render(lang)
				break
			}
			key, err := session.IssueScreenKey(ses, ch.sessionGeneration())
			if err != nil {
				if !errors.Is(err, session.ErrNoScreenKeys) {
					log.Error("error issuing the screen's key:", err)
				}
				resp.Error = true
				resp.ErrorMessage = i18n.DevAuthTokenFailed().Render(lang)
				break
			}
			log.Info("the screen on the device keeps itself signed in")
			resp.Payload = &pb.RespEnvelope_RespSessionToken{
				RespSessionToken: &pb.RespSessionToken{SessionToken: &pb.SessionToken{Token: key}},
			}
			break
		}
		token, expiresAt, err := session.IssueToken(ses, ch.sessionGeneration())
		if err != nil {
			log.Error("error issuing session token:", err)
			resp.Error = true
			resp.ErrorMessage = i18n.DevAuthTokenFailed().Render(lang)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespSessionToken{
			RespSessionToken: &pb.RespSessionToken{
				SessionToken: &pb.SessionToken{
					Token:           token,
					ExpiresAtUnixMs: expiresAt.UnixMilli(),
				},
			},
		}

	case *pb.ReqEnvelope_ReqRevokeSessionToken:
		session.RevokeAllTokensFor(ses)
		// Signing out on the device's own screen ends its key too.
		if ch.screen {
			session.RevokeScreenKey()
		}
		resp.Payload = &pb.RespEnvelope_RespAck{
			RespAck: &pb.Ack{
				Ok: true,
			},
		}

	// The device's name on the bridge is its own business, as its secret
	// is (below): it is set up with the bridge account, and the device
	// registers every pool connection with it. SetSettings - which no app
	// has sent since 2026-09-20 - rewrote it unchecked for any signed-in
	// session: a name no account holds made the device leave the bridge
	// 15 minutes later (bridge_leave.go), one another account holds failed
	// every registration for good, and nothing in any app set it back. The
	// name it already has is answered as done.
	case *pb.ReqEnvelope_ReqSetSettings:
		if p.ReqSetSettings.Domain == ch.mg.settings.Domain() {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
			break
		}
		log.Info("a request to change the device's name on the bridge was refused")
		resp.Error = true
		resp.ErrorMessage = i18n.DevDeviceDomainManaged().Render(lang)

	// The bridge shared secret is the device's own business: it is set up
	// with the bridge, and the device rotates it itself
	// (regenerateBridgeSecret). No client sees or sets it any more - Settings
	// used to show it in full and let any signed-in session overwrite it,
	// which could only ever break the device's pairing.
	case *pb.ReqEnvelope_ReqSetBridgeSecret, *pb.ReqEnvelope_ReqRegenerateBridgeSecret:
		resp.Error = true
		resp.ErrorMessage = i18n.DevDeviceBridgeSecretManaged().Render(lang)

	case *pb.ReqEnvelope_ReqSetProfile:
		log.Info("Set profile")
		// Kept within dao.MaxProfilePictureBytes - every friend gets it, again
		// with each post and alert: an app before 2026-09-29 sent the photo
		// as picked, several MB, made small here. One the device can't read
		// is refused, the picture kept as it was.
		image := filesmanager.FitProfilePicture(p.ReqSetProfile.Image, filesmanager.PictureFromOwner)
		if image == nil && len(p.ReqSetProfile.Image) > 0 {
			resp.Error = true
			resp.ErrorMessage = i18n.DevSocialPictureUnusable().Render(lang)
			break
		}
		err := ch.mg.profile.SetProfile(p.ReqSetProfile.Name, image, p.ReqSetProfile.Text)

		if err != nil {
			log.Error("error trying to get serrings:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok: true,
				},
			}
		}

	case *pb.ReqEnvelope_ReqGetSettings:
		log.Info("Get settings")

		limitMB, _ := ch.mg.dao.SocialStorageLimitMB()
		used, _ := ch.mg.dao.FriendPostsBytes()
		resp.Payload = &pb.RespEnvelope_RespSettings{
			RespSettings: &pb.Settings{
				Domain:                 ch.mg.settings.Domain(),
				FaceRecognitionEnabled: ch.mg.settings.FaceRecognitionEnabled(),
				ImageTaggingEnabled:    ch.mg.settings.ImageTaggingEnabled() && deviceMemory().TaggingAllowed(),
				SocialStorageLimitMb:   int32(limitMB),
				SocialStorageUsedBytes: used,
				// Localization: always set ("" = Automatic), except on a
				// demo device (see GetStatus).
				Language: demoLanguage(ch.mg.settings.Language()),
				// Places: always set by a device that has it.
				PlacesEnabled: proto.Bool(ch.mg.filesManager.PlacesEnabled()),
				// On this day: the same.
				MemoriesEnabled: proto.Bool(ch.mg.filesManager.MemoriesEnabled()),
				// Smart search (beta): the same.
				SmartSearchEnabled: proto.Bool(ch.mg.filesManager.SmartSearchEnabled()),
				// Text in photos and Pets (release 180): the same.
				TextInPhotosEnabled: proto.Bool(ch.mg.filesManager.TextInPhotosEnabled()),
				PetsEnabled:         proto.Bool(ch.mg.filesManager.PetsEnabled()),
				// Notes (release 185): a device with them always says so.
				PhotoNotes: proto.Bool(true),
				// And where its model is (release 152: downloaded once
				// Smart search is first turned on).
				SmartSearchModel: ch.mg.filesManager.SmartSearchModel(lang),
				// Release 160: none on a device under 3 GB since release 164
				// (memory_tiers.go), and on a 4 GB one off until chosen,
				// with what it costs said under the switch.
				ImageTaggingAvailable: proto.Bool(deviceMemory().TaggingAllowed()),
				ImageTaggingHeavy:     taggingHeavy(),
			},
		}

	// Localization: the user's language for every app (owner only).
	case *pb.ReqEnvelope_ReqSetLanguage:
		ack, err := ch.setLanguage(p.ReqSetLanguage)
		if err != nil {
			log.Error("error storing the language:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: ack}
		}

	// Issue #153: the space friends' posts may take.
	case *pb.ReqEnvelope_ReqSetSocialStorageLimit:
		mb := p.ReqSetSocialStorageLimit.Mb
		if mb < 100 {
			resp.Error = true
			resp.ErrorMessage = i18n.DevDeviceSocialLimitTooLow().Render(lang)
			break
		}
		if err := ch.mg.dao.SetSocialStorageLimitMB(int(mb)); err != nil {
			log.Error("error setting the social storage limit:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
			break
		}
		log.Info("friends' posts limit set to", mb, "MB")
		go ch.mg.social.EnforceStorageLimit()
		resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}

	// Issue #52: face recognition ("People" search), humans only.
	case *pb.ReqEnvelope_ReqSetFaceRecognitionEnabled:
		log.Info("Set face recognition enabled:", p.ReqSetFaceRecognitionEnabled.Enabled)
		if err := ch.mg.settings.SetFaceRecognitionEnabled(p.ReqSetFaceRecognitionEnabled.Enabled); err != nil {
			log.Error("error trying to update face_recognition_enabled:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{Ok: true},
			}
		}

	// Places: the map in Images, off unless the user turns it on - while it
	// is on the device keeps every photo's position, unencrypted. Turning
	// it off deletes them before this answers; on reads them in the
	// background with this session's key.
	case *pb.ReqEnvelope_ReqSetPlacesEnabled:
		on := p.ReqSetPlacesEnabled.Enabled
		log.Info("Set Places enabled:", on)
		if err := ch.mg.filesManager.SetPlacesEnabled(ses, on); err != nil {
			log.Error("error turning Places on or off:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	// On this day: on unless the user turns it off. On measures what the
	// device holds in the background with this session's key; off deletes
	// nothing.
	case *pb.ReqEnvelope_ReqSetMemoriesEnabled:
		on := p.ReqSetMemoriesEnabled.Enabled
		log.Info("Set On this day enabled:", on)
		if err := ch.mg.filesManager.SetMemoriesEnabled(ses, on); err != nil {
			log.Error("error turning On this day on or off:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	// Smart search (beta): on unless the user turns it off (release 152;
	// off by default in 151). On describes
	// what the device holds in the background with this session's key -
	// after downloading its model when it isn't there (release 152); off
	// deletes every description before the answer.
	case *pb.ReqEnvelope_ReqSetSmartSearchEnabled:
		on := p.ReqSetSmartSearchEnabled.Enabled
		log.Info("Set Smart search enabled:", on)
		err := ch.mg.filesManager.SetSmartSearchEnabled(ses, on)
		if code, message, refused := smartSearchRefusal(lang, err); refused {
			resp.Error = true
			resp.ErrorCode = code
			resp.ErrorMessage = message
		} else if err != nil {
			log.Error("error turning Smart search on or off:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	// Text in photos (release 180): off deletes every text before the
	// answer; on reads the photos in the background, with this session's
	// key, once its models are here.
	case *pb.ReqEnvelope_ReqSetTextInPhotosEnabled:
		on := p.ReqSetTextInPhotosEnabled.Enabled
		log.Info("Set Text in photos enabled:", on)
		if err := ch.mg.filesManager.SetTextInPhotosEnabled(ses, on); err != nil {
			log.Error("error turning Text in photos on or off:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	// Pets (release 180): on looks at the photos in the background; off
	// finds no more and deletes nothing.
	case *pb.ReqEnvelope_ReqSetPetsEnabled:
		on := p.ReqSetPetsEnabled.Enabled
		log.Info("Set Pets enabled:", on)
		if err := ch.mg.filesManager.SetPetsEnabled(ses, on); err != nil {
			log.Error("error turning Pets on or off:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	// Issue #181: the tagging model, like face recognition, can be off.
	case *pb.ReqEnvelope_ReqSetImageTaggingEnabled:
		log.Info("Set image tagging enabled:", p.ReqSetImageTaggingEnabled.Enabled)
		if p.ReqSetImageTaggingEnabled.Enabled && !deviceMemory().TaggingAllowed() {
			log.Info("image tagging refused: a device with this little memory has none")
			resp.Error = true
			resp.ErrorCode = cCodeTaggingUnavailable
			resp.ErrorMessage = i18n.DevDeviceTaggingNeedMemory().Render(lang)
			break
		}
		if err := ch.mg.settings.SetImageTaggingEnabled(p.ReqSetImageTaggingEnabled.Enabled); err != nil {
			log.Error("error trying to update image_tagging_enabled:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	case *pb.ReqEnvelope_ReqListPeople:
		people, err := ch.mg.dao.ListPeople(facerecognition.SamePersonThreshold)
		if err != nil {
			log.Error("error listing people:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			// CoverThumbnail comes back from the DB encrypted at rest (see
			// files_manager.processFaces) - decrypt it here, same as
			// GetThumbnail does for a regular file, before it ever reaches
			// the wire.
			for _, person := range people {
				if len(person.CoverThumbnail) == 0 {
					continue
				}
				plain, err := ses.Decrypt(person.CoverThumbnail)
				if err != nil {
					log.Error("error decrypting a person's cover thumbnail:", err)
					person.CoverThumbnail = nil
					continue
				}
				person.CoverThumbnail = plain
			}
			resp.Payload = &pb.RespEnvelope_RespPeople{
				RespPeople: &pb.People{People: people},
			}
		}

	// Issue #115: image groups (albums).
	case *pb.ReqEnvelope_ReqListImageGroups:
		groups, err := ch.mg.filesManager.ListImageGroups(ses, p.ReqListImageGroups.SmallThumbnails)
		if err != nil {
			log.Error("error listing image groups:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			for _, g := range groups {
				if g.Favourites {
					g.Name = i18n.DevFilesFavourites().Render(lang)
				}
			}
			resp.Payload = &pb.RespEnvelope_RespImageGroups{
				RespImageGroups: &pb.ImageGroups{Groups: groups},
			}
		}

	case *pb.ReqEnvelope_ReqCreateImageGroup:
		name := strings.TrimSpace(p.ReqCreateImageGroup.Name)
		log.Debug("Create image group:", name)
		if name == "" {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesCollectionNeedsName().Render(lang)
			break
		}
		id, err := ch.mg.dao.CreateImageGroup(name)
		if err == nil {
			err = ch.mg.dao.AddPathsToImageGroup(id, p.ReqCreateImageGroup.Paths)
		}
		if err != nil {
			log.Error("error creating image group:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			// Answered with the group as the list would show it, so a
			// client can drop it straight into its own list - read on its
			// own, not by listing (and decrypting a cover for) every group.
			created := &pb.ImageGroup{Id: id, Name: name, FileCount: int32(len(p.ReqCreateImageGroup.Paths))}
			if g, err := ch.mg.filesManager.GetImageGroup(ses, id, p.ReqCreateImageGroup.SmallThumbnails); err == nil {
				created = g
			}
			resp.Payload = &pb.RespEnvelope_RespImageGroup{
				RespImageGroup: &pb.RespImageGroup{Group: created},
			}
		}

	case *pb.ReqEnvelope_ReqAddToImageGroup:
		log.Info("Add to image group:", p.ReqAddToImageGroup.GroupId, len(p.ReqAddToImageGroup.Paths))
		if err := ch.mg.dao.AddPathsToImageGroup(p.ReqAddToImageGroup.GroupId, p.ReqAddToImageGroup.Paths); err != nil {
			log.Error("error adding to image group:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	case *pb.ReqEnvelope_ReqRemoveFromImageGroup:
		log.Info("Remove from image group:", p.ReqRemoveFromImageGroup.GroupId, len(p.ReqRemoveFromImageGroup.Paths))
		if err := ch.mg.dao.RemovePathsFromImageGroup(p.ReqRemoveFromImageGroup.GroupId, p.ReqRemoveFromImageGroup.Paths); err != nil {
			log.Error("error removing from image group:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	case *pb.ReqEnvelope_ReqRenameImageGroup:
		name := strings.TrimSpace(p.ReqRenameImageGroup.Name)
		log.Info("Rename image group:", p.ReqRenameImageGroup.Id)
		if p.ReqRenameImageGroup.Id == dao.FavouritesGroupID {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesFavouritesFixed().Render(lang)
			break
		}
		if name == "" {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesCollectionNeedsName().Render(lang)
			break
		}
		if err := ch.mg.dao.RenameImageGroup(p.ReqRenameImageGroup.Id, name); err != nil {
			log.Error("error renaming image group:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	case *pb.ReqEnvelope_ReqDeleteImageGroup:
		log.Info("Delete image group:", p.ReqDeleteImageGroup.Id)
		if p.ReqDeleteImageGroup.Id == dao.FavouritesGroupID {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesFavouritesFixed().Render(lang)
			break
		}
		if err := ch.mg.dao.DeleteImageGroup(p.ReqDeleteImageGroup.Id); err != nil {
			log.Error("error deleting image group:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	// Favourites: the viewer's heart.
	case *pb.ReqEnvelope_ReqGetFavourites:
		paths, err := ch.mg.filesManager.FavouritePaths(p.ReqGetFavourites.Paths)
		if err != nil {
			log.Error("error reading favourites:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespFavourites{RespFavourites: &pb.Favourites{Paths: paths}}
		}

	// Notes (release 185): a photo's or video's note (photo_notes.go).
	// Both answer the note as kept.
	case *pb.ReqEnvelope_ReqGetPhotoNote:
		note, err := ch.mg.filesManager.PhotoNote(ses, p.ReqGetPhotoNote.Path)
		if err != nil {
			log.Error("error reading a note:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespPhotoNote{RespPhotoNote: &pb.PhotoNote{Note: note}}
		}

	case *pb.ReqEnvelope_ReqSetPhotoNote:
		log.Info("Set a note:", p.ReqSetPhotoNote.Note != "")
		note, err := ch.mg.filesManager.SetPhotoNote(ses, p.ReqSetPhotoNote.Path, p.ReqSetPhotoNote.Note)
		if err != nil {
			log.Error("error writing a note:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespPhotoNote{RespPhotoNote: &pb.PhotoNote{Note: note}}
		}

	case *pb.ReqEnvelope_ReqSetFavourite:
		log.Info("Set favourite:", p.ReqSetFavourite.Favourite, len(p.ReqSetFavourite.Paths))
		if err := ch.mg.filesManager.SetFavourite(p.ReqSetFavourite.Paths, p.ReqSetFavourite.Favourite); err != nil {
			log.Error("error setting a favourite:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	// Rating (release 163): a collection's Rating on or off, and one
	// photo's stars and comment in it (rating.go).
	case *pb.ReqEnvelope_ReqSetImageGroupRating:
		log.Info("Set a collection's Rating:", p.ReqSetImageGroupRating.On)
		if err := ch.mg.filesManager.SetImageGroupRating(p.ReqSetImageGroupRating.Id, p.ReqSetImageGroupRating.On); err != nil {
			if !ratingRefused(err) {
				log.Error("error setting a collection's Rating:", err)
			}
			refuseRating(resp, lang, err, true)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	case *pb.ReqEnvelope_ReqSetPhotoRating:
		req := p.ReqSetPhotoRating
		log.Info("Rate a photo:", req.Stars, "stars")
		rating, err := ch.mg.filesManager.SetPhotoRating(ses, req.GroupId, req.Path, req.Stars, req.Comment)
		if err != nil {
			if ratingRefused(err) {
				log.Debug("a rating refused:", ratingCode(err))
			} else {
				log.Error("error rating a photo:", err)
			}
			refuseRating(resp, lang, err, false)
		} else {
			resp.Payload = &pb.RespEnvelope_RespPhotoRating{RespPhotoRating: rating}
		}

	case *pb.ReqEnvelope_ReqRenamePerson:
		log.Info("Rename person:", p.ReqRenamePerson.Id)
		if err := ch.mg.dao.RenamePerson(p.ReqRenamePerson.Id, p.ReqRenamePerson.Name); err != nil {
			log.Error("error renaming person:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{Ok: true},
			}
		}

	case *pb.ReqEnvelope_ReqDeletePerson:
		log.Info("Delete person:", p.ReqDeletePerson.Id)
		err := ch.mg.dao.DeletePerson(p.ReqDeletePerson.Id)
		// Issue #173: drop face matching's cached references to this
		// person's (now deleted) faces.
		ch.mg.filesManager.InvalidateFaceRefs()
		if err != nil {
			log.Error("error deleting person:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{Ok: true},
			}
		}

	case *pb.ReqEnvelope_ReqMergePeople:
		log.Info("Merge people:", p.ReqMergePeople.SourceIds, "into", p.ReqMergePeople.TargetId)
		err := ch.mg.dao.MergePeople(p.ReqMergePeople.TargetId, p.ReqMergePeople.SourceIds)
		// Issue #173: face matching's cached references still file the
		// merged faces under the source people - rebuild them.
		ch.mg.filesManager.InvalidateFaceRefs()
		if err != nil {
			log.Error("error merging people:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{Ok: true},
			}
		}

	case *pb.ReqEnvelope_ReqRemoveFromPerson:
		// People's "Not this person" and "Someone else…": the faces of a
		// person in the photos named leave them - to no one, or to the
		// person picked. The photos are never touched.
		req := p.ReqRemoveFromPerson
		if req.ToPersonId == "" {
			log.Info("Not this person:", req.PersonId, len(req.Hashes), "photo(s)")
		} else {
			log.Info("Move to another person:", req.PersonId, "to", req.ToPersonId, len(req.Hashes), "photo(s)")
		}
		if refusal := removeFromPersonRefusal(req); refusal != nil {
			resp.Error = true
			resp.ErrorMessage = refusal.Render(lang)
			break
		}
		if err := ch.mg.filesManager.RemoveFromPerson(ses, req.PersonId, req.Hashes, req.ToPersonId); err != nil {
			resp.Error = true
			if errors.Is(err, dao.ErrNoSuchPerson) {
				// Deleted or merged meanwhile (another app): nothing moved.
				log.Info("the person picked is gone:", req.ToPersonId)
				resp.ErrorMessage = i18n.DevFilesPersonGone().Render(lang)
			} else {
				log.Error("error removing photos from a person:", err)
				resp.ErrorMessage = errText(lang, err)
			}
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		}

	// The viewer's Info: Add, a person put in a photo or video by hand.
	case *pb.ReqEnvelope_ReqAddToPerson:
		req := p.ReqAddToPerson
		log.Info("Add a person by hand:", req.PersonId, len(req.Hashes), "photo(s) or video(s)")
		if refusal := addToPersonRefusal(req, ch.peopleOn()); refusal != nil {
			resp.Error = true
			resp.ErrorMessage = refusal.Render(lang)
			break
		}
		err := ch.mg.filesManager.AddToPerson(req.PersonId, req.Hashes)
		switch {
		case err == nil:
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		case errors.Is(err, dao.ErrNoSuchPerson):
			// Deleted or merged meanwhile (another app): no one added.
			log.Info("the person to add is gone:", req.PersonId)
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesPersonGone().Render(lang)
		case errors.Is(err, filesmanager.ErrPersonAddGone):
			log.Info("none of the photos or videos to add a person to is here")
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesPersonAddGone().Render(lang)
		default:
			log.Error("error adding a person by hand:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		}

	// The viewer's Info: the faces found in one photo, and who each is.
	case *pb.ReqEnvelope_ReqGetPhotoFaces:
		faces, err := ch.mg.filesManager.PhotoFaces(ses, p.ReqGetPhotoFaces.Path, ch.peopleOn())
		if err != nil {
			log.Error("error listing a photo's faces:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespPhotoFaces{RespPhotoFaces: faces}
		}

	// People: the face chosen for a person.
	case *pb.ReqEnvelope_ReqSetPersonCover:
		req := p.ReqSetPersonCover
		log.Info("Set a person's face:", req.PersonId)
		if req.PersonId == "" {
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesPersonMissing().Render(lang)
			break
		}
		var err error
		switch c := req.Cover.(type) {
		case *pb.SetPersonCover_Hash:
			err = ch.mg.filesManager.SetPersonCoverFace(req.PersonId, c.Hash)
		case *pb.SetPersonCover_Image:
			err = ch.mg.filesManager.SetPersonCoverImage(ses, req.PersonId, c.Image)
		default:
			err = ch.mg.filesManager.ResetPersonCover(ses, req.PersonId)
		}
		switch {
		case err == nil:
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
		case errors.Is(err, dao.ErrNoSuchPerson):
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesPersonGone().Render(lang)
		case errors.Is(err, filesmanager.ErrPersonCoverNoFace):
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesPersonCoverNoFace().Render(lang)
		case errors.Is(err, filesmanager.ErrPersonCoverImage):
			resp.Error = true
			resp.ErrorMessage = i18n.DevFilesPersonCoverImage().Render(lang)
		default:
			log.Error("error setting a person's face:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		}

	case *pb.ReqEnvelope_ReqStartReprocess:
		log.Info("Start reprocess")
		if err := ch.mg.filesManager.Reprocess(ses, p.ReqStartReprocess.ForceRestart); err != nil {
			log.Error("error starting reprocess:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{Ok: true},
			}
		}

	case *pb.ReqEnvelope_ReqGetReprocessStatus:
		status, total, processed, err := ch.mg.filesManager.ReprocessStatus()
		if err != nil {
			log.Error("error reading reprocess status:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespReprocessStatus{
				RespReprocessStatus: &pb.ReprocessStatus{
					Status:    status,
					Total:     total,
					Processed: processed,
				},
			}
		}

	case *pb.ReqEnvelope_ReqStopReprocess:
		log.Info("Stop reprocess")
		ch.mg.filesManager.CancelReprocess()
		resp.Payload = &pb.RespEnvelope_RespAck{
			RespAck: &pb.Ack{Ok: true},
		}

	case *pb.ReqEnvelope_ReqListStorageDevices:
		// Issue #85: primary-only, like the setup RPCs it feeds - a
		// child instance has no business enumerating the machine's
		// hardware, and its wizard never asks.
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		// Issue #38/#39: read-only disk enumeration, safe to run directly —
		// see storage.ListDevices's doc comment for why the actual
		// (destructive) setup step isn't wired up here yet.
		devices, err := storage.ListDevices()
		if err != nil {
			log.Error("error listing storage devices:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
			break
		}

		pbDevices := make([]*pb.StorageDevice, len(devices))
		for i, d := range devices {
			pbDevices[i] = &pb.StorageDevice{
				Path:      d.Path,
				SizeBytes: d.SizeBytes,
				Model:     d.Model,
			}
		}
		resp.Payload = &pb.RespEnvelope_RespStorageDevices{
			RespStorageDevices: &pb.StorageDevices{
				Devices: pbDevices,
			},
		}

	case *pb.ReqEnvelope_ReqGetTailscaleStatus:
		// Issue #80: machine-level like the update and storage RPCs
		// around it - Funnel publishes this whole machine, which is not
		// an additional user's (issue #82) to turn on. It is also the
		// reason Funnel mode is single-user: one machine, one public
		// name, no subdomains to hand out.
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespTailscaleStatus{
			RespTailscaleStatus: tailscaleStatusResponse(tailscalefunnel.Status(), ""),
		}

	case *pb.ReqEnvelope_ReqSetupTailscale:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		var state tailscalefunnel.State
		var err error
		if p.ReqSetupTailscale.Enable {
			var authKey string
			if authKey, err = ch.sealedOr(p.ReqSetupTailscale.AuthKeySealed, p.ReqSetupTailscale.AuthKey); err != nil {
				resp.Error = true
				resp.ErrorMessage = devtext.Text(lang, err)
				break
			}
			state, err = tailscalefunnel.Enable(authKey)
		} else {
			state, err = tailscalefunnel.Disable()
		}
		errMessage := ""
		if err != nil {
			log.Error("error configuring tailscale funnel:", err)
			errMessage = devtext.Text(lang, err)
		}
		resp.Payload = &pb.RespEnvelope_RespTailscaleStatus{
			RespTailscaleStatus: tailscaleStatusResponse(state, errMessage),
		}

	// Issue #145: switching the bridge on after a setup without it.
	// Machine-level, like the Tailscale switch: the primary instance only.
	case *pb.ReqEnvelope_ReqGetBridgeAccess:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		access := ch.mg.bridgeAccess(true, lang)
		if demoMode {
			// The server's own address, nobody's to see on a demo device.
			access.LocalAddress = ""
		}
		resp.Payload = &pb.RespEnvelope_RespBridgeAccess{RespBridgeAccess: access}

	case *pb.ReqEnvelope_ReqBridgeSignIn:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		in := p.ReqBridgeSignIn
		var token, email string
		var err error
		if code := strings.TrimSpace(in.SetupCode); code != "" {
			token = code
			email, err = bridgeaccess.CodeOwner(code)
		} else {
			var password string
			if password, err = ch.sealedOr(in.PasswordSealed, in.Password); err == nil {
				token, email, err = bridgeaccess.SignIn(strings.TrimSpace(in.Email), password)
			}
		}
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = devtext.Text(lang, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespBridgeSignedIn{
			RespBridgeSignedIn: &pb.RespBridgeSignedIn{SetupToken: token, Email: email},
		}

	// Settings > Logs: read live (held open until new lines arrive),
	// copied, or sent to the project. The owner's, on the main instance.
	case *pb.ReqEnvelope_ReqGetLogs:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		r := p.ReqGetLogs
		l, err := readLog(r.Source, r.Offset, int(r.MaxBytes), time.Duration(r.WaitSeconds)*time.Second)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespLogs{RespLogs: l}

	case *pb.ReqEnvelope_ReqSendLogs:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		if err := ch.mg.sendLogsToBridge(p.ReqSendLogs.Note); err != nil {
			log.Error("could not send the logs:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
			break
		}
		log.Info("logs sent to the project for support")
		resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}

	// Issue #190: where the apps reach this device at home, over TLS
	// pinned to its own certificate. Owner sessions only, as everything in
	// this switch: the addresses are the owner's home network.
	case *pb.ReqEnvelope_ReqGetLocalEndpoint:
		local, err := ch.mg.localEndpoint()
		if err != nil {
			resp.Error = true
			// Not known yet at startup says nothing about the endpoint:
			// no code, so the apps keep the one they hold.
			if !errors.Is(err, errLocalNotYet) {
				resp.ErrorCode = cCodeLocalUnavailable
			}
			resp.ErrorMessage = errText(lang, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespLocalEndpoint{RespLocalEndpoint: local}

	// Issue #182: the owner takes the device off the bridge.
	case *pb.ReqEnvelope_ReqDisableBridge:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		if !bridgeaccess.Enabled() {
			resp.Error = true
			resp.ErrorMessage = i18n.DevDeviceNotOnBridge().Render(lang)
			break
		}
		releaseErr, err := ch.mg.leaveBridge()
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
			break
		}
		out := &pb.RespBridgeAccess{Bridge: bridgeaccess.Bridge(), Pending: true, LeftReason: bridgeaccess.LeftByOwner, LocalAddress: localAddress()}
		if releaseErr != nil {
			out.Error = i18n.DevDeviceReleaseFailed().Render(lang)
		}
		resp.Payload = &pb.RespEnvelope_RespBridgeAccess{RespBridgeAccess: out}

	case *pb.ReqEnvelope_ReqEnableBridge:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		if bridgeaccess.Enabled() {
			resp.Error = true
			resp.ErrorMessage = i18n.DevDeviceAlreadyOnBridge().Render(lang)
			break
		}
		// Checked before the name is reserved, so a device that can't
		// finish the switch doesn't take a name it won't use.
		if err := bridgeaccess.CanSwitchOn(); err != nil {
			resp.Error = true
			resp.ErrorMessage = devtext.Text(lang, err)
			break
		}
		id, err := bridgeaccess.Claim(p.ReqEnableBridge.Name, p.ReqEnableBridge.SetupToken)
		if err != nil {
			resp.Error = true
			resp.ErrorMessage = devtext.Text(lang, err)
			break
		}
		if err := ch.mg.dao.SetBridgeIdentity(id.DeviceUuid, id.Domain, id.Secret); err != nil {
			log.Error("error storing the bridge identity:", err)
			resp.Error = true
			resp.ErrorMessage = i18n.DevDeviceIdentityStoreFailed().Render(lang)
			break
		}
		ch.mg.settings.SetIdentity(id.DeviceUuid, id.Domain, id.Secret)
		if err := bridgeaccess.RequestSwitchOn(); err != nil {
			resp.Error = true
			resp.ErrorMessage = devtext.Text(lang, err)
			break
		}
		log.Info("bridge access requested as", id.Domain)
		resp.Payload = &pb.RespEnvelope_RespBridgeAccess{RespBridgeAccess: ch.mg.bridgeAccess(false, lang)}

	case *pb.ReqEnvelope_ReqCheckUpdate:
		// Issue #94: machine-level, so primary-only for the same reason
		// ReqSetupStorage below is - an additional user (issue #82) is a
		// separate process sharing this one machine, and the binary and
		// schema it runs on are not that user's to replace.
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespUpdateInfo{RespUpdateInfo: buildUpdateInfo(lang)}

	case *pb.ReqEnvelope_ReqApplyUpdate:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		// Not while the Wi-Fi is being changed from Settings: the update's
		// downloads would fail mid-switch, and it restarts the service at
		// its end. Checked and started under the lock JoinWifi checks for
		// an update in, so neither slips past the other. (The runner
		// refuses a change while an update runs, too.)
		ran, err := wifiUnlessChanging(updater.Apply)
		if !ran {
			resp.Error = true
			resp.ErrorCode = "wifi_changing"
			resp.ErrorMessage = i18n.DevUpdateWifiChanging().Render(lang)
			break
		}
		if err != nil {
			log.Error("error starting the device update:", err)
			resp.Error = true
			resp.ErrorMessage = devtext.Text(lang, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}

	// Automatic updates' switch: the device's, so the owner of the main
	// instance only, and only where it can update itself.
	case *pb.ReqEnvelope_ReqSetAutoUpdate:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		if inContainerHere() {
			resp.Error = true
			resp.ErrorCode = "not_in_container"
			resp.ErrorMessage = i18n.DevUpdateContainerPull().Render(lang)
			break
		}
		if err := updater.SetAuto(p.ReqSetAutoUpdate.Enabled); err != nil {
			log.Error("error turning automatic updates on or off:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}

	// Settings > Restart device: the whole machine, so the owner of the
	// main instance only - a supervised per-user instance (issue #82)
	// shares the machine with the owner and its other users - and not
	// while an update or a Wi-Fi change runs (restart.go).
	case *pb.ReqEnvelope_ReqRestartDevice:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		restartDevice(resp, lang)

	// Settings > Shut down device (issue #202): the whole machine too, so
	// the owner of the main instance only (shutdown.go).
	case *pb.ReqEnvelope_ReqShutDownDevice:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		shutDown(resp, lang)

	// Settings › Storage: erase a disk that isn't blank and add it to the
	// mirror. The machine's disks, so the owner of the main instance only,
	// as ReqSetupStorage below.
	case *pb.ReqEnvelope_ReqUseMirrorDisk:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		useMirrorDisk(p.ReqUseMirrorDisk, resp, lang)

	case *pb.ReqEnvelope_ReqSetupStorage:
		// Issue #85: machine-level, so primary-only. An additional user
		// (issue #82) is a separate process sharing this one physical
		// machine - its disks, its network - none of which is that user's
		// to touch. The wizard that calls these is hidden on a child
		// instance now, but hiding UI is not a control: these are
		// authenticated RPCs any signed-in sub-user could send directly.
		// ReqSetupStorage wipes and reformats the selected disks, and
		// ReqJoinWifi (SetWifi before release 140) changes the machine's
		// network - so unguarded, they let any account the owner handed
		// out destroy the owner's storage or take the device off the
		// network.
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		// DESTRUCTIVE on anything selected (wipes/formats those disks) once
		// applied — but this service can't do that itself (see storage
		// package doc comment on why it's unprivileged), so this just hands
		// the request off to scripts/raid_watch.py's root-owned service,
		// which picks it up and does the actual work in the background.
		log.Debug("Setup storage:", p.ReqSetupStorage.DevicePaths)
		err := storage.RequestSetup(p.ReqSetupStorage.DevicePaths)
		if err != nil {
			log.Error("error requesting storage setup:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{
				RespAck: &pb.Ack{
					Ok: true,
				},
			}
		}

	case *pb.ReqEnvelope_ReqListWifiNetworks:
		// Issue #85: primary-only - a child instance has no business
		// enumerating the machine's hardware. Settings > Wi-Fi's picker.
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		// A read-only scan, in this process - see the network package.
		networks, err := network.ListNetworks(context.Background())
		if err != nil {
			log.Error("error listing wifi networks:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
			break
		}
		resp.Payload = &pb.RespEnvelope_RespWifiNetworks{RespWifiNetworks: wifiNetworksProto(networks)}

	// Settings > Wi-Fi (release 140). The Wi-Fi is the machine's, so the
	// owner of the main instance only: a child instance's GetWifiStatus
	// answers managed=false (the apps hide the section), its JoinWifi is
	// refused.
	case *pb.ReqEnvelope_ReqGetWifiStatus:
		if ch.mg.sup == nil {
			resp.Payload = &pb.RespEnvelope_RespWifiStatus{RespWifiStatus: &pb.WifiStatus{}}
			break
		}
		resp.Payload = &pb.RespEnvelope_RespWifiStatus{RespWifiStatus: wifiStatus(lang)}

	case *pb.ReqEnvelope_ReqJoinWifi:
		if ch.mg.sup == nil {
			resp.Error = true
			resp.ErrorMessage = notAvailableHere(lang)
			break
		}
		ch.joinWifi(p.ReqJoinWifi, resp, lang)

	case *pb.ReqEnvelope_ReqSetWifi:
		// Retired in release 140 (JoinWifi replaces it): it carried the
		// Wi-Fi password in the clear. Answered as a request this build
		// doesn't know - but here, not in default, which logs the
		// request, password and all.
		resp.Error = true
		resp.ErrorCode = "unknown_payload"
		resp.ErrorMessage = i18n.DevErrUnknownRequest().Render(lang)

	case *pb.ReqEnvelope_ReqGetVapidPublicKey:
		resp.Payload = &pb.RespEnvelope_RespVapidPublicKey{
			RespVapidPublicKey: &pb.VapidPublicKey{
				Key: ch.mg.push.VapidPublicKey(),
			},
		}

	case *pb.ReqEnvelope_ReqRegisterWebPush:
		log.Info("Register web push subscription")
		err := ch.mg.dao.SaveWebPushSubscription(
			p.ReqRegisterWebPush.Endpoint,
			p.ReqRegisterWebPush.P256Dh,
			p.ReqRegisterWebPush.Auth,
		)
		if err != nil {
			log.Error("error registering web push subscription:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
			ch.noteUILanguage(lang)
			// Issue #62: the bridge needs its own copy of this to be able
			// to alert the owner if this device ever goes unreachable -
			// see syncPushRegistrationsToBridge's own doc comment.
			ch.mg.requestPushSync()
		}

	// Issue #131: Log Out / Sign Out forget the device, so the device (and
	// the bridge, through the sync) forgets the client.
	case *pb.ReqEnvelope_ReqUnregisterApnsToken:
		log.Info("Unregister APNs token")
		if err := ch.mg.dao.DeleteApnsToken(p.ReqUnregisterApnsToken.Token); err != nil {
			log.Error("error unregistering APNs token:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
			ch.mg.requestPushSync()
		}

	case *pb.ReqEnvelope_ReqUnregisterWebPush:
		log.Info("Unregister web push subscription")
		if err := ch.mg.dao.DeleteWebPushSubscription(p.ReqUnregisterWebPush.Endpoint); err != nil {
			log.Error("error unregistering web push subscription:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
			ch.mg.requestPushSync()
		}

	// Issue #125: the Android app's FCM token, handled like the APNs one.
	case *pb.ReqEnvelope_ReqRegisterFcmToken:
		log.Info("Register FCM token")
		if err := ch.mg.dao.SaveFcmToken(p.ReqRegisterFcmToken.Token); err != nil {
			log.Error("error registering FCM token:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
			ch.noteUILanguage(lang)
			ch.mg.requestPushSync()
		}

	case *pb.ReqEnvelope_ReqUnregisterFcmToken:
		log.Info("Unregister FCM token")
		if err := ch.mg.dao.DeleteFcmToken(p.ReqUnregisterFcmToken.Token); err != nil {
			log.Error("error unregistering FCM token:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
			ch.mg.requestPushSync()
		}

	case *pb.ReqEnvelope_ReqRegisterApnsToken:
		log.Info("Register APNs token")
		err := ch.mg.dao.SaveApnsToken(p.ReqRegisterApnsToken.Token)
		if err != nil {
			log.Error("error registering APNs token:", err)
			resp.Error = true
			resp.ErrorMessage = errText(lang, err)
		} else {
			resp.Payload = &pb.RespEnvelope_RespAck{RespAck: &pb.Ack{Ok: true}}
			ch.noteUILanguage(lang)
			ch.mg.requestPushSync()
		}

	default:
		// A request this build has no case for is, in practice, an app
		// newer than the device: the proto field is unknown here, so the
		// oneof decodes as nothing. Say so in words the owner can act on -
		// the fix is the Update button - rather than a bare "unknown
		// payload" that reads like a bug.
		log.Error("unknown payload (the client is probably newer than this device):", p)
		resp.Error = true
		resp.ErrorCode = "unknown_payload"
		resp.ErrorMessage = i18n.DevErrUnknownRequest().Render(lang)
	}

	return
}

// usernameRe matches scripts/install.sh's own subdomain validation
// (^[a-z0-9-]+$) - a new user's username doubles as its bridge subdomain
// prefix (see createUser), so it has to satisfy the same constraint.
var usernameRe = regexp.MustCompile(`^[a-z0-9-]+$`)

// cMaxUsername is the longest username: a DNS label (the user's address
// on the bridge starts with it) and within users.username's 64.
const cMaxUsername = 63

// createUsers serialises createUser: two Settings tabs adding the same
// name (or taking the next free port) at once both passed the checks, and
// the second failed on the users row, leaving what it had provisioned.
var createUsers sync.Mutex

// What createUser provisions with, and where; vars for tests.
var (
	provisionUserDatabase = dao.ProvisionUserDatabase
	dropUserDatabase      = dao.DropUserDatabase
	userStorageRoot       = "/mnt/storage"
)

// createUser (issue #82) orchestrates provisioning a brand new user end
// to end: validate, generate identity, create its database (dao.
// ProvisionUserDatabase also seeds its settings row), create its storage
// directory, record the row, and spawn it immediately (ch.mg.sup.SpawnNow)
// so the admin sees it come up live rather than waiting for the next
// restart. Returns the full updated user list on success, mirroring how
// most "created a resource" RPCs in this file reply with the resource
// itself rather than a bare Ack, and whether the account's first password
// was set (req.Password, see setFirstPassword).
func (ch *connHandler) createUser(req *pb.ReqCreateUser) (users []*pb.User, passwordSet bool, err error) {
	username := req.Username
	if !usernameRe.MatchString(username) {
		return nil, false, devtext.New(i18n.DevUsersBadUsername())
	}
	if len(username) > cMaxUsername {
		return nil, false, devtext.New(i18n.DevUsersUsernameTooLong(cMaxUsername))
	}
	// An account on the bridge with no password would be anyone's who
	// signs in first through it, at <username>.<bridge> - a name anyone can
	// guess, and watch for on the bridge's public name check: whoever got
	// there before its person would choose the password and have an
	// account on the owner's device. Every app has sent a first password
	// since 2026-10-23; an older one is told, in the device's words, to
	// update. A user for the home network only may still come without one.
	if req.RequestBridgeAccess && len(req.Password) == 0 {
		return nil, false, devtext.New(i18n.DevUsersPasswordNeeded())
	}
	// Checked before anything is provisioned, so a password the device
	// can't read or won't take leaves nothing to clean up.
	var password string
	if len(req.Password) > 0 {
		if password, err = ch.decryptSecret(req.Password); err != nil {
			return nil, false, err
		}
		if len(password) < session.MinPasswordLen {
			return nil, false, session.ErrPasswordTooShort
		}
	}
	createUsers.Lock()
	defer createUsers.Unlock()
	if taken, err := ch.mg.dao.IsUsernameTaken(username); err != nil {
		return nil, false, err
	} else if taken {
		return nil, false, devtext.New(i18n.DevUsersUsernameTaken())
	}

	port := int(req.Port)
	if container.Enabled() {
		// The server's own ports (host networking): checked against it,
		// and counted from the container's HTTP port.
		if port, err = ch.containerUserPort(port); err != nil {
			return nil, false, err
		}
	} else if port == 0 {
		var err error
		if port, err = ch.mg.dao.NextFreePort(8081); err != nil {
			return nil, false, err
		}
	} else if inUse, err := ch.mg.dao.IsPortInUse(port); err != nil {
		return nil, false, err
	} else if inUse {
		return nil, false, devtext.New(i18n.DevUsersPortInUse(strconv.Itoa(port)))
	}

	id := uuid.New().String()
	dbName := "otc_" + strings.ReplaceAll(id, "-", "")
	dbPass, err := supervisor.GenerateSecret(24)
	if err != nil {
		return nil, false, err
	}
	bridgeSecret, err := supervisor.GenerateSecret(24)
	if err != nil {
		return nil, false, err
	}
	supervisorToken, err := supervisor.GenerateSecret(24)
	if err != nil {
		return nil, false, err
	}
	storagePath := userStorageRoot + "/user_" + id
	bridgeAddr := ""
	if cfg.HasSection("otc") {
		bridgeAddr = cfg.GetStr("otc", "bridge-addr")
	}
	subdomain := username + "." + bridgeAddr

	// Issue #103: the address is registered on the bridge, under this
	// device's account (issue #124), *before* provisioning a database, a
	// storage directory and a process for it. Since #124 the bridge turns
	// away an address no account holds, so a user created without this
	// was silently unreachable; and a name someone else holds can never be
	// this user's, so refusing up front leaves nothing to clean up.
	created := false
	if req.RequestBridgeAccess {
		if err := registerUserDomain(ch.mg.dao, subdomain, id, bridgeSecret); err != nil {
			return nil, false, err
		}
		// Anything that fails before the user's row is stored gives the
		// address back, so the account doesn't keep it for a user that
		// never came to be.
		defer func() {
			if err != nil && !created {
				if relErr := releaseUserDomain(subdomain, id, bridgeSecret); relErr != nil {
					log.Error("could not give", subdomain, "back to the bridge after creating the user failed:", relErr)
				}
			}
		}()
	}

	// Anything that fails from here on, before the user's row is stored,
	// takes back what was made for it - its database and MySQL user (even
	// half made: dropped if they exist), its storage folder - which nothing
	// would otherwise ever remove: no row names them. The name is new
	// (a fresh uuid), so nothing else can be at either.
	defer func() {
		if err == nil || created {
			return
		}
		if dropErr := dropUserDatabase(dbName, dbName); dropErr != nil {
			log.Error("could not remove", username, "'s database after creating the user failed:", dropErr)
		}
		if rmErr := os.RemoveAll(storagePath); rmErr != nil {
			log.Error("could not remove", username, "'s storage folder after creating the user failed:", rmErr)
		}
	}()
	if err := provisionUserDatabase(dbName, dbName, dbPass, id, subdomain, bridgeSecret); err != nil {
		return nil, false, err
	}
	if password != "" {
		if err := setFirstPassword(dbName, dbPass, id, password); err != nil {
			return nil, false, err
		}
	}
	if err := os.MkdirAll(storagePath+"/unencrypted", 0750); err != nil {
		return nil, false, devtext.Wrap(i18n.DevUsersStorageDirFailed(err.Error()), err)
	}

	u := dao.User{
		Uuid: id, Username: username, Port: port,
		DbName: dbName, DbPass: dbPass,
		StoragePath: storagePath, Subdomain: subdomain,
		BridgeSecret: bridgeSecret, SupervisorToken: supervisorToken,
		Active: true,
		// Issue #103: persisted, because it decides whether this user's
		// own config gets a bridge-addr on every respawn - not just once
		// at creation (see supervisor.renderUserConfig).
		BridgeAccess: req.RequestBridgeAccess,
	}
	if err := ch.mg.dao.CreateUser(u); err != nil {
		return nil, false, err
	}
	created = true

	internal, err := ch.mg.dao.GetUserInternal(id)
	if err != nil {
		log.Error("created user", username, "but could not immediately spawn it:", err)
	} else {
		ch.mg.sup.SpawnNow(internal)
	}

	users, err = ch.mg.dao.ListUsers()
	return users, password != "", err
}

// setFirstPassword creates a new account's vault with the first password
// the owner gave it - what the account's first sign-in does otherwise
// (session.New) - before its instance starts, so nobody can sign in first
// and claim the account. Its person changes it later with ChangeKey.
func setFirstPassword(dbName, dbPass, id, password string) error {
	d, err := dao.OpenUserDatabase(dbName, dbName, dbPass)
	if err != nil {
		return err
	}
	defer d.Stop()
	return newVault(d, id, password)
}

// newVault is setFirstPassword's step on an open database.
func newVault(d *dao.Dao, id, password string) error {
	_, err := session.New(id, password, true, d)
	return err
}

// deleteUser (issue #82) requires confirm_username to match the target
// user's actual username server-side too - never trusts the client-side
// confirmation UI alone, since this deletes a whole database and storage
// directory with no way back. Stops the process FIRST and waits for it to
// actually exit (ch.mg.sup.Stop blocks) before touching its database or
// files, so nothing is still holding either open mid-delete.
func (ch *connHandler) deleteUser(req *pb.ReqDeleteUser) error {
	u, err := ch.mg.dao.GetUserInternal(req.Uuid)
	if err != nil {
		return err
	}
	if req.ConfirmUsername != u.Username {
		return devtext.New(i18n.DevUsersConfirmMismatch())
	}

	if err := ch.mg.sup.Stop(u.Uuid); err != nil {
		return devtext.Wrap(i18n.DevUsersStopFailed(u.Username, err.Error()), err)
	}
	if err := dao.DropUserDatabase(u.DbName, u.DbName); err != nil {
		return err
	}
	if err := os.RemoveAll(u.StoragePath); err != nil {
		log.Error("could not remove storage directory for", u.Username, ":", err)
	}
	if err := os.RemoveAll(supervisor.UserHome(u.Uuid)); err != nil {
		log.Error("could not remove config directory for", u.Username, ":", err)
	}
	// Its address goes back to the bridge, freeing the account's place
	// (best effort: the account page can release it too).
	if u.BridgeAccess && bridgeConfigured() {
		if err := releaseUserDomain(u.Subdomain, u.Uuid, u.BridgeSecret); err != nil {
			log.Error("could not give", u.Subdomain, "back to the bridge:", err)
		}
	}
	return ch.mg.dao.DeleteUserRow(u.Uuid)
}

// setUserActive (issue #90) is deleteUser's reversible sibling - disabling
// stops that user's process right away (same supervisor.Stop as delete
// uses), rather than just flipping a flag the supervisor would only ever
// notice next time that process happened to restart on its own. Enabling
// spawns a fresh process for it immediately.
func (ch *connHandler) setUserActive(req *pb.ReqSetUserActive) error {
	if req.Active {
		if err := ch.mg.dao.ReactivateUser(req.Uuid); err != nil {
			return err
		}
		u, err := ch.mg.dao.GetUserInternal(req.Uuid)
		if err != nil {
			return err
		}
		ch.mg.sup.SpawnNow(u)
		notifyBridgeDisabled(u, false)
		return nil
	}

	u, err := ch.mg.dao.GetUserInternal(req.Uuid)
	if err != nil {
		return err
	}
	if err := ch.mg.sup.Stop(u.Uuid); err != nil {
		return devtext.Wrap(i18n.DevUsersStopFailed(u.Username, err.Error()), err)
	}
	if err := ch.mg.dao.DeactivateUser(req.Uuid); err != nil {
		return err
	}
	notifyBridgeDisabled(u, true)
	return nil
}

// notifyBridgeDisabled (issue #93) tells the bridge whether u's own domain
// should be treated as disabled - a one-off dial using u's own identity
// (owner_uuid/domain/secret - what u's own process would use to register
// with the bridge itself), not this primary's, same shape as
// regenerateBridgeSecret/syncPushRegistrationsToBridge above. Best-effort:
// logged, never returned to the Settings caller - the enable/disable
// itself already fully succeeded locally (the process really is stopped/
// started) by the time this runs, and failing the whole request over a
// bridge notification alone would be worse than a stale bridge-side flag,
// which self-corrects the next time this is called either way.
func notifyBridgeDisabled(u *dao.UserInternal, disabled bool) {
	addr := url.URL{Scheme: "wss", Host: cfg.GetStr("otc", "bridge-addr"), Path: "/ws"}
	h := http.Header{}
	h.Set("Sec-WebSocket-Protocol", "protobuf")
	c, err := wsframe.Dial(addr.String(), h)
	if err != nil {
		log.Error("error dialing bridge to update disabled state for", u.Subdomain, ":", err)
		return
	}
	defer c.Close()

	msg := &pb.ReqEnvelope{
		Id: 1,
		Payload: &pb.ReqEnvelope_ReqSetDeviceDisabled{
			ReqSetDeviceDisabled: &pb.ReqSetDeviceDisabled{
				OwnerUuid: u.Uuid,
				Domain:    u.Subdomain,
				Secret:    u.BridgeSecret,
				Disabled:  disabled,
			},
		},
	}
	b, err := proto.Marshal(msg)
	if err != nil {
		log.Error("error marshaling disabled-state update:", err)
		return
	}
	if err := c.WriteMessage(gorilla.BinaryMessage, b); err != nil {
		log.Error("error writing disabled-state update to bridge:", err)
		return
	}

	_, data, err := c.ReadMessage()
	if err != nil {
		log.Error("error reading disabled-state update response:", err)
		return
	}
	var resp pb.RespEnvelope
	if err := proto.Unmarshal(data, &resp); err != nil {
		log.Error("bad proto from bridge for disabled-state update:", err)
		return
	}
	if resp.Error {
		log.Error("bridge rejected disabled-state update for", u.Subdomain, ":", resp.ErrorMessage)
	}
}

// getUserMetrics (issue #82) combines a direct DB read (storage - each
// user's own files_manager already tracks file sizes, no filesystem walk
// needed) with a local-only HTTP call to that user's own running process
// (active connections - see api's /internal/metrics, gated on this user's
// own supervisor_token). A user that isn't currently running just answers
// with 0 active connections rather than an error - storage usage is still
// meaningful for an inactive/stopped user.
func (ch *connHandler) getUserMetrics(uuidStr string) (*pb.RespUserMetrics, error) {
	u, err := ch.mg.dao.GetUserInternal(uuidStr)
	if err != nil {
		return nil, err
	}

	mb, err := dao.UserStorageUsageMB(u.DbName)
	if err != nil {
		return nil, err
	}

	// Of the space the device can use (diskspace: the reserve for root
	// left out), as Status' raid_size.
	total, err := diskspace.Of(cfg.GetStr("otc", "storage-path"))
	var pct float64
	if err == nil && total.Size() > 0 {
		pct = (mb * 1024 * 1024) / float64(total.Size()) * 100
	}

	active := int32(0)
	client := http.Client{Timeout: 2 * time.Second}
	httpReq, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/internal/metrics", u.Port), nil)
	httpReq.Header.Set("X-Supervisor-Token", u.SupervisorToken)
	if httpResp, err := client.Do(httpReq); err == nil {
		defer httpResp.Body.Close()
		var body struct {
			ActiveConnections int32 `json:"active_connections"`
		}
		if json.NewDecoder(httpResp.Body).Decode(&body) == nil {
			active = body.ActiveConnections
		}
	}

	return &pb.RespUserMetrics{StorageMb: mb, StoragePct: pct, ActiveConnections: active}, nil
}

// processMessage dispatches one request to the pre-auth, friend-auth, or
// owner-auth handler as appropriate, recovering from any panic along the
// way. Without this, a bug in any single request handler (a nil dereference
// on a malformed/unexpected request, say) would crash this goroutine
// unrecovered — which takes down the entire process, for every connected
// client, not just this one. Recovering here contains that to "this one
// connection gets closed", regardless of what request type or handler bug
// causes it in the future.
// notAuthenticatedResponse is what a request gets when no handler in the
// chain would take it because this connection has no session.
//
// The Ack payload carries the same weight as issue #56's
// unreachable/disabled answers: a bare top-level error is dropped by both
// clients' handshake handling, and this one has to be *acted on* rather
// than printed - it's how a browser finds out mid-session that its session
// is gone (the device restarted, discarding every session token - see
// session/tokens.go). Without it the app sits on a view whose data will
// now never load, saying nothing at all (issue #105).
func notAuthenticatedResponse(id int32, lang string) *pb.RespEnvelope {
	msg := i18n.DevErrNotAuthenticated().Render(lang)
	return &pb.RespEnvelope{
		Id:           id,
		Error:        true,
		ErrorMessage: msg,
		Payload: &pb.RespEnvelope_RespAck{
			RespAck: &pb.Ack{Ok: false, ErrorMsg: msg, Code: cCodeNotAuthenticated},
		},
	}
}

// marshalReply encodes resp. A string that isn't valid UTF-8 (a camera's
// EXIF make, say) still encodes, with an error that used to be ignored:
// the web client shows such a reply, but the native apps reject it and
// their request waits forever. A copy with those strings cleaned is sent
// instead - the same text the web client already shows.
func marshalReply(id int32, resp *pb.RespEnvelope) []byte {
	b, err := proto.Marshal(resp)
	if err == nil {
		return b
	}
	log.Error("marshalling reply", id, fmt.Sprintf("%T", resp.Payload), ":", err)
	clean := proto.Clone(resp).(*pb.RespEnvelope)
	sanitizeUTF8(clean.ProtoReflect())
	if b, err = proto.Marshal(clean); err != nil {
		// Same shape as processMessage's panic reply, in English: the
		// request's language isn't known here.
		b, _ = proto.Marshal(&pb.RespEnvelope{Id: id, Error: true, ErrorMessage: i18n.DevErrInternal().Render("")})
	}
	return b
}

// sanitizeUTF8 replaces invalid UTF-8 in every string field of m, however
// deep, with U+FFFD.
func sanitizeUTF8(m protoreflect.Message) {
	clean := func(s string) protoreflect.Value {
		return protoreflect.ValueOfString(strings.ToValidUTF8(s, "\uFFFD"))
	}
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsMap():
			// None in messages.proto.
		case fd.IsList():
			l := v.List()
			for i := 0; i < l.Len(); i++ {
				if fd.Kind() == protoreflect.StringKind {
					l.Set(i, clean(l.Get(i).String()))
				} else if fd.Message() != nil {
					sanitizeUTF8(l.Get(i).Message())
				}
			}
		case fd.Kind() == protoreflect.StringKind:
			m.Set(fd, clean(v.String()))
		case fd.Message() != nil:
			sanitizeUTF8(v.Message())
		}
		return true
	})
}

func (ch *connHandler) processMessage(env *pb.ReqEnvelope) (resp *pb.RespEnvelope, closeConn bool) {
	// Worked out once per request and passed down, never kept on ch:
	// requests on a connection run concurrently.
	lang := requestLang(env)
	// Known before the request runs: a panic may leave ch.mu held.
	anon := ch.anonymous()

	defer func() {
		if r := recover(); r != nil {
			recoveredPanic(anon, r, debug.Stack())
			resp = &pb.RespEnvelope{
				Id:           env.Id,
				Error:        true,
				ErrorMessage: i18n.DevErrInternal().Render(lang),
			}
			closeConn = true
		}
	}()

	// Issue #207: the device without its storage answers everything
	// storage_unavailable, before anything that would ask the database.
	if ch.mg.unavailable {
		return ch.mg.unavailableReply(env, lang), ch.mg.closed.Load()
	}
	if demoMode {
		if r, handled := ch.demoGate(env, lang); handled {
			return r, false
		}
	}
	if container.Enabled() {
		if r, handled := ch.containerGate(env, lang); handled {
			return r, false
		}
	}

	resp, closeConn = ch.processNonAuthRequest(env, lang)

	// Read once rather than call ch.getSession()/ch.getFriendProfile()
	// separately in each condition below — both would still be internally
	// consistent (neither is ever cleared once set), but there's no reason
	// to lock twice over what's logically one check.
	ses := ch.getSession()
	friendProfile := ch.getFriendProfile()

	if resp == nil && (ses != nil || friendProfile != nil) {
		resp, closeConn = ch.processAuthAsFriendRequest(env, lang)
	}

	if resp == nil && ses != nil {
		resp, closeConn = ch.processAuthRequest(env, lang)
	}

	return
}

// handleConnection reads one connection's requests in a single loop (a
// gorilla *websocket.Conn only tolerates one concurrent reader) but hands
// each one off to its own goroutine for actual processing and replying, so
// one slow request (a big GetFile needing a HEIC decode/re-encode, a large
// ListFiles, ...) can't stall unrelated ones behind it - the earlier
// strictly-one-at-a-time version meant something as cheap as GetFileInfo
// could sit queued behind whatever slower request happened to arrive just
// before it, on the very same connection, entirely unrelated in practice.
// Responses can therefore come back in a different order than their
// requests were sent, which is fine: every response carries the request's
// own id, and every client already correlates by id rather than by order.
//
// Writes are serialized with writeMu regardless (gorilla tolerates only one
// concurrent writer too, same as one reader); closeOnce+closeConn ensure
// whichever goroutine first decides the connection should end is the only
// one that actually closes it, so a second goroutine finishing around the
// same time doesn't double-close or race the first's close against its own
// write; wg makes sure this function doesn't return - and so doesn't let a
// caller's deferred conn.Close() run out from under a still-writing
// goroutine - until every in-flight request has actually finished.
// clientAddr is the address a direct connection is limited by (issue
// #117). X-Forwarded-For is believed only when the connection itself comes
// from this machine - Tailscale Funnel terminates TLS in tailscaled and
// forwards from loopback with the real client in that header - and never
// from a LAN peer, which could otherwise pick a fresh "address" per guess.
//
// In a container (container.Enabled) nothing forwards from loopback by
// itself - there is no Tailscale there - and the owner's reverse proxy
// may sit anywhere: the header is believed only from the peers in
// [otc-api] trusted-proxies (forwardedClient), none by default.
func clientAddr(r *http.Request) string {
	host := peerHost(r)
	if container.Enabled() {
		return forwardedClient(host, r.Header.Values("X-Forwarded-For"), trustedProxies())
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if fwd := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-For"), ",")[0]); fwd != "" {
			return fwd
		}
	}
	return host
}

func (mg *Manager) handleConnection(conn *gorilla.Conn, r *http.Request) {
	mg.serveConnection(conn, r, nil)
}

// anonIdle is how long a connection may stay idle without signing in
// (anon_sessions.go): one to the device's own listener (direct), or a
// bridge connection.
func anonIdle(direct bool) time.Duration {
	if direct {
		return cAnonIdleDirect
	}
	return cAnonIdleBridged
}

// handleRequest is how serveConnection answers one request: processMessage.
// A var for tests.
var handleRequest = (*connHandler).processMessage

// serveConnection serves conn until it closes; onFirst (if any) runs once,
// in this goroutine, when the first message arrives.
func (mg *Manager) serveConnection(conn *gorilla.Conn, r *http.Request, onFirst func()) {
	mg.serve(conn, r, onFirst, nil)
}

// serve is serveConnection; anonSlot (Listen's, nil-safe) is given back
// once the connection signs in or authenticates as a friend, and until
// then the connection may be closed to make room for another address's
// (anonSlots.pushOut).
func (mg *Manager) serve(conn *gorilla.Conn, r *http.Request, onFirst func(), anonSlot *anonSlot) {
	ch := &connHandler{
		mg:         mg,
		fromBridge: r == nil,
	}
	if r != nil {
		ch.remoteAddr = clientAddr(r)
		ch.screen = localScreen(r)
		if container.Enabled() {
			ch.peer, ch.proxied = peerHost(r), indirect(r)
		}
	}
	// On a connection to the bridge, the requests still running are named
	// to it now and then, so it doesn't take a long one for a device that
	// stopped answering (bridge_busy.go).
	var busy *busyRequests
	if ch.fromBridge {
		busy = newBusyRequests(conn)
		defer busy.stop()
	}

	var writeMu sync.Mutex
	var wg sync.WaitGroup
	var closeOnce sync.Once
	// gone is closed once no further reply can reach the peer: it went
	// away, or the connection was closed here.
	gone := make(chan struct{})
	ch.gone = gone
	var goneOnce sync.Once
	markGone := func() { goneOnce.Do(func() { close(gone) }) }
	closeConn := func() {
		closeOnce.Do(func() {
			conn.Close()
		})
		markGone()
	}
	// A password change closes it if it is signed in (passwordChanged).
	mg.track(ch, closeConn)
	defer mg.untrack(ch)
	// A session that never signs in ends once idle (anon_sessions.go): on
	// the device's own listener from the start, on a bridge connection
	// from its first relayed message - idle in the pool, it waits for a
	// client.
	idle := newAnonWatch(anonIdle(r != nil), ch.anonymous, closeConn)
	defer idle.stop()
	if r != nil {
		idle.arm()
	}
	anonSlot.attach(closeConn, idle.activity)
	// Deferred before wg.Wait, so it runs after it: the chunked uploads
	// this connection left unfinished are let go once none of its requests
	// is still running (a FinishUpload in flight still commits) - kept for
	// a resume from another connection when they have a key (issue #205),
	// dropped when they don't.
	if mg.filesManager != nil {
		defer mg.filesManager.ReleaseUploadsOf(ch)
	}
	// However this loop exits, wait for every goroutine it started before
	// returning - handleConnection returning is what lets a caller's own
	// deferred conn.Close() (Listen) or its equivalent (openBridgeConn)
	// run, and this connection needs to stay open and writable until then.
	defer wg.Wait()

	// At most cMaxInFlight requests of this connection are handled at once;
	// reading waits past that (it used to start a goroutine per message,
	// without limit). Until it signs in or authenticates as a friend, at
	// most cMaxInFlightAnon, and the next message isn't read before one of
	// them is done: a stranger's socket holds that many messages at most.
	inFlight := make(chan struct{}, cMaxInFlight)
	anonInFlight := make(chan struct{}, cMaxInFlightAnon)

	for {
		log.Debug("Waiting for messages")
		anon := ch.anonymous()
		if anon {
			anonInFlight <- struct{}{}
		} else if anonSlot != nil {
			// Signed in, or a friend: no longer one of its address's
			// anonymous sockets.
			anonSlot.release()
			anonSlot = nil
		}
		doneAnon := func() {
			if anon {
				<-anonInFlight
			}
		}
		limit, free, budget := ch.frameRules()
		_, frame, releaseFrame, err := wsframe.ReadFree(conn, limit, free, budget)
		if err != nil {
			doneAnon()
			// A peer that just goes away - a friend's device closing its
			// socket after a sync, an app sent to the background - ends the
			// connection without a close frame (1006). That is how
			// connections end, not an error, and it filled Settings > Logs
			// with one "error" every two minutes per friend.
			switch {
			case peerGone(err):
				log.Debug("connection closed:", err)
				markGone()
			case anon:
				// Anyone can send a message too large or with no room: one
				// line a minute (anonLog), not one each.
				log.Debug("error reading a message before sign-in:", err)
				anonLog.note(cAnonUnreadable)
			default:
				log.Error("error processing message:", err)
			}
			return
		}
		if onFirst != nil {
			onFirst()
			onFirst = nil
			// A client is paired on this bridge connection now.
			idle.arm()
		}
		idle.begin()
		inFlight <- struct{}{}

		var env pb.ReqEnvelope
		if err := proto.Unmarshal(frame, &env); err != nil {
			if anon {
				log.Debug("bad proto before sign-in:", err)
				anonLog.note(cAnonUnreadable)
			} else {
				log.Error("bad proto:", err)
			}
			releaseFrame()
			<-inFlight
			doneAnon()
			idle.end()
			return
		}

		wg.Add(1)
		// Pass env by pointer, not value: pb.ReqEnvelope embeds a
		// protobuf-runtime sync.Mutex (its lazy-marshal state), and copying
		// that by value into the goroutine's argument is exactly the kind
		// of lock-copying go vet's copylocks check exists to catch. env
		// itself is a fresh local per loop iteration, so &env is safe to
		// hand off - no aliasing with the next iteration's env.
		go func(env *pb.ReqEnvelope) {
			defer wg.Done()
			defer idle.end()
			defer doneAnon()
			defer func() { <-inFlight }()
			defer releaseFrame()
			defer busy.track(env.Id)()

			// A download waits here for room in the device's memory
			// budget, and holds it until its reply is on the wire (see
			// filesmanager.ReserveForDownload). Only for a caller who may
			// make it: a session or friend is never cleared once set, so
			// at worst one racing its own sign-in skips the budget.
			ses, friend := ch.getSession(), ch.getFriendProfile()
			defer ch.reserveMemory(env, ses != nil, friend != nil)()

			// A download that waited for the budget while its peer left
			// (an app sent to the background mid-gallery) isn't worth
			// reading and decoding for a reply nobody can receive.
			if pureDownload(env) {
				select {
				case <-gone:
					log.Debug("connection gone, dropping request", env.Id)
					return
				default:
				}
			}

			resp, doClose := handleRequest(ch, env)

			// A request needing a session this connection doesn't have (not
			// authenticated, or authenticated as the wrong kind of session
			// for this request) used to fall through here with resp still
			// nil, which marshals to an empty message. Clients have no way
			// to tell that apart from "no response yet" — the request
			// they're awaiting just hangs forever instead of failing. Send
			// a real error instead.
			if resp == nil {
				resp = notAuthenticatedResponse(env.Id, requestLang(env))
			}

			respBin := marshalReply(env.Id, resp)

			writeMu.Lock()
			writeErr := writeReply(conn, respBin)
			writeMu.Unlock()

			if writeErr != nil {
				log.Error("error responding, closing the connection:", writeErr)
				closeConn()
				return
			}
			if doClose {
				closeConn()
			}
		}(&env)
	}
}

// sharedLinkFailure is what a share link's archive download that failed
// tells its visitor, in lang: the device's own words when it has them
// (the link's time is up, a part outside the archive), and for a link that
// isn't there - an unknown id, one the owner deleted or the sweep removed,
// its file gone, a secret cut short that doesn't open it - one sentence,
// as a gallery's link gets. Those used to show the raw cause: "sql: no
// rows in result set", a cipher's error. The cause is logged at Debug
// (anyone can try a link), a failing disk's read error at Error.
func sharedLinkFailure(lang string, err error) string {
	var words *devtext.Error
	if errors.As(err, &words) {
		return i18n.DevFilesDownloadFailed(devtext.Text(lang, err)).Render(lang)
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) && !errors.Is(err, fs.ErrNotExist) {
		log.Error("reading a share link's archive:", err)
		return i18n.DevFilesDownloadFailed(i18n.DevErrInternal().Render(lang)).Render(lang)
	}
	log.Debug("a share link that isn't there:", err)
	return devtext.Text(lang, filesmanager.ErrNoSuchGallery)
}

// staticAssetReply answers ReqGetStaticAsset into resp: the file of the
// web app at path under staticPath (staticassets.Resolve), typed by its
// extension, or "asset not found".
func staticAssetReply(staticPath, path, lang string, resp *pb.RespEnvelope) {
	file, err := staticassets.Resolve(staticPath, path)
	if err != nil {
		resp.Error = true
		resp.ErrorMessage = i18n.DevFilesAssetNotFound().Render(lang)
		return
	}
	content, err := os.ReadFile(file)
	if err != nil {
		log.Error("error reading resolved static asset:", err)
		resp.Error = true
		resp.ErrorMessage = i18n.DevFilesAssetNotFound().Render(lang)
		return
	}
	contentType := mime.TypeByExtension(filepath.Ext(file))
	if contentType == "" {
		contentType = http.DetectContentType(content)
	}
	resp.Payload = &pb.RespEnvelope_RespStaticAsset{
		RespStaticAsset: &pb.RespStaticAsset{
			Content:     content,
			ContentType: contentType,
		},
	}
}

// cReplyPiece: a reply larger than this goes out in pieces of this size,
// each with its own write deadline (see writeReply).
const cReplyPiece = 64 << 10

// cReplyStall: a peer that takes none of the next piece of a reply for this
// long has stopped reading; its connection is closed.
var cReplyStall = time.Minute

// writeReply writes one reply with a deadline that only fires when the peer
// stops taking it. Replies had none: a peer that stopped reading (gone
// without a reset, or a zero TCP window) held writeMu, and every request
// queued behind it kept its frame and content budget, for as long as the
// socket lived. A large reply goes out in pieces, each given cReplyStall,
// so a slow link still gets a file of any size; one up to cReplyPiece goes
// out exactly as before. Clients already reassemble a message sent in
// several frames, as replies through the bridge always were. A
// timeout fails every later write on conn, so the requests queued on
// writeMu end at once. The caller holds writeMu.
func writeReply(conn *gorilla.Conn, b []byte) error {
	conn.SetWriteDeadline(time.Now().Add(cReplyStall))
	if len(b) <= cReplyPiece {
		return conn.WriteMessage(gorilla.BinaryMessage, b)
	}
	w, err := conn.NextWriter(gorilla.BinaryMessage)
	if err != nil {
		return err
	}
	for len(b) > 0 {
		n := min(len(b), cReplyPiece)
		conn.SetWriteDeadline(time.Now().Add(cReplyStall))
		if _, err := w.Write(b[:n]); err != nil {
			return err
		}
		b = b[n:]
	}
	conn.SetWriteDeadline(time.Now().Add(cReplyStall))
	return w.Close()
}

// peerGone: the error only says the other side went away.
func peerGone(err error) bool {
	return gorilla.IsCloseError(err, gorilla.CloseNormalClosure, gorilla.CloseGoingAway, gorilla.CloseAbnormalClosure, gorilla.CloseNoStatusReceived) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed)
}
