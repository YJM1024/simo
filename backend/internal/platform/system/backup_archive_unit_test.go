package system

import (
	"archive/zip"
	"bytes"
	"context"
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

func TestUnitP8IncompleteBackupNeverPublishesAnArchive(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	dir, err := ensureBackupDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		snapshot func(string, func() error) error
	}{
		{"snapshot no longer exists", func(_ string, consume func() error) error {
			return consume()
		}},
		{"completed ZIP disappears before publication", func(image string, consume func() error) error {
			if err := os.WriteFile(image, []byte("fixture image"), 0o600); err != nil {
				return err
			}
			if err := consume(); err != nil {
				return err
			}
			return os.Remove(filepath.Join(filepath.Dir(image), "backup.zip"))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			out, err := makeBackup(t.Context(), cfg, dir, "manual", test.snapshot)
			if !errors.Is(err, os.ErrNotExist) || out.ID != "" || out.Available {
				t.Fatalf("incomplete archive looked published: %+v (%v)", out, err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatalf("failed attempt left private staging files: %v (%v)", entries, err)
			}
		})
	}
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	if out, err := makeBackup(cancelled, cfg, dir, "manual", func(image string, consume func() error) error {
		if err := os.WriteFile(image, []byte("fixture image"), 0o600); err != nil {
			return err
		}
		return consume()
	}); !errors.Is(err, context.Canceled) || out.Available {
		t.Fatalf("cancelled staging published an incomplete file: %+v (%v)", out, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("cancelled attempt left private staging files: %v (%v)", entries, err)
	}
}

func TestUnitP8ArchiveManifestStorageErrorsKeepItsAvailabilityFalse(t *testing.T) {
	const manifest = `{"format":1,"createdAt":1,"files":[]}`
	for _, test := range []struct {
		name, entry, body  string
		method             uint16
		uncompressedLength uint64
		cause              string
	}{
		{"no entries", "", "", zip.Store, 0, "无效的备份文件数量"},
		{"manifest missing", "readme.txt", "", zip.Store, 0, "备份缺少清单"},
		{"manifest too large", "manifest.json", "", zip.Store, maxManifest + 1, "无效的备份清单"},
		{"unsupported manifest compression", "manifest.json", manifest, 99, uint64(len(manifest)), "unsupported compression"},
		{"manifest checksum mismatch", "manifest.json", manifest, zip.Store, uint64(len(manifest)), "checksum error"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			const id = "manual-0123456789abcdef01234567"
			file, err := os.Create(filepath.Join(dir, id+".zip"))
			if err != nil {
				t.Fatal(err)
			}
			archive := zip.NewWriter(file)
			if test.entry != "" {
				entry, err := archive.CreateRaw(&zip.FileHeader{Name: test.entry, Method: test.method, CRC32: 1,
					UncompressedSize64: test.uncompressedLength, CompressedSize64: uint64(len(test.body))})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(entry, test.body); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(archive.Close(), file.Close()); err != nil {
				t.Fatal(err)
			}
			out, err := archiveMetadata(dir, id)
			if err == nil || !strings.Contains(err.Error(), test.cause) || out.Available || out.ID != "" {
				t.Fatalf("invalid manifest looked available: %+v (%v)", out, err)
			}
		})
	}
}

type unitZipNoCompress struct{ io.Writer }

func (*unitZipNoCompress) Close() error { return nil }
