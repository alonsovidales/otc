CREATE USER 'otc'@'localhost' IDENTIFIED BY 'CHANGE-ME'; -- a password of your own: never one from this file (issue #162)

-- drop database otc; -- only on a machine with nothing to lose
create database otc;

GRANT ALL PRIVILEGES ON otc.* TO 'otc'@'localhost';

use otc;

-- `path` is a bounded varchar, not text: a bare `unique(path)`/`fulltext
-- key(path)` on a TEXT column needs an explicit prefix length (MySQL
-- rejects indexing a full TEXT/BLOB column without one) and is slower and
-- larger than indexing a properly typed column. 768 chars is the most a
-- unique index can cover in utf8mb4 within InnoDB's 3072-byte key limit
-- (768 * 4 bytes/char), comfortably more than any real file path here. The
-- fulltext index on path was dropped too: nothing in the codebase ever
-- does a MATCH/AGAINST query against it - `LIKE`/`REGEXP`/`=` are all it's
-- ever queried with, and those don't use a fulltext index at all.
create table files
(
  `hash` varchar(64) not null,
  `mime` varchar(150) not null,
  -- UTC. What the client sent (a phone's capture time, a computer's file
  -- creation time - issue #134) or the upload time; for a photo or video
  -- whose metadata says it was taken more than 26 hours earlier, that date
  -- taken (release 152, files_manager/date_taken.go).
  `created` datetime not null,
  `modified` datetime not null,
  `path` varchar(768) character set utf8mb4 collate utf8mb4_bin not null, -- exact: issue #172
  `size` bigint not null, -- bytes; an int, which wrapped from 2 GiB on, before release 93 (issue #187)
  -- The photo library's own identifier for the asset this row came from
  -- (release 7): iOS's PHCloudIdentifier, the same on every device signed
  -- into the owner's iCloud account. Set on upload/link, and attached to
  -- every row of a hash the moment a client mentions the id with that
  -- hash (HasFile). Lets a phone ask "do you have these already?"
  -- (HasCloudIds) before paying for an iCloud download just to hash the
  -- asset. NULL for anything else - Android, the sync clients, the web.
  `cloud_id` varchar(255) null,

  -- No index on `modified` or `size` (release 143 dropped them): nothing
  -- filters or sorts the files by either, and every insert paid for both.
  -- Nor on (`created`, `path`): `path` alone is InnoDB's whole 3072-byte
  -- key limit, so MariaDB refuses one (ERROR 1071).
  key (`hash`),
  unique (`path`),
  INDEX USING BTREE (`created`),
  INDEX USING BTREE (`cloud_id`)
) engine=InnoDB;

-- Issue #132: folders nobody can delete from. A path (always with its
-- trailing slash) listed here, and everything under it, refuses DelFile;
-- a second upload to a path that already exists there keeps the old
-- content in file_versions instead of replacing or refusing it. The
-- owner flags a folder from the Files section (SetUploadOnly) and can
-- clear it the same way.
create table upload_only_folders
(
  `path` varchar(768) character set utf8mb4 collate utf8mb4_bin not null, -- exact: issue #172

  primary key (`path`)
) engine=InnoDB;

-- Issue #132: the older contents of a path in an upload-only folder, one
-- row per replaced version (`replaced` is when it stopped being current).
-- Blobs on disk are shared by hash with `files`, so a hash referenced
-- here keeps its blob and tags even once no current file uses it; a
-- path's versions go with the path when it is finally deleted (after the
-- folder is no longer upload only).
create table file_versions
(
  `path` varchar(768) character set utf8mb4 collate utf8mb4_bin not null, -- exact: issue #172
  `hash` varchar(64) not null,
  `mime` varchar(150) not null,
  `size` bigint not null, -- issue #187, as files.size
  `created` datetime not null,
  `modified` datetime not null,
  `replaced` datetime not null,

  key (`path`),
  key (`hash`)
) engine=InnoDB;

-- Photo edit (EditImage): content made on the device by rotating and
-- cropping a photo, one row per edit's hash, naming the photo it was made
-- from (the first original, through edits of edits). The original's blob,
-- thumbnails, tags and faces are kept while an edit of it is held - it has
-- no path, and is what RevertImage puts back - so a phone's sync and Free
-- up space still find it by its hash. `original_mime`/`original_size` are
-- the original's; `original_ext` its name's extension as it was (".HEIC")
-- when the edit changed it, '' when it didn't. The row goes when no file or
-- kept version holds the edit any more, and the original with it once
-- nothing else holds that. A compress (release 177) is such an edit, one
-- that deletes its original's bytes: `original_removed` then says they are
-- gone - nothing to revert to - while the row keeps the original's hash,
-- with which the phones and computers that still hold it are answered.
create table edited_content
(
  `hash` varchar(64) not null,
  `original_hash` varchar(64) not null,
  `original_mime` varchar(150) not null,
  `original_size` bigint not null,
  `original_ext` varchar(16) not null default '',
  `edited` datetime not null,
  `original_removed` tinyint(1) not null default 0,

  primary key (`hash`),
  key (`original_hash`)
) engine=InnoDB;

-- Issue #192: folders kept out of Images. A path (always with its trailing
-- slash) listed here, and everything under it, is left out of Images - the
-- photo search, its date buckets, collections - and its photos and videos
-- are never tagged or searched for faces; they still get thumbnails, which
-- Files shows. Content that some path outside every such folder also holds
-- is analysed and shown through that path. The owner flags a folder from
-- Files (SetOutOfImages) or a computer's sync app, and can clear it the same
-- way. A flag stays when the folder's files go one by one (a sync app sets
-- it before the folder has any), and goes when the folder itself is deleted
-- (DelPath).
create table out_of_images_folders
(
  `path` varchar(768) character set utf8mb4 collate utf8mb4_bin not null, -- exact: issue #172

  primary key (`path`)
) engine=InnoDB;

