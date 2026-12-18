// SPDX-License-Identifier: AGPL-3.0-or-later

package updater

import (
	"regexp"
	"strings"
	"testing"
)

// The photos looked at for faces: install.sh's schema block (new devices,
// re-runs, the container) and updates/186.sh (the devices installed before)
// make the same table, the one db.sql describes.
func TestFaceScansAreTheSameInInstallAndRelease186(t *testing.T) {
	block := regexp.MustCompile(`(?s)# Release 186 \(updates/186\.sh\).*?\nSQL\n`).FindString(readFile(t, "../scripts/install.sh"))
	if block == "" {
		t.Fatal("scripts/install.sh has no release 186 block")
	}
	install := sqlLines(block)
	release := sqlLines(readFile(t, "../scripts/updates/186.sh"))
	if strings.Join(install, "\n") != strings.Join(release, "\n") {
		t.Errorf("install.sh runs\n%s\nwant 186.sh's\n%s", strings.Join(install, "\n"), strings.Join(release, "\n"))
	}
	want := "CREATE TABLE IF NOT EXISTS face_scans (`hash` VARCHAR(64) NOT NULL, `made` DATETIME NOT NULL, PRIMARY KEY (`hash`)) ENGINE=InnoDB;"
	if len(release) != 1 || release[0] != want {
		t.Errorf("186.sh no longer makes what face_scans needs:\n%s", strings.Join(release, "\n"))
	}
	table := regexp.MustCompile("(?s)create table face_scans\n\\(.*?\n\\) engine=InnoDB;").FindString(readFile(t, "../db/db.sql"))
	if table == "" {
		t.Fatal("db.sql has no face_scans")
	}
	for _, part := range []string{"`hash` varchar(64) not null", "`made` datetime not null", "primary key (`hash`)"} {
		if !strings.Contains(table, part) {
			t.Errorf("db.sql's face_scans has no %s", part)
		}
	}
}

// Release 186's users loop reads the list strictly, as 185's: the database
// down stops it, and only an existing user's database is changed, after
// the primary.
func TestRelease186ReadsTheUsersStrictly(t *testing.T) {
	script := "../scripts/updates/186.sh"
	down := "ERROR 2002 (HY000): Can't connect to local server through socket '/run/mysqld/mysqld.sock' (2)"
	if r := runRelease(t, "186", script, "FAKE_USERS_ERROR="+down); r.rc != "2" {
		t.Errorf("the database down: run_release = %q, want 2\n%s", r.rc, r.output)
	}
	goodDB := "otc_0123456789abcdef0123456789abcdef"
	users := strings.Join([]string{goodDB, "--defaults-extra-file=/x", "otc_ffffffffffffffffffffffffffffffff"}, "\n")
	r := runRelease(t, "186", script, "FAKE_USERS="+users, "FAKE_DBS="+goodDB)
	if r.rc != "0" {
		t.Fatalf("run_release = %q, want 0\n%s", r.rc, r.output)
	}
	var sqlTo []string
	for _, call := range r.calls {
		if len(call) == 2 && call[1] == "<stdin>" {
			sqlTo = append(sqlTo, call[0])
		}
	}
	if want := "otc " + goodDB; strings.Join(sqlTo, " ") != want {
		t.Errorf("the SQL went to %v, want %s\n%s", sqlTo, want, r.output)
	}
}
