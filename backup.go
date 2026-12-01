// Backup and restore. A backup is one zip file holding everything Label Press saves in its data folder
// (designs, artwork, settings, the records of what was printed and picked up), except the Shopify
// connection: that file holds the store's secret key and stays on the computer it was set up on.
package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	backupMark  = "label-press-backup.json" // the file inside a zip that says it is a Label Press backup
	maxRestore  = 600 << 20                 // the largest backup file taken in
	maxUnpacked = 1 << 30                   // the most a backup may unpack to
)

// What may be inside a backup: saved records, and artwork.
var (
	backupDocRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}/[A-Za-z0-9_-]{1,80}\.json$`)
	backupArtRe = regexp.MustCompile(`^art/[A-Za-z0-9_-]{1,80}\.(png|jpg|webp|svg)$`)
)

func savedDir() string { return filepath.Join(dataDir, "data") }

// Writes a backup of everything saved, as a zip.
func writeBackup(w io.Writer) error {
	z := zip.NewWriter(w)
	mark, _ := json.Marshal(map[string]any{"app": "label-press", "backup": 1, "made": time.Now().UTC().Format(time.RFC3339)})
	f, err := z.Create(backupMark)
	if err != nil {
		return err
	}
	f.Write(mark)
	root := savedDir()
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return err
		}
		name, _ := filepath.Rel(root, path)
		name = filepath.ToSlash(name)
		if art := backupArtRe.MatchString(name); !art && (!backupDocRe.MatchString(name) || strings.HasPrefix(name, "art/")) {
			return nil // a half-written file, or something that is not Label Press's
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		f, err := z.Create(name)
		if err != nil {
			return err
		}
		_, err = f.Write(b)
		return err
	})
	if err != nil {
		return err
	}
	return z.Close()
}

// Replaces everything saved with what is in the backup at zipPath. The backup is unpacked and checked
// in full first; only then is it swapped in, and what was there before is kept beside it as
// data.before-restore until the next restore. Returns how many records each kind has.
func restoreBackup(zipPath string) (map[string]int, error) {
	notOurs := fail(400, "That file is not a Label Press backup. Choose the .zip file that Download a backup gave you.")
	z, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, notOurs
	}
	defer z.Close()
	marked := false
	for _, e := range z.File {
		if e.Name != backupMark {
			continue
		}
		r, err := e.Open()
		if err != nil {
			return nil, notOurs
		}
		var m struct{ App string }
		json.NewDecoder(io.LimitReader(r, 4096)).Decode(&m)
		r.Close()
		marked = m.App == "label-press"
	}
	if !marked {
		return nil, notOurs
	}

	fresh := filepath.Join(dataDir, "data.restoring")
	os.RemoveAll(fresh)
	defer os.RemoveAll(fresh)
	if err := os.MkdirAll(fresh, 0o755); err != nil {
		return nil, fail(500, "Could not write to the data folder.")
	}
	counts, room := map[string]int{}, int64(maxUnpacked)
	for _, e := range z.File {
		art := backupArtRe.MatchString(e.Name)
		if !art && (!backupDocRe.MatchString(e.Name) || strings.HasPrefix(e.Name, "art/")) {
			continue // the mark, folders, and anything a computer added when the zip was repacked
		}
		r, err := e.Open()
		if err != nil {
			return nil, fail(400, "The backup file is damaged and could not be read.")
		}
		b, err := io.ReadAll(io.LimitReader(r, room+1))
		r.Close()
		if err != nil {
			return nil, fail(400, "The backup file is damaged and could not be read.")
		}
		if room -= int64(len(b)); room < 0 {
			return nil, fail(413, "That backup is too large to restore.")
		}
		if !art && !json.Valid(b) {
			return nil, fail(400, "The backup file is damaged: %s cannot be read.", e.Name)
		}
		if err := writeAtomic(filepath.Join(fresh, filepath.FromSlash(e.Name)), b, 0o644); err != nil {
			return nil, fail(500, "Could not write to the data folder.")
		}
		counts[strings.SplitN(e.Name, "/", 2)[0]]++
	}

	old := filepath.Join(dataDir, "data.before-restore")
	os.RemoveAll(old)
	if err := os.Rename(savedDir(), old); err != nil && !os.IsNotExist(err) {
		return nil, fail(500, "Could not set the current data aside, so nothing was changed.")
	}
	if err := os.Rename(fresh, savedDir()); err != nil {
		os.Rename(old, savedDir()) // put things back as they were
		return nil, fail(500, "Could not put the backup in place, so nothing was changed.")
	}
	return counts, nil
}

// Takes a backup file sent by the page, keeps it on disk while it is checked, and restores from it.
func restoreUpload(body io.Reader) (map[string]int, error) {
	tmp := filepath.Join(dataDir, "restore-upload.tmp")
	defer os.Remove(tmp)
	f, err := os.Create(tmp)
	if err != nil {
		return nil, fail(500, "Could not write to the data folder.")
	}
	n, err := io.Copy(f, io.LimitReader(body, maxRestore+1))
	f.Close()
	if err != nil {
		return nil, fail(400, "The upload was interrupted.")
	}
	if n > maxRestore {
		return nil, fail(413, "That backup is too large to restore.")
	}
	return restoreBackup(tmp)
}

// The whole backup, built in memory so a failure is reported instead of sending half a file.
func backupBytes() ([]byte, error) {
	var buf bytes.Buffer
	if err := writeBackup(&buf); err != nil {
		return nil, fail(500, "Could not read the data folder to make a backup.")
	}
	return buf.Bytes(), nil
}