-- Issue #192: content whose tags and faces were never worked out, or were
-- deleted, because every path holding it - files and kept versions - is in
-- an out_of_images_folders folder. Only hashes. When a path outside them
-- holds it again (a folder shown in Images again, a copy or move out, an
-- upload elsewhere), it goes back to pending_analysis and the lanes.
create table skipped_analysis
(
  `hash` varchar(64) not null,
  `skipped` datetime not null,

  primary key (`hash`)
) engine=InnoDB;

-- Places, the map in Images: where each photo or video was taken, by
-- content, from its GPS tags (degrees, WGS 84), kept as they are (not
-- encrypted) so the map opens quickly - and so only while Places is on
-- (settings.places_enabled, on by default): turning it off empties the
-- table. Written when the device processes the content (thumbnail or
-- analysis), and once in the background for what it held before
-- (settings.locations_backfilled), while it is on. A
-- row with NULL lat/lon is content that was read and has no position, so
-- it is never read for this again. Goes with the content's last path or
-- kept version. Never sent anywhere but to the owner's and users' own
-- apps (GetPhotoPlaces, SearchPhotos.area).
create table photo_locations
(
  `hash` varchar(64) not null,
  `lat` double null,
  `lon` double null,

  primary key (`hash`)
) engine=InnoDB;

