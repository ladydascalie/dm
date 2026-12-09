package sin

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadSettings(t *testing.T) {
	dir := t.TempDir()
	if fs, err := readSettings(dir); err != nil || fs.Model != "" || fs.Budget != nil {
		t.Fatalf("missing file = %+v, %v", fs, err)
	}

	body := `{"model":"someone/else","budget":1500}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	fs, err := readSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fs.Model != "someone/else" || fs.Budget == nil || *fs.Budget != 1500 {
		t.Fatalf("settings = %+v", fs)
	}

	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readSettings(dir); err == nil {
		t.Fatal("a broken config file was accepted")
	}
}
