package system

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnitP8ArchiveWriterPreservesExistingArchivesAndEnforcesResourceLimits(t *testing.T) {
	dir := t.TempDir()
	image := filepath.Join(dir, "image.db")
	if err := os.WriteFile(image, []byte("database bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "prior.zip")
	if err := os.WriteFile(archive, []byte("verified prior export"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := writeBackup(t.Context(), archive, image, nil); !errors.Is(err, os.ErrExist) ||
		string(mustRead(t, archive)) != "verified prior export" {
		t.Fatalf("repeated writer changed an existing archive: %v", err)
	}
	if _, err := writeBackup(t.Context(), filepath.Join(dir, "missing", "new.zip"), image, nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("writer fabricated a successful archive in an unavailable location: %v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	writer := &archiveWriter{zip: zip.NewWriter(io.Discard), seen: make(map[string]bool), total: maxBackupBytes - 1}
	defer writer.zip.Close()
	if err := writer.addFile(t.Context(), root, "image.db", "simo.db"); err == nil || !strings.Contains(err.Error(), "容量上限") {
		t.Fatalf("archive capacity guard accepted an entry that would exceed it: %v", err)
	}
	writer.total = 0
	writer.manifest.Files = make([]backupFile, maxBackupFiles)
	if err := writer.addFile(t.Context(), root, "image.db", "workspace/more.txt"); err == nil || !strings.Contains(err.Error(), "文件数") {
		t.Fatalf("archive file count guard accepted one extra file: %v", err)
	}
	writer.manifest.Files = nil
	if err := writer.add(t.Context(), filepath.Join(dir, "missing"), "image.db", "simo.db"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing image directory did not preserve its error: %v", err)
	}
}

func TestUnitP8ArchiveExtractionLeavesExistingEntriesAndReportsUnknownCompression(t *testing.T) {
	const body = "verified SQLite candidate bytes"
	fileHash := sha256.Sum256([]byte(body))
	item := backupFile{Path: "simo.db", Size: int64(len(body)), SHA256: hex.EncodeToString(fileHash[:])}
	build := func(method uint16) *zip.File {
		t.Helper()
		var raw bytes.Buffer
		writer := zip.NewWriter(&raw)
		if method != zip.Store {
			writer.RegisterCompressor(method, func(w io.Writer) (io.WriteCloser, error) { return &unitZipNoCompress{Writer: w}, nil })
		}
		header := &zip.FileHeader{Name: item.Path, Method: method}
		header.SetMode(0o600)
		part, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(part, body); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		archive, err := zip.NewReader(bytes.NewReader(raw.Bytes()), int64(raw.Len()))
		if err != nil || len(archive.File) != 1 {
			t.Fatalf("invalid compression fixture: %v", err)
		}
		return archive.File[0]
	}
	work := t.TempDir()
	if err := extractVerified(t.Context(), build(99), item, work); !errors.Is(err, zip.ErrAlgorithm) {
		t.Fatalf("unsupported compressed member was treated as verified: %v", err)
	}
	valid := build(zip.Store)
	target := filepath.Join(work, item.Path)
	if err := os.WriteFile(target, []byte("already present"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extractVerified(t.Context(), valid, item, work); !errors.Is(err, os.ErrExist) ||
		string(mustRead(t, target)) != "already present" {
		t.Fatalf("candidate extraction overwrote existing data: %v", err)
	}
	blocker := filepath.Join(work, "workspace")
	if err := os.WriteFile(blocker, []byte("existing file"), 0o600); err != nil {
		t.Fatal(err)
	}
	item.Path = "workspace/note.txt"
	if err := extractVerified(t.Context(), valid, item, work); err == nil ||
		string(mustRead(t, blocker)) != "existing file" {
		t.Fatalf("candidate extraction used a file as a directory: %v", err)
	}
}

func TestUnitP8ArchiveWriterRejectsConflictingDirectorySpellings(t *testing.T) {
	dir := t.TempDir()
	image := filepath.Join(dir, "image.db")
	if err := os.WriteFile(image, []byte("database snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Independent roots exercise archive naming on case-insensitive hosts.
	var roots []archiveRoot
	for _, name := range []struct{ directory, file string }{{"Reports", "budget.csv"}, {"reports", "spend.csv"}} {
		source := t.TempDir()
		if err := os.Mkdir(filepath.Join(source, name.directory), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, name.directory, name.file), []byte("portable content"), 0o600); err != nil {
			t.Fatal(err)
		}
		roots = append(roots, archiveRoot{"workspace", source})
	}
	if _, err := writeBackup(t.Context(), filepath.Join(dir, "bad.zip"), image, roots); !errors.Is(err, errArchivePathConflict) {
		t.Fatalf("archive writer accepted conflicting directory spellings: %v", err)
	}
	roots[1].name = "artifacts"
	if _, err := writeBackup(t.Context(), filepath.Join(dir, "good.zip"), image, roots); err != nil {
		t.Fatalf("archive writer rejected valid names in separate roots: %v", err)
	}
}

type unitZipNoCompress struct{ io.Writer }

func (*unitZipNoCompress) Close() error { return nil }
