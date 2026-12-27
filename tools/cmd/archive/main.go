// Command archive writes files into a .tar.gz or a .zip, so that the same files give the same bytes
// on every system: the archive holds them in the order given, by their base names, as files of
// nobody that all may read, with one time for all.
//
// Usage: archive OUT UNIX-TIME FILE...
//
// Exit codes:
//
//	0  the archive was written
//	2  it was not
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	exitWritten = 0
	exitFailed  = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	if err := write(args); err != nil {
		fmt.Fprintf(stderr, "archive: %v\n", err)
		return exitFailed
	}
	return exitWritten
}

// add adds a file with its content to an archive.
type add func(name string, mode fs.FileMode, content []byte) error

func write(args []string) (err error) {
	if len(args) < 3 {
		return errors.New("usage: archive OUT UNIX-TIME FILE")
	}
	out, files := args[0], args[2:]
	seconds, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil {
		return err
	}
	open := map[string]func(io.Writer, time.Time) (add, func() error){
		".gz": tarGz, ".zip": zipped,
	}[filepath.Ext(out)]
	if open == nil || filepath.Ext(out) == ".gz" && !strings.HasSuffix(out, ".tar.gz") {
		return fmt.Errorf("%s is neither a .tar.gz nor a .zip", out)
	}
	//nolint:gosec // G304, G302: the file that the caller names, which anyone may read.
	target, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, target.Close()) }()
	addFile, finish := open(target, time.Unix(seconds, 0).UTC())
	for _, path := range files {
		info, err := os.Stat(path) //nolint:gosec // G703: a file that the caller names.
		if err != nil {
			return err
		}
		content, err := os.ReadFile(path) //nolint:gosec // G304: a file that the caller names.
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if info.Mode()&0o100 != 0 {
			mode = 0o755
		}
		if err := addFile(filepath.Base(path), mode, content); err != nil {
			return err
		}
	}
	return finish()
}

func tarGz(target io.Writer, at time.Time) (add, func() error) {
	compressed := gzip.NewWriter(target)
	w := tar.NewWriter(compressed)
	return func(name string, mode fs.FileMode, content []byte) error {
			header := &tar.Header{
				Name: name, Mode: int64(mode), Size: int64(len(content)), ModTime: at,
			}
			if err := w.WriteHeader(header); err != nil {
				return err
			}
			_, err := w.Write(content)
			return err
		}, func() error {
			return errors.Join(w.Close(), compressed.Close())
		}
}

func zipped(target io.Writer, at time.Time) (add, func() error) {
	w := zip.NewWriter(target)
	return func(name string, mode fs.FileMode, content []byte) error {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: at}
		header.SetMode(mode)
		entry, err := w.CreateHeader(header)
		if err != nil {
			return err
		}
		_, err = entry.Write(content)
		return err
	}, w.Close
}
