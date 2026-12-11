package system

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"simo/internal/platform/sqlite"
)

const (
	backupFormat   = 1
	maxBackupBytes = 4 << 30
	maxBackupFiles = 48_000
	maxManifest    = 16 << 20
)

var errArchivePathConflict = errors.New("备份中的路径在其他操作系统上会合并或冲突")

type backupSummary struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	CreatedAt int64  `json:"createdAt,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	identity  string
}

type backupFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type backupManifest struct {
	Format    int          `json:"format"`
	CreatedAt int64        `json:"createdAt"`
	Version   string       `json:"version"`
	Files     []backupFile `json:"files"`
	identity  string
}

type archiveRoot struct {
	name string
	path string
}

type archiveWriter struct {
	zip      *zip.Writer
	manifest backupManifest
	total    int64
	seen     map[string]bool
}

func writeBackup(ctx context.Context, target, dbImage string, roots []archiveRoot) (int64, error) {
	file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	arch := archiveWriter{
		zip: zip.NewWriter(file), manifest: backupManifest{Format: backupFormat, CreatedAt: time.Now().UnixMilli(), Version: Version},
		seen: make(map[string]bool),
	}
	addErr := arch.addSources(ctx, dbImage, roots)
	zipErr := arch.zip.Close()
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(addErr, zipErr, syncErr, closeErr); err != nil {
		return 0, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func (a *archiveWriter) addSources(ctx context.Context, dbImage string, roots []archiveRoot) error {
	if err := a.add(ctx, filepath.Dir(dbImage), filepath.Base(dbImage), "simo.db"); err != nil {
		return err
	}
	for _, root := range roots {
		if err := a.addTree(ctx, root); err != nil {
			return err
		}
	}
	if err := checkArchivePaths(a.manifest.Files); err != nil {
		return err
	}
	sort.Slice(a.manifest.Files, func(i, j int) bool { return a.manifest.Files[i].Path < a.manifest.Files[j].Path })
	raw, err := json.Marshal(a.manifest)
	if err != nil {
		return err
	}
	if len(raw) > maxManifest {
		return errors.New("备份文件清单超过大小上限")
	}
	entry, err := a.zip.Create("manifest.json")
	if err != nil {
		return err
	}
	_, err = entry.Write(raw)
	return err
}

func (a *archiveWriter) addTree(ctx context.Context, source archiveRoot) error {
	info, err := os.Lstat(source.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("备份目录 %s 必须为普通目录", source.name)
	}
	root, err := os.OpenRoot(source.path)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(rel string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		return a.addFile(ctx, root, filepath.FromSlash(rel), source.name+"/"+rel)
	})
}

func (a *archiveWriter) add(ctx context.Context, dir, rel, name string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return a.addFile(ctx, root, rel, name)
}

func (a *archiveWriter) addFile(ctx context.Context, root *os.Root, rel, name string) error {
	key := strings.ToLower(name)
	if !validArchiveName(name) || a.seen[key] {
		return fmt.Errorf("备份包含无法跨平台使用的路径 %q", name)
	}
	a.seen[key] = true
	info, err := root.Lstat(rel)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("备份只接受普通文件，无法读取 %q", name)
	}
	if info.Size() > maxBackupBytes-a.total || len(a.manifest.Files) >= maxBackupFiles {
		return errors.New("备份超过文件数或数据容量上限")
	}
	file, err := root.Open(rel)
	if err != nil {
		return err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) {
		return fmt.Errorf("备份时文件 %q 已替换，请重试", name)
	}
	header := &zip.FileHeader{Name: name, Method: zip.Deflate}
	header.SetMode(info.Mode().Perm())
	entry, err := a.zip.CreateHeader(header)
	if err != nil {
		return err
	}
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(entry, hash), contextReader{ctx, io.LimitReader(file, info.Size()+1)})
	if err != nil {
		return err
	}
	after, err := root.Lstat(rel)
	if err != nil {
		return err
	}
	if size != info.Size() || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) || !os.SameFile(info, after) {
		return fmt.Errorf("备份时文件 %q 已修改，请重试", name)
	}
	a.total += size
	a.manifest.Files = append(a.manifest.Files, backupFile{Path: name, Size: size, SHA256: hex.EncodeToString(hash.Sum(nil))})
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func validArchiveName(name string) bool {
	if name == "simo.db" {
		return true
	}
	if !utf8.ValidString(name) || len(name) > 2048 || path.Clean(name) != name || strings.ContainsAny(name, `\:<>"|?*`) {
		return false
	}
	parts := strings.Split(name, "/")
	if len(parts) < 2 || parts[0] != "workspace" && parts[0] != "artifacts" && parts[0] != "skills" {
		return false
	}
	for _, segment := range parts[1:] {
		if segment == "" || segment == "." || segment == ".." || strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, " ") {
			return false
		}
		for _, c := range segment {
			if c < 32 || c == 127 {
				return false
			}
		}
		base, _, _ := strings.Cut(strings.ToUpper(segment), ".")
		switch base {
		case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
			"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9", "COM¹", "COM²", "COM³", "LPT¹", "LPT²", "LPT³":
			return false
		}
	}
	return true
}

