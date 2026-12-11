package server_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing/fstest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/server"
	"ram-connect/internal/store"
)

// filesThatWontList stand in for web files that can't be read at all.
type filesThatWontList struct{}

func (filesThatWontList) Open(string) (fs.File, error) {
	return nil, errors.New("fake disk trouble")
}

// fileThatWontRead lists fine but one file can't be read.
type fileThatWontRead struct {
	fstest.MapFS
}

func (files fileThatWontRead) ReadFile(name string) ([]byte, error) {
	if name == "app.js" {
		return nil, errors.New("fake disk trouble")
	}
	return files.MapFS.ReadFile(name)
}

type appShellAnswer struct {
	Version string   `json:"version"`
	Files   []string `json:"files"`
}

var _ = Describe("The app's own files, for working offline", func() {
	var logs *bytes.Buffer

	BeforeEach(func() {
		logs = &bytes.Buffer{}
	})

	serve := func(webFiles fs.FS, path string) *httptest.ResponseRecorder {
		handler := server.New(&fakeRamSession{}, &fakeTruck{}, &fakeDeviceStore{Memory: store.NewMemory()},
			nil, webFiles, slog.New(slog.NewTextHandler(logs, nil)))
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		return recorder
	}

	shellOf := func(webFiles fs.FS) appShellAnswer {
		recorder := serve(webFiles, "/app-shell.json")
		Expect(recorder.Code).To(Equal(http.StatusOK))
		var shell appShellAnswer
		Expect(json.Unmarshal(recorder.Body.Bytes(), &shell)).To(Succeed())
		return shell
	}

	appFiles := func() fstest.MapFS {
		return fstest.MapFS{
			"index.html":    {Data: []byte("<h1>ram-connect</h1>")},
			"app.js":        {Data: []byte("console.log('hi')")},
			"app.css":       {Data: []byte("body {}")},
			"sw.js":         {Data: []byte("// the worker")},
			"icons/big.png": {Data: []byte("not really a picture")},
		}
	}

	It("lists them as the paths the browser asks for, with the page at /", func() {
		shell := shellOf(appFiles())

		Expect(shell.Files).To(Equal([]string{"/app.css", "/app.js", "/"}))
		Expect(shell.Version).To(HaveLen(16))
	})

	It("leaves out the worker itself and anything in a folder", func() {
		Expect(shellOf(appFiles()).Files).NotTo(ContainElements("/sw.js", "/icons/big.png", "/icons"))
	})

	It("is open to any browser, since the names are the same for everyone, and never kept stale", func() {
		recorder := serve(appFiles(), "/app-shell.json")

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(recorder.Header().Get("Cache-Control")).To(Equal("no-cache"))
		Expect(recorder.Header().Get("Content-Type")).To(Equal("application/json"))
		Expect(recorder.Header().Get("Content-Security-Policy")).To(ContainSubstring("default-src 'self'"))
	})

	It("keeps its version while the files stay the same", func() {
		Expect(shellOf(appFiles()).Version).To(Equal(shellOf(appFiles()).Version))
	})

	It("gets a new version when a file changes", func() {
		changed := appFiles()
		changed["app.js"] = &fstest.MapFile{Data: []byte("console.log('bye')")}

		Expect(shellOf(changed).Version).NotTo(Equal(shellOf(appFiles()).Version))
	})

	It("gets a new version when a file is renamed", func() {
		renamed := appFiles()
		renamed["main.js"] = renamed["app.js"]
		delete(renamed, "app.js")

		Expect(shellOf(renamed).Version).NotTo(Equal(shellOf(appFiles()).Version))
	})

	It("says the list is unavailable, and logs it, when the files can't be listed", func() {
		recorder := serve(filesThatWontList{}, "/app-shell.json")

		Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "app_shell_unavailable"}`))
		Expect(logs.String()).To(ContainSubstring("won't work offline"))
		Expect(logs.String()).To(ContainSubstring("listing the app's files"))
	})

	It("says the list is unavailable when one file can't be read", func() {
		recorder := serve(fileThatWontRead{MapFS: appFiles()}, "/app-shell.json")

		Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(logs.String()).To(ContainSubstring("reading app.js"))
	})

	It("serves the worker so the browser always checks for a new one", func() {
		recorder := serve(appFiles(), "/sw.js")

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(recorder.Body.String()).To(Equal("// the worker"))
		Expect(recorder.Header().Get("Cache-Control")).To(Equal("no-cache"))
		Expect(recorder.Header().Get("Content-Type")).To(ContainSubstring("javascript"))
	})
})
