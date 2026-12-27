package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	program = "a program"
	text    = "a text"
)

// makeFiles writes a program and a text in a new directory, with times that differ in each.
func makeFiles(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	files := []string{filepath.Join(dir, "program"), filepath.Join(dir, "TEXT.md")}
	err := os.WriteFile(files[0], []byte(program), 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files[1], []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return files
}

// archive runs the command and returns the archive that it wrote.
func archive(t *testing.T, name string, files ...string) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), name)
	var stderr bytes.Buffer
	if code := run(append([]string{out, "1700000001"}, files...), &stderr); code != exitWritten {
		t.Fatalf("exit code %d: %s", code, stderr.String())
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// entry is what an archive says of a file.
type entry struct {
	name, content string
	mode          int64
	time          int64
}

var want = []entry{
	{"program", program, 0o755, 1700000001},
	{"TEXT.md", text, 0o644, 1700000001},
}

func check(t *testing.T, got []entry) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("the archive holds %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("the archive holds %+v, want %+v", got[i], want[i])
		}
	}
}

func readAll(t *testing.T, r io.Reader) string {
	t.Helper()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTar(t *testing.T) {
	unzipped, err := gzip.NewReader(bytes.NewReader(
		archive(t, "a.tar.gz", makeFiles(t)...)))
	if err != nil {
		t.Fatal(err)
	}
	var got []entry
	for r := tar.NewReader(unzipped); ; {
		header, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Uid != 0 || header.Gid != 0 || header.Uname != "" || header.Gname != "" {
			t.Errorf("%s belongs to %+v", header.Name, header)
		}
		got = append(got, entry{header.Name, readAll(t, r), header.Mode, header.ModTime.Unix()})
	}
	check(t, got)
}

func TestZip(t *testing.T) {
	data := archive(t, "a.zip", makeFiles(t)...)
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var got []entry
	for _, f := range r.File {
		content, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, entry{
			f.Name, readAll(t, content), int64(f.Mode().Perm()), f.Modified.Unix(),
		})
	}
	check(t, got)
}

// TestSameBytes: other times of the files and another time zone change nothing.
func TestSameBytes(t *testing.T) {
	for _, name := range []string{"a.tar.gz", "a.zip"} {
		first := archive(t, name, makeFiles(t)...)
		files := makeFiles(t)
		for _, file := range files {
			if err := os.Chtimes(file, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
				t.Fatal(err)
			}
		}
		local := time.Local //nolint:gosmopolitan // the zone of the computer must not count.
		time.Local = time.FixedZone("test", 3600)
		second := archive(t, name, files...)
		time.Local = local
		if !bytes.Equal(first, second) {
			t.Errorf("%s differs for the same files", name)
		}
	}
}

func TestRefuses(t *testing.T) {
	files := makeFiles(t)
	existing := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(existing, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, args := range map[string][]string{
		"no file":             {filepath.Join(dir, "1.zip"), "1"},
		"no time":             {filepath.Join(dir, "2.zip"), "now", files[0]},
		"another format":      {filepath.Join(dir, "3.rar"), "1", files[0]},
		"a missing file":      {filepath.Join(dir, "4.zip"), "1", filepath.Join(dir, "missing")},
		"a directory":         {filepath.Join(dir, "5.zip"), "1", dir},
		"an existing archive": {existing, "1", files[0]},
	} {
		var stderr bytes.Buffer
		if code := run(args, &stderr); code != exitFailed ||
			!strings.HasPrefix(stderr.String(), "archive: ") {
			t.Errorf("%s: exit code %d, %q", name, code, stderr.String())
		}
	}
	if data, err := os.ReadFile(existing); err != nil ||
		string(data) != "before" {
		t.Errorf("the existing archive now holds %q, %v", data, err)
	}
}
