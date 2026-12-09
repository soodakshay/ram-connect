package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
)

// serviceWorkerFile is the worker (web/sw.js) that keeps the app's files
// for when the server can't be reached. It isn't part of what it keeps:
// the browser fetches it itself to look for a new version.
const serviceWorkerFile = "sw.js"

// appShell is the list of the PWA's own files the service worker keeps.
// The version is a hash of their names and contents, so every build that
// changes a file gets a new cache, and the files in it always belong
// together.
type appShell struct {
	Version string   `json:"version"`
	Files   []string `json:"files"`
}

// appShellAPI answers the service worker. The list holds only file names
// that are the same for everyone, so it needs no device cookie.
type appShellAPI struct {
	shell appShell
	err   error
}

func newAppShellAPI(webFiles fs.FS, logger *slog.Logger) appShellAPI {
	shell, err := readAppShell(webFiles)
	if err != nil {
		logger.Warn("The app's files couldn't be listed, so it won't work offline", "error", err)
	}
	return appShellAPI{shell: shell, err: err}
}

func (a appShellAPI) list(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-cache")
	if a.err != nil {
		writeError(writer, http.StatusServiceUnavailable, "app_shell_unavailable")
		return
	}
	writeJSON(writer, http.StatusOK, a.shell)
}

// readAppShell lists the files at the top of the web files, as the paths
// the browser asks for. index.html is served at "/", and a request for
// "/index.html" is redirected there, so "/" is the one kept.
func readAppShell(webFiles fs.FS) (appShell, error) {
	entries, err := fs.ReadDir(webFiles, ".")
	if err != nil {
		return appShell{}, fmt.Errorf("listing the app's files: %w", err)
	}

	contents := sha256.New()
	shell := appShell{Files: []string{}}
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == serviceWorkerFile {
			continue
		}
		data, err := fs.ReadFile(webFiles, entry.Name())
		if err != nil {
			return appShell{}, fmt.Errorf("reading %s: %w", entry.Name(), err)
		}
		addToVersion(contents, entry.Name(), data)
		shell.Files = append(shell.Files, pathOf(entry.Name()))
	}
	shell.Version = hex.EncodeToString(contents.Sum(nil))[:16]
	return shell, nil
}

// addToVersion feeds one file into the version hash. The name and a
// separator go in too, so renaming a file changes the version.
func addToVersion(contents io.Writer, name string, data []byte) {
	_, _ = contents.Write([]byte(name))
	_, _ = contents.Write([]byte{0})
	_, _ = contents.Write(data)
	_, _ = contents.Write([]byte{0})
}

func pathOf(name string) string {
	if name == "index.html" {
		return "/"
	}
	return "/" + name
}

// noCache makes the browser check with the server every time, which the
// service worker's own file needs so a new version is noticed.
func noCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(writer, request)
	})
}