-- Smart search (beta): each photo described as a vector of 768 numbers by
-- an image model on the device (SigLIP 2, images_embedder), from its big
-- thumbnail, so a search's text finds it by what it shows
-- (files_manager/smart_search.go). Kept only while the user has Smart search
-- on (settings.smart_search_enabled): turning it off deletes every row.
-- `vec` is sealed with the user's key (AES-GCM, session.Encrypt) - a vector
-- says much about what a photo shows, unlike file_tags' words - so it is
-- read only while the user is signed in; `model` names the model that made
-- it (another model's vectors are made again). Written when the device
-- analyses a photo (the slow lane), and in the background for what it held
-- before. Goes with the content's last path or kept version. Never sent
-- anywhere.
create table photo_embeddings
(
  `hash` varchar(64) not null,
  `model` varchar(64) not null,
  `vec` varbinary(2048) not null,
  `made` datetime not null,

  primary key (`hash`)
) engine=InnoDB;

-- Text in photos (release 180): the text a text model on the device
-- (PP-OCRv6, text_reader) read in each photo, from the photo itself, so a
-- search's words find it and Info shows it (files_manager/photo_text.go).
-- Kept only while the user has Text in photos on
-- (settings.text_in_photos_enabled): turning it off deletes every row.
-- `text` is the lines read, sealed with the user's key (AES-GCM,
-- session.Encrypt) - the text of documents, IDs and addresses is as private
-- as the photo - or NULL for a photo read that has none. `model` names the
-- model that read it (another model's photos are read again). Written when
-- the device analyses a photo (the slow lane), and in the background for
-- what it held before. Goes with the content's last path or kept version.
-- Never sent anywhere.
create table photo_text
(
  `hash` varchar(64) not null,
  `model` varchar(64) not null,
  `text` mediumblob default null,
  `made` datetime not null,

  primary key (`hash`)
) engine=InnoDB;

-- Notes (release 185): the note a user wrote on a photo or video, to
-- remember what it is and to find it by (files_manager/photo_notes.go):
-- the viewer shows it with the photo, Info edits it, and a search's words
-- find it (SearchPhotos.text). By content, so every copy shows it; it goes
-- to the edit or the compressed copy that takes the content's place
-- (dao/edited.go) and with the content's last path. `note` is the text,
-- sealed with the user's key (AES-GCM, session.Encrypt), as the text read
-- in a photo is. A photo without a note has no row. Never sent anywhere,
-- nor part of a shared link.
create table photo_notes
(
  `hash` varchar(64) not null,
  `note` blob not null,
  `modified` datetime not null,

  primary key (`hash`)
) engine=InnoDB;

-- Pets (release 180): the photos the pet models (`model`) looked at, so
-- each is looked at once - most photos have no pet, and a pet found is a
-- faces row of kind 1 or 2 (files_manager/pets.go). Goes with the
-- content's last path or kept version, and with its faces when it is kept
-- out of Images.
create table pet_scans
(
  `hash` varchar(64) not null,
  `model` varchar(64) not null,
  `made` datetime not null,

  primary key (`hash`)
) engine=InnoDB;

-- The photos looked at for faces (release 186), so each is looked at once
-- (dao.FacesLookedFor): a person's face found in a photo says so too, and
-- this row says it for the others - a photo where none was found, and one
-- whose faces went with a person the owner deleted, who would otherwise
-- come back. Reprocess Media keeps the people and looks only at the photos
-- never looked at (files_manager/reprocess.go). Goes with the content's
-- last path or kept version, and with its faces when it is kept out of
-- Images.
create table face_scans
(
  `hash` varchar(64) not null,
  `made` datetime not null,

  primary key (`hash`)
) engine=InnoDB;

-- On this day (Memories): how each photo looks, by content, measured once
-- from its big thumbnail (files_manager/quality.go) while On this day is on
-- (settings.memories_enabled): numbers only - how sharp and well exposed it
-- is and a quality model's score - kept as they are, like file_tags'
-- scores, to choose a day's best photos in a query. Written when the device
-- analyses a photo (the slow lane), and in the background for what it held
-- before. `aesthetic` is NIMA's score (1 to 10), NULL when measured without
-- the model (measured again once it is there); `sharpness` the variance of
-- the thumbnail's Laplacian; `dark`/`bright` the shares of pixels clipped to
-- black and white; `brightness` the mean luma (0-255); `width`/`height` the
-- big thumbnail's (never larger than the photo); `camera` whether its
-- metadata names a camera (NULL: unread). Goes with the content's last path
-- or kept version. Never sent anywhere.
create table photo_quality
(
  `hash` varchar(64) not null,
  `aesthetic` float null,
  `sharpness` float not null,
  `dark` float not null,
  `bright` float not null,
  `brightness` float not null,
  `width` int not null,
  `height` int not null,
  `camera` tinyint(1) null,
  `scored` datetime not null,

  primary key (`hash`)
) engine=InnoDB;

-- On this day: what the user chose not to see again (HideMemory) - a photo
-- (`kind` 'photo', `value` its content hash), every photo of a day ('day',
-- "2023-10-30"), one memory ('memory', its key: "week:2023-10-27") or every
-- photo with a person in it ('person', the person's id).
create table memories_hidden
(
  `kind` varchar(16) not null,
  `value` varchar(64) not null,
  `hidden` datetime not null,

  primary key (`kind`, `value`)
) engine=InnoDB;

create table file_tags
(
  `hash` varchar(64) not null,
  `tag` varchar(150) not null,
  `score` float not null,

  key (`hash`),
  key (`tag`),
  -- Without this, re-tagging a file (any reprocess) accumulated duplicate
  -- rows per (hash, tag) pair, skewing SearchByTags' score/count. AddTags
  -- upserts against it rather than failing an insert.
  unique key (`hash`, `tag`)

  -- No FK to files(hash) on purpose: files.hash is deliberately non-unique
  -- (dedup means several files rows legitimately share one hash), and
  -- InnoDB's FK enforcement on a non-unique referenced column checks only
  -- "does file_tags still have a row for this value" — not "would this
  -- orphan anything given the other files rows sharing it". That rejected
  -- deleting *any* duplicate copy of a tagged file as long as one still
  -- existed, which is every duplicate but the last, every time — a real
  -- "Cannot delete or update a parent row" failure reachable from the
  -- ordinary "delete a synced photo" flow, not a corruption risk. Keeping
  -- file_tags consistent with files (deleting a hash's tags only once its
  -- last files row is gone) is dao.DelFileByPath's job now, done inside a
  -- transaction with `select ... for update` on the ref-count so
  -- concurrent deletes of the same hash's duplicates can't race each
  -- other into leaving orphaned tag rows.
) engine=InnoDB;

create table social_publications
(
  `uuid` varchar(64) not null,
  `dt` datetime not null,
  `text` text not null,
  `likes` int default 0,
  `friend_domain` varchar(128) not null,
  `own_publication` boolean not null,

  INDEX USING BTREE (`dt`),
  unique(`uuid`),
  key(`uuid`)
) engine=InnoDB;

create table social_publication_likes
(
  `uuid` varchar(64) not null,
  `pub_uuid` varchar(64) not null,
  `dt` datetime not null,
  `friend_domain` varchar(128) not null,

  INDEX USING BTREE (`dt`),
  key (`uuid`),
  unique (`uuid`),
  key (`pub_uuid`),
  -- Release 92: one like per domain (an unlike synced as a like, or a
  -- double tap, counted twice).
  unique key like_once (`pub_uuid`, `friend_domain`),

  foreign key (pub_uuid) references social_publications(uuid)
) engine=InnoDB;

create table social_publications_comments
(
  `uuid` varchar(64) not null,
  `pub_uuid` varchar(64) not null,
  `dt` datetime not null,
  `comment` text not null,
  `publisher_name` varchar(64) not null,
  `likes` int default 0,
  -- Issue #43 follow-up: distinguishes a comment the device owner wrote
  -- from one synced in from a friend, mirroring social_publications'
  -- own_publication - needed to know whether "someone liked a comment" is
  -- a comment worth notifying the owner about.
  `own_comment` tinyint(1) not null default 0,
  -- Issue #174: whose comment this is - the device it was synced from, never
  -- what the event claims (publisher_name is only the name shown). What
  -- lets a friend delete their own comments, and "delete everything from
  -- this friend" find theirs.
  `author_domain` varchar(128) not null default '',

  INDEX USING BTREE (`dt`),
  unique (`uuid`),
  key (`uuid`),
  key (`pub_uuid`),

  foreign key (pub_uuid) references social_publications(uuid)
) engine=InnoDB;

create table social_publication_comment_likes
(
  `uuid` varchar(64) not null,
  `comment_uuid` varchar(64) not null,
  `dt` datetime not null,
  `friend_domain` varchar(128) not null,

  key (`uuid`),
  unique (`uuid`),
  key (`comment_uuid`),
  -- Release 92: one like per domain, as on posts.
  unique key comment_like_once (`comment_uuid`, `friend_domain`),

  foreign key (comment_uuid) references social_publications_comments(uuid)
) engine=InnoDB;

create table social_publications_files
(
  `pos` int not null,
  `hash` varchar(64) not null,
  `uuid` varchar(64) not null,
  `mime` varchar(150) not null,
  `created` datetime not null,
  `modified` datetime not null,
  `size` bigint not null, -- issue #187, as files.size

  key (`hash`),
  key (`uuid`),

  foreign key (uuid) references social_publications(uuid)
) engine=InnoDB;

create table social_friendship
(
  `domain` varchar(128) not null,
  `status` enum('pending', 'accepted', 'blocked'),
  `name` varchar(250) default null,
  `image` mediumblob default null,
  `text` text,
  `secret` varchar(128),
  `sent` boolean,
  `latest_sync` datetime null,
  -- Issue #92: false until this friend's entire pre-existing backlog has
  -- been replayed once (see social.go's updateFriendEvents) - otherwise
  -- accepting a long-time-active friend floods the owner with a
  -- notification for every historical like/comment/post at once.
  `notifications_started` tinyint(1) not null default 0,
  -- When this friend's device was last heard from - a re-link after a
  -- week of silence is a new request (see social.cRelinkFreshness).
  `last_seen` datetime null,
  -- Issue #174: set when this device asked the friend's device to delete
  -- what it shared and that device hasn't done it yet ("leaving"); the
  -- friendship goes once it has.
  `forget_requested` datetime null,

  primary key (`domain`),
  key (`domain`)
) engine=InnoDB;

create table settings
(
  `device_uuid` varchar(128) not null,
  `subdomain` varchar(128) not null,
  `bridge_secret` varchar(128) not null,
  -- Issue #43: this device's own VAPID keypair for Web Push, generated once
  -- on first use (see push.Init) - self-hosted, no third-party account
  -- needed, unlike APNs.
  `vapid_public_key` varchar(255) default null,
  `vapid_private_key` varchar(255) default null,
  -- Issue #52: on by default (it used to be opt-in) - gates whether a NEWLY uploaded
  -- photo gets run through face detection at all. Read once, at upload
  -- time, by files_manager's background processing goroutine - a photo
  -- uploaded while this was off is never revisited later just because it
  -- gets turned on afterward (see people/faces' own doc comment below).
  -- Issue #178: off unless the owner turns it on (the setup wizard asks).
  `face_recognition_enabled` tinyint(1) not null default 0,
  -- Issue #153: how much space friends' posts (their photos and videos,
  -- kept here so the feed works when they're offline) may take, in MB;
  -- the oldest are removed past it. The owner's own posts don't count.
  `social_storage_limit_mb` int not null default 5120,
  -- Issue #181: tag photos and videos with what they show (the RAM++
  -- model), for search. On by default; like face recognition it only
  -- affects what is processed while it is on. Place tags from the
  -- photo's own location data are added either way.
  `image_tagging_enabled` tinyint(1) not null default 1,
  -- Release 158: whether the user chose image_tagging_enabled. Until
  -- they do, the device sets it at every start: off with less than 6 GB
  -- of memory, on otherwise (files_manager/tagging_default.go).
  `image_tagging_chosen` tinyint(1) not null default 0,
  -- Issue #187: the one-off correction of sizes stored wrapped to an int
  -- before release 93 has run (files_manager/size_backfill.go).
  `sizes_backfilled` tinyint(1) not null default 0,
  -- Localization (release 118, docs/i18n.md): the language the user chose
  -- for every app - '' for Automatic (each app follows its own system
  -- language), else a code of two or three lowercase letters, possibly one
  -- this device has no text for yet. Set only by the owner (SetLanguage).
  `language` varchar(16) not null default '',
  -- The language of the app that last registered for pushes, written from
  -- the owner's push registrations when it changes. Pushes are written in
  -- `language`, else this, else English (push.ResolveLanguage).
  `last_ui_language` varchar(16) not null default '',
  -- Places: the one-off reading of the positions of what the device held
  -- before photo_locations has run to the end
  -- (files_manager/location_backfill.go). Cleared when Places is turned
  -- off, so turning it on again reads them afresh.
  `locations_backfilled` tinyint(1) not null default 0,
  -- Places, the map in Images: on unless the user turns it off
  -- (SetPlacesEnabled; off by default from release 148 to 169, turned on
  -- once by updates/170.sh). Only while it is on does the device keep
  -- where each photo was taken (photo_locations, unencrypted); turning it
  -- off deletes them. The city and country search tags (issue #42,
  -- file_tags) don't depend on it.
  `places_enabled` tinyint(1) not null default 1,
  -- On this day (Memories): on unless the user turns it off
  -- (SetMemoriesEnabled). While it is on the device measures how each photo
  -- looks (photo_quality); off, it measures nothing and GetMemories answers
  -- "memories_off". Turning it off deletes nothing.
  `memories_enabled` tinyint(1) not null default 1,
  -- Smart search (beta): on unless the user turns it off
  -- (SetSmartSearchEnabled) - since release 152, which also turned it on for
  -- the libraries 151 had it off for (updates/152.sh). While it is on the
  -- device describes each photo as a vector (photo_embeddings) and
  -- SearchPhotos.text finds photos by what they show; turning it off
  -- deletes every vector in the same transaction.
  `smart_search_enabled` tinyint(1) not null default 1,
  -- Dates taken (release 152): the one-off pass that gives the photos and
  -- videos stored before it the date their metadata says they were taken,
  -- where a row's `created` is a later copy's (files_manager/date_taken.go):
  -- the last content hash it read, so a restart goes on from there, and
  -- whether it has read everything.
  `dates_taken_cursor` varchar(64) not null default '',
  `dates_taken_backfilled` tinyint(1) not null default 0,
  -- Release 157: the faces stored before it have their looks measured
  -- (faces.quality) and every person's face is chosen again from them,
  -- once, in the background after a sign-in (files_manager/face_covers.go).
  `face_quality_done` tinyint(1) not null default 0,
  -- Release 168 (issue #206): Images' month counts (photo_months, below).
  -- photo_months_for is the folders kept out of Images they leave out
  -- (outermost, sorted, a JSON array); NULL: not built, so counted from the
  -- library and built again. photo_months_run is the process keeping them
  -- (dao/months.go): one that finds another's there - a run that died with
  -- changes not yet counted - builds them again. A script that changes
  -- `files` rows must set photo_months_for to NULL.
  `photo_months_for` mediumtext null,
  `photo_months_run` varchar(32) null,
  -- Text in photos (release 180): on unless the user turns it off
  -- (SetTextInPhotosEnabled). While it is on the device reads the text in
  -- each photo (photo_text) and SearchPhotos.text finds photos by it;
  -- turning it off deletes every text in the same transaction.
  `text_in_photos_enabled` tinyint(1) not null default 1,
  -- Pets (release 180): off unless the user turns it on (SetPetsEnabled) -
  -- on in every library in releases 180 and 181, and left on by 182 only
  -- where it had found pets (updates/182.sh). While it is on the device
  -- finds the dogs and cats in each photo and files each pet in People
  -- like a person (faces.kind, pet_scans). Turning it off deletes
  -- nothing: the pets found stay until deleted in People.
  `pets_enabled` tinyint(1) not null default 0
) engine=InnoDB;

-- Release 168 (issue #206): Images' month counts (the date scrubber), kept
-- as the library changes instead of a pass over it at every Images opening
-- (dao/months.go). Per month (year * 12 + month - 1), how many photos have
-- their oldest copy outside the folders kept out of Images in it: `images`
-- among their image rows, `media` among their image and video rows.
create table photo_months
(
  `month` int not null,
  `images` int not null default 0,
  `media` int not null default 0,

  primary key (`month`)
) engine=InnoDB;

-- Each content's two months in photo_months (NULL: none), what a change to
-- its rows takes away there.
create table photo_month_hashes
(
  `hash` varchar(64) not null,
  `images` int null,
  `media` int null,

  primary key (`hash`)
) engine=InnoDB;

create table profile
(
  `name` varchar(250) default null,
  `image` mediumblob default null,
  `text` text
) engine=InnoDB;
insert into `profile` values('Your Name', '', 'Description');

-- Uploads whose analysis (tags, faces) hasn't run yet: the slow lane's
-- queue (files_manager/lanes.go). Only hashes - nothing to decrypt with -
-- so it survives a restart and resumes at the first sign-in after it.
create table pending_analysis
(
  `hash` varchar(64) not null,
  `queued` datetime not null,

  primary key (`hash`)
) engine=InnoDB;

-- A share link: a zip of files ("archive") or a gallery (issue #180).
-- Never the link itself: its secret is the content's key, and lives only
-- in the link.
create table shared_links
(
  `uuid` varchar(64) not null,
  `size` bigint not null,
  `created` datetime not null,
  `kind` varchar(16) not null default 'archive',
  `description` blob null,          -- encrypted with the owner's key
  `files` int not null default 0,
  `opens` int not null default 0,
  `last_opened` datetime null,
  `expires` datetime null,          -- null: created + [otc] shared-link-ttl-hours
  -- Rating (release 163): a gallery made from a collection with "Let
  -- people rate the photos": the collection, and whether its visitors may
  -- rate (RateSharedGalleryItem) - only while the collection exists with
  -- its Rating on. rating_alerted is the last alert (and push) its ratings
  -- caused: at most one an hour per link.
  `group_id` varchar(36) null,
  `rating` tinyint(1) not null default 0,
  `rating_alerted` datetime null,

  primary key (`uuid`)
) engine=InnoDB;

-- `salt` is nullable on purpose: it's the marker between the two key-
-- derivation schemes session.go supports - NULL means this vault predates
-- salted derivation (see session.New's migration path), non-NULL means the
-- password is run through Argon2id with this salt. New installs always
-- get one from the start.
-- Rating (release 163): the user's X25519 key pair the photos' rating
-- comments are sealed to (files_manager/rating.go). The public key is in
-- the clear, so a comment left through a shared link is sealed while the
-- owner is signed out; the private key is sealed with the user's own key
-- (the vault's secret, which a password change re-wraps, never changes),
-- so a comment is read only once the owner has signed in. Made at the
-- first sign-in that finds them missing.
create table vault
(
  `secret` blob not null,
  `salt` varbinary(32),
  `rating_public` varbinary(32) null,
  `rating_private` blob null
);

create table events
(
  `uuid` varchar(64) not null,
  `dt` datetime not null,
  `type` varchar(64) not null,
  `content` text,
  -- Issue #174: an event meant for one friend only (a "forget me" to an
  -- ex-friend); served to that friend and no other.
  `target` varchar(128) null,

  key(`uuid`),
  INDEX USING BTREE (`dt`)
) engine=InnoDB;

-- Issue #78: the owner-facing notification timeline (bell icon) - distinct
-- from `events` above, which is an outbound write-log friends pull from to
-- sync their cached copy of this device's activity, not something the
-- owner ever reads directly. This device has exactly one owner (see
-- `profile`), so there's no recipient/user column to filter by - every row
-- here is already "for" the one person who'll ever see it.
create table notifications
(
  `uuid` varchar(64) not null,
  `dt` datetime not null,
  -- LikePublication|LikeComment|NewComment|FriendRequest|FriendAccepted
  `type` varchar(32) not null,
  `actor_name` varchar(255) not null,
  `actor_domain` varchar(128) not null,
  -- set for LikePublication/NewComment/LikeComment (LikeComment's own
  -- comment_uuid resolves to a pub_uuid too, via dao.GetCommentPubUuid, so
  -- a click can always land on "the post" regardless of which of these
  -- three it is); null for FriendRequest/FriendAccepted.
  `pub_uuid` varchar(64) default null,
  -- set only for LikeComment/NewComment, to additionally scroll to/
  -- highlight the specific comment once the post is open.
  `comment_uuid` varchar(64) default null,
  `acknowledged` tinyint(1) not null default 0,
  -- Issue #64, type Error only (release 12): the first error's one-liner,
  -- every error's line (one per row of the group, newest last), and how
  -- many errors the row stands for. An error raised within five minutes
  -- of the row's `dt` joins it (dao.AddErrorNotification) instead of
  -- adding a row - so a batch of failing uploads is one notification.
  `title` varchar(255) default null,
  `details` text default null,
  `occurrences` int not null default 1,
  -- Release 118 (docs/i18n.md): the alert as a catalog key and its
  -- arguments ({"<arg>": raw value}), rendered in each app's language;
  -- title/details keep the English, shown when the key or its arguments
  -- don't match what the device knows. msg_lines is an Error group's lines
  -- the same way ([{"at": "<UTC RFC3339>", "key", "args", "detail"}]).
  -- All null on rows written before, and on rows with no key.
  `msg_key` varchar(96) null,
  `msg_args` mediumtext null,
  `msg_lines` mediumtext null,
  -- An Update row's version: one alert per version (dao.
  -- AddUpdateNotification, which also matches the English titles of the
  -- rows written before it).
  `update_version` varchar(16) null,
  -- Rating (release 163), type Rating only: the collection whose photos
  -- were rated through its shared link (Notification.group_id).
  `group_id` varchar(36) null,

  unique(`uuid`),
  INDEX USING BTREE (`acknowledged`),
  INDEX USING BTREE (`dt`)
) engine=InnoDB;

-- Issue #82: multiple OTC "users" on one device - each one a fully
-- separate `otc` process (own port, own `otc_<uuid>` database, own
-- storage directory), spawned/monitored by the primary process's
-- supervisor (see supervisor/supervisor.go). This table only ever holds
-- real rows in the PRIMARY database - a per-user database gets this same
-- schema loaded too (see db/schema.go's embedded copy, used to provision
-- a new user's database), but its own copy just sits empty/unused, since
-- only the primary instance's Settings screen ever manages users (see
-- ReqGetInstanceRole).
create table users
(
  `uuid` varchar(64) not null,
  `username` varchar(64) not null,
  `port` int not null,
  `db_name` varchar(64) not null,
  -- Password for the dedicated MySQL user provisioned alongside db_name
  -- (see dao.ProvisionUserDatabase) - re-read on every respawn to
  -- re-render that user's own ini identically (supervisor.renderUserConfig),
  -- since the MySQL user's actual password never changes after creation.
  -- Plaintext, same convention this codebase already uses for
  -- bridge_secret/social_friendship.secret below - protected by DB access
  -- control, not app-level encryption.
  `db_pass` varchar(128) not null,
  `storage_path` varchar(255) not null,
  `subdomain` varchar(128) not null,
  `bridge_secret` varchar(128) not null,
  -- Shared local secret for this user's own /internal/metrics endpoint -
  -- only the supervisor ever sends it (see api's metrics handler), never
  -- exposed to any client.
  `supervisor_token` varchar(128) not null,
  -- Issue #89: deliberately no is_admin/promote column here - the
  -- original device owner (whoever is logged into the primary instance)
  -- is the only admin there will ever be; every other user is just a user.
  -- The supervisor re-checks this before every respawn - deactivating a
  -- user stops its crash-loop-retry cleanly without deleting its data,
  -- unlike a full delete (which also drops the database and storage).
  `active` tinyint(1) not null default 1,
  -- Issue #103: whether this user asked for bridge access at creation.
  -- 0 means local-only - nothing registered on the bridge, and no
  -- bridge-addr rendered into its own config, so its instance never dials
  -- out. Defaults to 1 because every user created before this existed did
  -- get a bridge registration.
  `bridge_access` tinyint(1) not null default 1,
  `created` datetime not null,

  unique (`uuid`),
  unique (`username`),
  unique (`port`)
) engine=InnoDB;

-- Issue #43: push notifications when a friend posts.
create table web_push_subscriptions
(
  `endpoint` varchar(512) not null,
  `p256dh` varchar(255) not null,
  `auth` varchar(255) not null,
  `created` datetime not null,

  primary key (`endpoint`)
) engine=InnoDB;

create table apns_tokens
(
  `token` varchar(255) not null,
  `created` datetime not null,

  primary key (`token`)
) engine=InnoDB;

-- Issue #125: the Android app's Firebase Cloud Messaging tokens (they run
-- to about 160 characters; FCM documents no maximum).
create table fcm_tokens
(
  `token` varchar(512) not null,
  `created` datetime not null,

  primary key (`token`)
) engine=InnoDB;

-- Issue #52: face recognition ("People" search), humans only. A person is
-- just a name attached to a set of face detections - never the raw
-- embeddings themselves, deliberately: if the detection/recognition models
-- are ever swapped for better ones, every face gets re-embedded from its
-- original photo (always kept, at files.hash) and re-clustered, but the
-- *names* a person already gave their people survive that untouched, since
-- naming a person and clustering their faces are two independent concerns
-- here. `name` empty means "detected, not yet named" - still shown in the
-- People list so a face can be named/deleted, just without a label yet.
create table people
(
  `id` varchar(36) not null,
  `name` varchar(150) not null default '',
  `created` datetime not null,
  -- The face ListPeople shows for this person: since release 157 the
  -- best-looking of their faces that is clearly them (faces.quality,
  -- files_manager/face_covers.go), else their medoid face (see
  -- face_recognition.MedoidAndCohesion) - chosen again by
  -- files_manager.processFaces when a new face changes their references or
  -- looks better - or the one the owner chose (cover_chosen). NULL until
  -- their first face (or for a person that predates this column) -
  -- ListPeople falls back to their oldest face in that case, same as the
  -- original behavior.
  `cover_face_id` varchar(36) default null,
  -- The medoid's own cohesion score (that face's average cosine
  -- similarity to every other face this person has) - see
  -- face_recognition.MedoidAndCohesion's doc comment for why this exists:
  -- matchOrNewPerson clusters by nearest-neighbor, so a "person" can
  -- accumulate a high face count purely by chaining through marginal
  -- matches without any of them actually being mutually alike. NULL
  -- alongside cover_face_id until this person's first face, or for one
  -- that predates this column - ListPeople treats NULL as "not
  -- disqualified" rather than penalizing it.
  `cohesion` float default null,
  -- The face the owner chose for this person (owner, 2026-10-31): 1 keeps
  -- cover_face_id as they set it - one of their photos' faces - or, with
  -- cover_image, shows that picture instead; processFaces then updates
  -- cohesion alone. Back to 0 (the medoid again) when the chosen face is
  -- gone without a picture to show (dao.SetPersonCover).
  `cover_chosen` tinyint(1) not null default 0,
  -- A picture of the owner's own for this person, as the app's crop made
  -- it (a small square JPEG or PNG), encrypted at rest like the faces'
  -- thumbnails. NULL: their face from a photo.
  `cover_image` mediumblob default null,

  primary key (`id`)
) engine=InnoDB;

-- One row per detected face (not per photo - a group photo has one row per
-- person in it). `person_id` is set the moment a face is detected (see
-- files_manager.processFaces): matched to an existing person via
-- face_recognition.IsSamePerson against every other face already on
-- record, or, when nothing matches closely enough, a freshly created
-- (unnamed) person. `thumbnail` is the small aligned face crop the
-- recognizer itself already produces, stored once here so the People list/
-- a person's detail view never needs to re-fetch and re-crop the original
-- photo just to show a face. Deleting a person (issue #52: "just click on
-- delete the individual") deletes every face row here that pointed to
-- them, not just the `people` row - see dao.DeletePerson. Keyed by `hash`
-- like tags and thumbnails, a photo's faces go with its last file or kept
-- version (dao.DelFacesByHash). `person_id` '' is a face taken off its
-- person and given to no one ("Not this person", dao.RemoveFromPerson): no
-- person counts, shows or is searched by it, face matching never uses it,
-- and its row still says the photo's faces were found, so the photo isn't
-- analysed again.
create table faces
(
  `id` varchar(36) not null,
  `hash` varchar(64) not null,
  `person_id` varchar(36) not null,
  `bbox_x` int not null,
  `bbox_y` int not null,
  `bbox_w` int not null,
  `bbox_h` int not null,
  `embedding` blob not null,
  `thumbnail` mediumblob not null,
  `created` datetime not null,
  -- How good the face looks, 0 to 1 (images_quality.FaceQuality: sharp,
  -- large, well lit, frontal), measured from the crop when it is found;
  -- NULL for one found before release 157 until the background pass has
  -- measured it. The face People shows for a person is the best-looking of
  -- those that are clearly them (dao.BestFaces), unless the owner chose one.
  `quality` float default null,
  -- What it is the face of (release 180): 0 a person, found by the face
  -- models (face_recognition); 1 a dog and 2 a cat, found by the pet models
  -- (pet_finder) - the crop is then the whole animal. A pet is a person in
  -- People like anyone, but its embedding is another model's: a new face
  -- is matched only against faces of its own kind (files_manager/pets.go),
  -- and only a person's faces say that a photo's faces were found
  -- (dao.HashHasFaces, with face_scans; for pets, pet_scans does).
  `kind` tinyint not null default 0,

  primary key (`id`),
  key (`hash`),
  key (`person_id`)
) engine=InnoDB;

-- A person added to a photo or video by hand (release 179; owner,
-- 2026-11-09: "add people to the photos and videos by hand ... select one
-- of the faces that are not already in the photo"): one row per person
-- and content, keyed by `hash` like faces - a photo face recognition
-- didn't find them in, or a video, where no face is looked for. Not a
-- `faces` row, deliberately: it has no box, crop, embedding or quality, so
-- it never reaches matching, covers, medoids or HashHasFaces, yet the
-- content is the person's wherever a face makes it so - their photos in
-- Images, People's count, the memories, Info (dao/people_by_hand.go). It
-- goes with its content (dao.DelFacesByHash), its person
-- (dao.DeletePerson) and "Not this person"
-- (dao.RemoveFromPerson), moves with a merge, is copied to an edit, and
-- gives way to a face of the person found in the content: a person is in
-- a content once. An unnamed person with a row here stays when their last
-- face goes. `created` orders Info's list.
create table people_by_hand
(
  `hash` varchar(64) not null,
  `person_id` varchar(36) not null,
  `created` datetime not null,

  primary key (`person_id`, `hash`),
  key (`hash`)
) engine=InnoDB;

-- Issue #73: tracks a full-library reprocess run (re-running tagging/face
-- detection against every already-uploaded photo/video, e.g. after a model
-- change like the detection fixes that motivated this) - a singleton row
-- (`id` is always 1, enforced by the primary key rather than a second
-- table), since this device has exactly one owner/library, never several
-- concurrent runs.
--
-- `status` is one of 'idle' (never run, or the UI's default before the
-- first read), 'running', 'completed', 'failed'. `last_hash` is the resume
-- checkpoint - files are walked in a stable order (`hash` ascending, see
-- dao.ListMediaForReprocess), so "continue where it was left" is just
-- "hash > last_hash". This is what makes resuming after an interruption
-- possible at all: the owner's encryption key only ever lives in the
-- memory of the session that started/resumed the run (see
-- files_manager.Reprocess's own doc comment) - if the server restarts
-- mid-run, the goroutine and its key are both gone, but this row survives
-- and tells the next run exactly where to pick back up, without redoing
-- work already done in an earlier segment of the same run. A *fresh* run
-- (started from 'idle'/'completed'/'failed') starts again from the first
-- hash. Since release 186 no run deletes anything first: the tags are
-- worked out again over the old ones, and faces are looked for only in the
-- photos never looked at (face_scans) - the people, their names and the
-- owner's corrections stay. Before, a fresh run deleted every tag, face
-- and person (issue #73's "strip pre-existing data so it can be
-- recalculated", written before people had names).
create table reprocess_state
(
  `id` tinyint not null default 1,
  `status` varchar(20) not null default 'idle',
  `total` int not null default 0,
  `processed` int not null default 0,
  `last_hash` varchar(64) not null default '',
  `started` datetime default null,
  `updated` datetime default null,

  primary key (`id`)
) engine=InnoDB;
insert into `reprocess_state` (`id`) values (1);
-- Issue #115: image groups (albums). Files are members by `hash`, the same
-- way file_tags and faces reference them - dedup means several files rows
-- can share one hash, and a group holding the picture should hold it once
-- however many copies exist on disk. No FK to files(hash) for the same
-- reason file_tags has none (see its comment): a hash whose last copy is
-- deleted just stops matching the join in dao.searchMediaClauses, and
-- ListImageGroups only ever counts/covers members that still exist.
create table image_groups
(
  `id` varchar(36) not null,
  `name` varchar(150) not null,
  `created` datetime not null,
  -- Rating (release 163): the collection's photos are rated (photo_ratings).
  -- Off keeps the ratings, hidden, until it is on again.
  `rating` tinyint(1) not null default 0,
  -- Rating: the key a rated shared link's visitors read the comments
  -- with (photo_ratings.shared_comment), sealed with the owner's key; each
  -- rated link of the collection carries it in its own sealed manifest.
  -- Made with the collection's first rated link.
  `rating_key` blob null,

  primary key (`id`)
) engine=InnoDB;
create table image_group_files
(
  `group_id` varchar(36) not null,
  `hash` varchar(64) not null,
  `added` datetime not null,

  primary key (`group_id`, `hash`),
  key (`hash`)
) engine=InnoDB;
-- Rating (release 163): a photo's stars and comment in a rated collection
-- as the owner sees them, one per photo and collection: the latest change
-- of anyone's (photo_rating_sources, below) - what the searches filter and
-- sort by. A row has stars or a comment (both cleared deletes it), and goes
-- with the photo when it leaves the collection or the collection is
-- deleted. The stars are readable (the collection is filtered and sorted
-- by them, as by tags); the comment is sealed to the user's public key
-- (vault.rating_public). link is the shared link the change came through
-- (PhotoRating.from_link), null for the owner's own. shared_comment, a
-- copy for links' visitors until release 169, is no longer written (an
-- older binary's, a link's, is read once into its source's row).
create table photo_ratings
(
  `group_id` varchar(36) not null,
  `hash` varchar(64) not null,
  `stars` tinyint not null default 0,
  `comment` blob null,
  `shared_comment` blob null,
  `link` varchar(64) null,
  `updated` datetime not null,

  primary key (`group_id`, `hash`),
  key (`hash`)
) engine=InnoDB;
-- Rating, release 169: each one's own rating of a photo in a rated
-- collection - source '' the owner's, else the shared link (its uuid)
-- whose visitors rated it. A link's visitors see and change only their
-- link's rows; photo_ratings is the latest of them. The comment is sealed
-- to the user's public key, as photo_ratings'; a link's also for its
-- visitors (link_comment), under a key made from the link's own secret.
-- The owner's own row with neither stars nor a comment is a clear, which
-- hides every older rating from the owner; a link's is deleted. Times to
-- the microsecond: the later of two changes in one second is the latest.
-- Goes with the photo's membership and with the collection.
create table photo_rating_sources
(
  `group_id` varchar(36) not null,
  `hash` varchar(64) not null,
  `source` varchar(64) not null,
  `stars` tinyint not null default 0,
  `comment` blob null,
  `link_comment` blob null,
  `updated` datetime(6) not null,

  primary key (`group_id`, `hash`, `source`),
  key (`hash`)
) engine=InnoDB;
