package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupPersistsOnlyPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	writeFixture(t, path, []byte("private"))
	config := filepath.Join(dir, "config", "target.txt")
	got, err := setup(bufio.NewReader(strings.NewReader(`"`+path+"\"\n")), config)
	if err != nil || string(contents(t, config)) != got {
		t.Fatalf("setup did not persist path: %q, %v", got, err)
	}
	original, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := os.Stat(got)
	if err != nil || !os.SameFile(original, selected) {
		t.Fatalf("setup selected a different file: %v", err)
	}
	if _, err := setup(bufio.NewReader(strings.NewReader("missing\n")), config); err == nil {
		t.Fatal("setup accepted invalid path")
	}
	if string(contents(t, config)) != got {
		t.Fatal("failed setup changed saved path")
	}
}

func TestSetupKeepsSignificantWhitespace(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config", "target.txt")
	neighbor := filepath.Join(dir, "notes")
	path := neighbor + "\u00a0"
	writeFixture(t, neighbor, []byte("other file"))
	writeFixture(t, path, []byte("selected"))
	for _, line := range []string{path + "\n", `"` + path + "\"\r\n"} {
		got, err := setup(bufio.NewReader(strings.NewReader(line)), config)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := cleanPath(string(contents(t, config)))
		if err != nil || saved != got || string(contents(t, saved)) != "selected" {
			t.Fatalf("setup selected %q, reloaded %q: %v", got, saved, err)
		}
	}
}

func TestMenuRejectsMislabeledFilesBeforePassphrase(t *testing.T) {
	dir := t.TempDir()
	for _, file := range []struct {
		name string
		data string
	}{
		{"report.age", "ordinary text"},
		{"report.AgE", ""},
		{"report.txt", ageHeader},
	} {
		path := filepath.Join(dir, file.name)
		writeFixture(t, path, []byte(file.data))
		if state := status(path); state.checkAction(true) == nil || state.checkAction(false) == nil {
			t.Errorf("%s unexpectedly allowed an operation with state %q", file.name, state)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMenuStatesAndMovedVault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	if state := status(""); state != "No file selected" || state.checkAction(true) == nil {
		t.Fatal("empty state wrong")
	}
	if state := status(path); state != unavailable || state.checkAction(true) == nil || state.checkAction(false) == nil {
		t.Fatal("missing file allowed")
	}
	writeFixture(t, path, []byte("plain"))
	if state := status(path); state != "Unlocked" || state.checkAction(true) != nil || state.checkAction(false) == nil {
		t.Fatal("unlocked state wrong")
	}
	writeFixture(t, path+".age", []byte(ageHeader))
	for _, target := range []string{path, path + ".age"} {
		state := status(target)
		if !strings.HasPrefix(string(state), "Both copies") || state.checkAction(true) == nil || state.checkAction(false) == nil {
			t.Fatal("conflict state hidden or allowed")
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{path, path + ".age"} {
		state := status(target)
		if state != "Locked" || state.checkAction(false) != nil || state.checkAction(true) == nil {
			t.Fatal("locked or moved vault state wrong")
		}
	}
}

func TestSetupRejectsDirectorySyntaxForAFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	writeFixture(t, path, []byte("selected"))
	config := filepath.Join(dir, "target.txt")
	writeFixture(t, config, []byte("previous"))
	for _, input := range []string{path + string(os.PathSeparator), `"` + path + `/"`, path + "/.", path + "/missing/.."} {
		if _, err := setup(bufio.NewReader(strings.NewReader(input+"\n")), config); err == nil {
			t.Errorf("accepted directory syntax in %q", input)
		}
		if string(contents(t, config)) != "previous" {
			t.Fatal("invalid selection changed the saved target")
		}
	}
}
