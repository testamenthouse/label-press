package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Points Label Press at an empty data folder for one test.
func tempData(t *testing.T) string {
	old := dataDir
	dataDir = t.TempDir()
	t.Cleanup(func() { dataDir = old })
	return dataDir
}

func put(t *testing.T, name, body string) {
	if err := writeAtomic(filepath.Join(savedDir(), filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func saved(name string) string {
	b, _ := os.ReadFile(filepath.Join(savedDir(), filepath.FromSlash(name)))
	return string(b)
}

func zipOf(t *testing.T, files map[string]string) string {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range files {
		f, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(body))
	}
	z.Close()
	path := filepath.Join(t.TempDir(), "backup.zip")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBackupAndRestore(t *testing.T) {
	dir := tempData(t)
	put(t, "designs/d1.json", `{"name":"Colombia"}`)
	put(t, "config/main.json", `{"rules":[]}`)
	put(t, "printed/1001.json", `{"labels":2}`)
	put(t, "pickup/1002.json", `{"ready":1}`)
	put(t, "art/a1.png", "\x89PNG not really")
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"client_secret":"keep-me-out"}`), 0o600)
	os.WriteFile(filepath.Join(savedDir(), "designs", "d2.json.tmp"), []byte("half written"), 0o644)

	zipped, err := backupBytes()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(zipped, []byte("keep-me-out")) {
		t.Fatal("the Shopify connection must not be in a backup")
	}
	z, err := zip.NewReader(bytes.NewReader(zipped), int64(len(zipped)))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, f := range z.File {
		names = append(names, f.Name)
	}
	if got := strings.Join(names, " "); got != backupMark+" art/a1.png config/main.json designs/d1.json pickup/1002.json printed/1001.json" {
		t.Fatalf("backup holds: %s", got)
	}

	// Things change after the backup, then it is restored.
	put(t, "designs/d1.json", `{"name":"Changed"}`)
	put(t, "designs/d9.json", `{"name":"Made later"}`)
	os.Remove(filepath.Join(savedDir(), "art", "a1.png"))
	path := filepath.Join(t.TempDir(), "b.zip")
	os.WriteFile(path, zipped, 0o644)
	counts, err := restoreBackup(path)
	if err != nil {
		t.Fatal(err)
	}
	if counts["designs"] != 1 || counts["art"] != 1 || counts["config"] != 1 || counts["printed"] != 1 || counts["pickup"] != 1 {
		t.Fatalf("counts %v", counts)
	}
	if saved("designs/d1.json") != `{"name":"Colombia"}` || saved("designs/d9.json") != "" || saved("art/a1.png") != "\x89PNG not really" || saved("pickup/1002.json") != `{"ready":1}` {
		t.Fatal("the data folder does not match the backup")
	}
	// What was there before is kept beside it, and the Shopify connection is untouched.
	if b, _ := os.ReadFile(filepath.Join(dir, "data.before-restore", "designs", "d9.json")); string(b) != `{"name":"Made later"}` {
		t.Fatal("the data from before the restore should be kept")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "config.json")); !strings.Contains(string(b), "keep-me-out") {
		t.Fatal("restoring must leave the Shopify connection alone")
	}
	if _, err := os.Stat(filepath.Join(dir, "data.restoring")); err == nil {
		t.Fatal("the working folder should be cleaned up")
	}
}

func TestRestoreRefusesWhatIsNotABackup(t *testing.T) {
	tempData(t)
	put(t, "designs/d1.json", `{"name":"Mine"}`)
	mark := `{"app":"label-press","backup":1}`
	refused := map[string]string{
		"not a zip at all":        "",
		"a zip of something else": zipOf(t, map[string]string{"designs/d1.json": `{"name":"Theirs"}`}),
		"marked for another app":  zipOf(t, map[string]string{backupMark: `{"app":"other"}`, "designs/d1.json": `{}`}),
		"a damaged record":        zipOf(t, map[string]string{backupMark: mark, "designs/d1.json": `{"name":`}),
	}
	plain := filepath.Join(t.TempDir(), "notes.zip")
	os.WriteFile(plain, []byte("just some text"), 0o644)
	refused["not a zip at all"] = plain
	for name, path := range refused {
		if _, err := restoreBackup(path); err == nil {
			t.Errorf("%s: should be refused", name)
		}
		if saved("designs/d1.json") != `{"name":"Mine"}` {
			t.Fatalf("%s: a refused restore changed the data", name)
		}
	}

	// Names that try to climb out of the data folder, and files a computer adds when a zip is repacked, are left out.
	counts, err := restoreBackup(zipOf(t, map[string]string{
		backupMark: mark, "designs/ok.json": `{"name":"Fine"}`,
		"../escape.json": `{}`, "designs/../../up.json": `{}`, "/abs/x.json": `{}`, "a/b/c.json": `{}`,
		"__MACOSX/designs/._ok.json": "junk", ".DS_Store": "junk", "art/script.html": "<script>", "art/a.json": `{}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if counts["designs"] != 1 || len(counts) != 1 || saved("designs/ok.json") != `{"name":"Fine"}` {
		t.Fatalf("only the one good record should be restored, got %v", counts)
	}
	for _, stray := range []string{filepath.Join(dataDir, "escape.json"), filepath.Join(dataDir, "..", "up.json"), filepath.Join(savedDir(), "art", "script.html"), filepath.Join(savedDir(), "art", "a.json")} {
		if _, err := os.Stat(stray); err == nil {
			t.Errorf("%s should not have been written", stray)
		}
	}
}
