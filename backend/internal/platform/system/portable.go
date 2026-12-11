package system

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"simo/internal/platform/httpserver"
)

var releaseVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type packageInfo struct {
	Version     string `json:"version"`
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	Available   bool   `json:"available"`
	Filename    string `json:"filename,omitempty"`
	DownloadURL string `json:"downloadUrl,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

func portableInfo() (packageInfo, string) {
	result := packageInfo{Version: Version, OS: runtime.GOOS, Arch: runtime.GOARCH}
	binary, err := os.Executable()
	if err != nil || !releaseVersion.MatchString(Version) {
		result.Reason = "无法识别本机程序版本或路径"
		return result, ""
	}
	info, err := os.Stat(binary)
	if err != nil || !info.Mode().IsRegular() {
		result.Reason = "本机程序文件不可读取"
		return result, ""
	}
	result.Available = true
	result.Filename = "simo-" + Version + "-" + result.OS + "-" + result.Arch + ".zip"
	result.DownloadURL = "/api/system/package/download"
	return result, binary
}

func (s *Service) registerPortable(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/system/package", httpserver.RequireOperator(s.packageInfo))
	mux.HandleFunc("GET /api/system/package/download", httpserver.RequireOperator(s.downloadPortable))
}

func (s *Service) packageInfo(w http.ResponseWriter, _ *http.Request) {
	source := s.portableSource
	if source == nil {
		source = portableInfo
	}
	info, _ := source()
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "package": info})
}

func (s *Service) downloadPortable(w http.ResponseWriter, r *http.Request) {
	source := s.portableSource
	if source == nil {
		source = portableInfo
	}
	info, executable := source()
	if !info.Available {
		httpserver.WriteErrorCode(w, http.StatusServiceUnavailable, "package_unavailable", info.Reason)
		return
	}
	if !s.mu.TryLock() {
		httpserver.WriteErrorCode(w, http.StatusConflict, "package_busy", "另一个维护操作正在进行")
		return
	}
	defer s.mu.Unlock()
	out, err := os.CreateTemp("", "simo-portable-*.zip")
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "无法准备便携包")
		return
	}
	defer os.Remove(out.Name())
	defer out.Close()
	write := s.writePortable
	if write == nil {
		write = writePortableZip
	}
	if err := write(r.Context(), out, info, executable); err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "生成便携包失败")
		return
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "无法读取便携包")
		return
	}
	stat, err := out.Stat()
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "无法读取便携包信息")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", info.Filename))
	http.ServeContent(w, r, info.Filename, stat.ModTime(), out)
}

type packageManifest struct {
	Version   string       `json:"version"`
	OS        string       `json:"os"`
	Arch      string       `json:"arch"`
	ExeSHA256 string       `json:"exeSha256"`
	Files     []backupFile `json:"files"`
}

func writePortableZip(ctx context.Context, output io.Writer, info packageInfo, executable string) error {
	binary, err := os.Open(filepath.Clean(executable))
	if err != nil {
		return err
	}
	defer binary.Close()
	arch := zip.NewWriter(output)
	defer func() { _ = arch.Close() }()
	binaryName := "simo"
	if info.OS == "windows" {
		binaryName += ".exe"
	}
	executableEntry := &zip.FileHeader{Name: binaryName, Method: zip.Store}
	executableEntry.SetMode(0o755)
	target, err := arch.CreateHeader(executableEntry)
	if err != nil {
		return err
	}
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(target, hash), contextReader{ctx, binary})
	if err != nil {
		return err
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	manifest := packageManifest{Version: info.Version, OS: info.OS, Arch: info.Arch,
		ExeSHA256: digest, Files: []backupFile{{Path: binaryName, Size: size, SHA256: digest}}}

	launchers := []struct {
		name, content string
	}{
		{"start.sh", portableShell},
		{"README.txt", portableHelp},
		{"config.example.json", "{\"llm\":\"mock\"}\n"},
	}
	if info.OS == "windows" {
		launchers[0] = struct{ name, content string }{"start.cmd", portableCmd}
	}
	for _, item := range launchers {
		header := &zip.FileHeader{Name: item.name, Method: zip.Deflate}
		mode := os.FileMode(0o644)
		if strings.HasPrefix(item.name, "start.") {
			mode = 0o755
		}
		header.SetMode(mode)
		entry, err := arch.CreateHeader(header)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(entry, item.content); err != nil {
			return err
		}
		sum := sha256.Sum256([]byte(item.content))
		manifest.Files = append(manifest.Files, backupFile{Path: item.name, Size: int64(len(item.content)), SHA256: hex.EncodeToString(sum[:])})
	}
	entry, err := arch.Create("manifest.json")
	if err != nil {
		return err
	}
	if err := json.NewEncoder(entry).Encode(manifest); err != nil {
		return err
	}
	return arch.Close()
}

const portableShell = `#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
export SIMO_HOME="${SIMO_HOME:-$root/data}"
mkdir -p "$SIMO_HOME"
if [ ! -f "$SIMO_HOME/config.local.json" ] && [ -z "${DEEPSEEK_API_KEY:-}${SIMO_API_KEY:-}" ]; then
  (set -C; cp -n "$root/config.example.json" "$SIMO_HOME/config.local.json") || :
fi
exec "$root/simo" serve "$@"
`

const portableCmd = `@echo off
setlocal
if not defined SIMO_HOME set "SIMO_HOME=%~dp0data"
if not exist "%SIMO_HOME%" mkdir "%SIMO_HOME%"
if not exist "%SIMO_HOME%\config.local.json" if not defined DEEPSEEK_API_KEY if not defined SIMO_API_KEY copy /-Y "%~dp0config.example.json" "%SIMO_HOME%\config.local.json" < nul > nul
"%~dp0simo.exe" serve %*
`

const portableHelp = `Simo portable release

Extract all files to a new directory. Run start.cmd on Windows or ./start.sh
on macOS or Linux. Open http://127.0.0.1:8787 in your browser.

By default the launcher uses data/ next to the application. Set SIMO_HOME
to point to another data directory. On a fresh installation without credentials
the launcher writes a mock-mode configuration. To use a provisioned provider,
configure your local credentials and select the model in Settings.

On Windows the downloaded ZIP also works with the trusted deployment scripts
supplied with your Simo release. Pass it to deploy\install.ps1 -Package for a
fresh install or deploy\upgrade.ps1 -Package for an upgrade. The previous
version and its data backup are available through deploy\upgrade.ps1 -Rollback.

For an offline upgrade, first create a backup from Settings. Stop Simo, extract
the new release separately, then start it with the same SIMO_HOME. The previous
binary remains in its previous directory. Keep the verified data backup with
the old binary when rolling back a schema upgrade.

manifest.json lists the platform, release version and SHA-256 of every file.
`