func checkArchivePaths(files []backupFile) error {
	type archivePath struct{ original, key string }
	paths := make([]archivePath, 0, len(files))
	for _, file := range files {
		// Sort a directory and its descendants together. A slash normally sorts
		// after some valid filename characters, such as the dash in "team-old".
		key := strings.ReplaceAll(strings.ToLower(file.Path), "/", "\x00")
		paths = append(paths, archivePath{file.Path, key})
	}
	sort.Slice(paths, func(i, j int) bool { return paths[i].key < paths[j].key })
	for i := 1; i < len(paths); i++ {
		if archivePathsConflict(paths[i-1].original, paths[i].original) {
			return errArchivePathConflict
		}
	}
	return nil
}

func archivePathsConflict(first, second string) bool {
	for {
		left, leftRest, leftDir := strings.Cut(first, "/")
		right, rightRest, rightDir := strings.Cut(second, "/")
		if strings.ToLower(left) != strings.ToLower(right) {
			return false
		}
		if left != right || !leftDir || !rightDir {
			return true
		}
		first, second = leftRest, rightRest
	}
}

func readBackupManifest(arch *zip.ReadCloser) (backupManifest, error) {
	var manifest backupManifest
	if len(arch.File) == 0 || len(arch.File) > maxBackupFiles+1 {
		return manifest, errors.New("无效的备份文件数量")
	}
	for _, file := range arch.File {
		if file.Name != "manifest.json" {
			continue
		}
		if !file.Mode().IsRegular() || file.UncompressedSize64 > maxManifest {
			return manifest, errors.New("无效的备份清单")
		}
		body, err := file.Open()
		if err != nil {
			return manifest, err
		}
		raw, err := io.ReadAll(io.LimitReader(body, maxManifest+1))
		_ = body.Close()
		if err != nil {
			return manifest, err
		}
		if len(raw) > maxManifest || json.Unmarshal(raw, &manifest) != nil || manifest.Format != backupFormat ||
			manifest.CreatedAt <= 0 || len(manifest.Files) != len(arch.File)-1 {
			return manifest, errors.New("备份格式或清单不兼容")
		}
		digest := sha256.Sum256(raw)
		manifest.identity = hex.EncodeToString(digest[:])
		return manifest, nil
	}
	return manifest, errors.New("备份缺少清单")
}

func verifyBackup(ctx context.Context, archive, into string) (string, error) {
	arch, err := zip.OpenReader(archive)
	if err != nil {
		return "", err
	}
	defer arch.Close()
	manifest, err := readBackupManifest(arch)
	if err != nil {
		return "", err
	}
	expected := make(map[string]backupFile, len(manifest.Files))
	var total int64
	for _, item := range manifest.Files {
		key := strings.ToLower(item.Path)
		digest, hashErr := hex.DecodeString(item.SHA256)
		if !validArchiveName(item.Path) || expected[key].Path != "" || item.Size < 0 ||
			item.Size > maxBackupBytes-total || hashErr != nil || len(digest) != sha256.Size {
			return "", errors.New("备份清单含重复或无效路径、大小或校验值")
		}
		expected[key] = item
		total += item.Size
	}
	if expected["simo.db"].Path != "simo.db" {
		return "", errors.New("备份缺少 SQLite 快照")
	}
	if err := checkArchivePaths(manifest.Files); err != nil {
		return "", err
	}
	skippedManifest := false
	for _, file := range arch.File {
		if file.Name == "manifest.json" && !skippedManifest {
			skippedManifest = true
			continue
		}
		key := strings.ToLower(file.Name)
		item, found := expected[key]
		if !found || item.Path != file.Name || !file.Mode().IsRegular() || uint64(item.Size) != file.UncompressedSize64 {
			return "", errors.New("备份内容与清单不符")
		}
		delete(expected, key)
		if err := extractVerified(ctx, file, item, into); err != nil {
			return "", err
		}
	}
	if err := sqlite.VerifySnapshot(ctx, filepath.Join(into, "simo.db")); err != nil {
		return "", err
	}
	return manifest.identity, nil
}

func extractVerified(ctx context.Context, file *zip.File, item backupFile, into string) error {
	entry, err := file.Open()
	if err != nil {
		return err
	}
	defer entry.Close()
	target := filepath.Join(into, filepath.FromSlash(item.Path))
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	mode := file.Mode().Perm() & 0o700
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode|0o600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(out, hash), contextReader{ctx, io.LimitReader(entry, item.Size+1)})
	closeErr := out.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return err
	}
	if size != item.Size || hex.EncodeToString(hash.Sum(nil)) != item.SHA256 {
		return fmt.Errorf("备份内文件 %q 校验失败", item.Path)
	}
	return nil
}
