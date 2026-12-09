package streetmap_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"
)

// tileColour gives every tile its own colour, so a spec can tell which
// tile ended up where.
func tileColour(column, row int) color.RGBA {
	return color.RGBA{R: uint8(column % 251), G: uint8(row % 251), B: 200, A: 255}
}

// fakeTileServer answers tiles shaped like OpenStreetMap's and remembers
// what it was asked.
type fakeTileServer struct {
	server *httptest.Server

	mutex        sync.Mutex
	requested    []string
	userAgents   []string
	inFlight     int
	mostInFlight int

	// answer replaces the tile when set.
	answer func(writer http.ResponseWriter)
	// When set, each download waits for it to close, saying it arrived first.
	release chan struct{}
	arrived chan struct{}
}

func newFakeTileServer() *fakeTileServer {
	tiles := &fakeTileServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /tiles/{z}/{x}/{y}", tiles.serveTile)
	tiles.server = httptest.NewServer(mux)
	return tiles
}

func (s *fakeTileServer) tileURL() string {
	return s.server.URL + "/tiles/{z}/{x}/{y}.png"
}

func (s *fakeTileServer) host() string {
	return strings.TrimPrefix(s.server.URL, "http://")
}

func (s *fakeTileServer) serveTile(writer http.ResponseWriter, request *http.Request) {
	column, _ := strconv.Atoi(request.PathValue("x"))
	row, _ := strconv.Atoi(strings.TrimSuffix(request.PathValue("y"), ".png"))
	answer, release := s.startDownload(request)
	defer s.finishDownload()

	if release != nil {
		s.arrived <- struct{}{}
		<-release
	}
	if answer != nil {
		answer(writer)
		return
	}
	writer.Header().Set("Content-Type", "image/png")
	_, _ = writer.Write(solidTile(tileColour(column, row)))
}

func (s *fakeTileServer) startDownload(request *http.Request) (func(http.ResponseWriter), chan struct{}) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.requested = append(s.requested, strings.TrimPrefix(request.URL.Path, "/tiles/"))
	s.userAgents = append(s.userAgents, request.UserAgent())
	s.inFlight++
	s.mostInFlight = max(s.mostInFlight, s.inFlight)
	return s.answer, s.release
}

func (s *fakeTileServer) finishDownload() {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.inFlight--
}

func (s *fakeTileServer) holdDownloads() {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.release = make(chan struct{})
	s.arrived = make(chan struct{}, 16)
}

func (s *fakeTileServer) answerWith(answer func(writer http.ResponseWriter)) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.answer = answer
}

func (s *fakeTileServer) requests() []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]string(nil), s.requested...)
}

func (s *fakeTileServer) agents() []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]string(nil), s.userAgents...)
}

func (s *fakeTileServer) busiest() int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.mostInFlight
}

func solidTile(colour color.RGBA) []byte {
	tile := image.NewRGBA(image.Rect(0, 0, 256, 256))
	for index := 0; index < len(tile.Pix); index += 4 {
		tile.Pix[index], tile.Pix[index+1], tile.Pix[index+2], tile.Pix[index+3] = colour.R, colour.G, colour.B, colour.A
	}
	var encoded bytes.Buffer
	_ = png.Encode(&encoded, tile)
	return encoded.Bytes()
}

type fakeClock struct {
	mutex sync.Mutex
	now   time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.now
}

func (c *fakeClock) advance(by time.Duration) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.now = c.now.Add(by)
}
