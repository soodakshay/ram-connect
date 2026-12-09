package streetmap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg" // some tile servers send JPEG
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// The picture's size. It's about as wide as the map card on a phone, so the
// tiles' street names show near the size they were drawn at, and keeps the
// card's 17:10 shape.
const (
	PictureWidth  = 480
	PictureHeight = 282
)

const (
	// The tile policy allows two downloads at a time.
	maxDownloads = 2

	// Tiles are tens of kilobytes; anything near this isn't a tile.
	maxTileBytes = 1 << 20
)

var (
	// ErrUnavailable means a tile couldn't be downloaded or read.
	ErrUnavailable = errors.New("the street map is unavailable")

	// ErrBadPlace means the latitude or longitude is off the globe.
	ErrBadPlace = errors.New("that place isn't on the globe")

	// ErrBadTileURL means the tile URL can't be used.
	ErrBadTileURL = errors.New("the tile URL needs http or https, a host, and {z}, {x} and {y}")
)

// Maker draws street maps from a tile server.
type Maker struct {
	client    *http.Client
	tileURL   string
	userAgent string
	tiles     *tileCache

	// One slot per download in flight.
	downloads chan struct{}
}

type placedTile struct {
	place   tilePlace
	picture image.Image
}

// NewMaker returns a Maker that downloads tiles from tileURL, a template
// like https://tile.openstreetmap.org/{z}/{x}/{y}.png.
func NewMaker(client *http.Client, tileURL, userAgent string, clock Clock) (*Maker, error) {
	if !usableTileURL(tileURL) {
		return nil, ErrBadTileURL
	}
	return &Maker{
		client:    client,
		tileURL:   tileURL,
		userAgent: userAgent,
		tiles:     newTileCache(clock, maxCachedTiles),
		downloads: make(chan struct{}, maxDownloads),
	}, nil
}

func usableTileURL(tileURL string) bool {
	parsed, err := url.Parse(tileURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return false
	}
	for _, placeholder := range []string{"{z}", "{x}", "{y}"} {
		if !strings.Contains(tileURL, placeholder) {
			return false
		}
	}
	return true
}

// Picture returns a PNG street map centred on the place.
func (m *Maker) Picture(ctx context.Context, latitude, longitude float64) ([]byte, error) {
	if !onTheGlobe(latitude, longitude) {
		return nil, ErrBadPlace
	}
	area := areaAround(worldPixelAt(latitude, longitude, streetZoom), PictureWidth, PictureHeight)
	canvas, err := m.mapOf(ctx, area, streetZoom)
	if err != nil {
		return nil, err
	}
	return encodePNG(canvas), nil
}

// mapOf stitches the tiles under the area into a picture of it.
func (m *Maker) mapOf(ctx context.Context, area image.Rectangle, zoom int) (*image.RGBA, error) {
	tiles, err := m.tilesFor(ctx, tilesCovering(area, zoom))
	if err != nil {
		return nil, err
	}
	canvas := image.NewRGBA(image.Rect(0, 0, area.Dx(), area.Dy()))
	for _, tile := range tiles {
		drawTile(canvas, area, tile)
	}
	return canvas, nil
}

// tilesFor gets every tile at once; the download slots keep it to two at a
// time on the wire.
func (m *Maker) tilesFor(ctx context.Context, places []tilePlace) ([]placedTile, error) {
	tiles := make([]placedTile, len(places))
	failures := make([]error, len(places))
	var waitGroup sync.WaitGroup
	for index, place := range places {
		waitGroup.Go(func() {
			picture, err := m.tile(ctx, place.wrapped())
			tiles[index] = placedTile{place: place, picture: picture}
			failures[index] = err
		})
	}
	waitGroup.Wait()

	for _, err := range failures {
		if err != nil {
			return nil, err
		}
	}
	return tiles, nil
}

// tile returns the tile's picture, from the cache when it's there. Only
// tiles that read as pictures are kept.
func (m *Maker) tile(ctx context.Context, place tilePlace) (image.Image, error) {
	data, cached := m.tiles.get(place)
	if !cached {
		downloaded, err := m.downloadTile(ctx, place)
		if err != nil {
			return nil, err
		}
		data = downloaded
	}
	picture, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: reading a tile: %w", ErrUnavailable, err)
	}
	if !cached {
		m.tiles.put(place, data)
	}
	return picture, nil
}

// downloadTile names only the tile server's host in its errors: the tile's
// numbers give away where the truck is.
func (m *Maker) downloadTile(ctx context.Context, place tilePlace) ([]byte, error) {
	if err := m.takeDownloadSlot(ctx); err != nil {
		return nil, err
	}
	defer m.freeDownloadSlot()

	request := m.tileRequest(ctx, place)
	host := request.URL.Host
	response, err := m.client.Do(request)
	if err != nil {
		// client.Do's errors are *url.Error, which quote the whole URL.
		return nil, fmt.Errorf("%w: downloading a tile from %s: %w", ErrUnavailable, host, errors.Unwrap(err))
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: %s answered %d for a tile", ErrUnavailable, host, response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxTileBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: reading a tile from %s: %w", ErrUnavailable, host, err)
	}
	return data, nil
}

func (m *Maker) takeDownloadSlot(ctx context.Context) error {
	select {
	case m.downloads <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w: waiting to download a tile: %w", ErrUnavailable, ctx.Err())
	}
}

func (m *Maker) freeDownloadSlot() {
	<-m.downloads
}

// tileRequest ignores the request error: NewMaker checked the template, and
// filling it with numbers keeps it a valid URL.
func (m *Maker) tileRequest(ctx context.Context, place tilePlace) *http.Request {
	address := strings.NewReplacer(
		"{z}", strconv.Itoa(place.zoom),
		"{x}", strconv.Itoa(place.column),
		"{y}", strconv.Itoa(place.row),
	).Replace(m.tileURL)
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	request.Header.Set("User-Agent", m.userAgent)
	return request
}

func drawTile(canvas *image.RGBA, area image.Rectangle, tile placedTile) {
	corner := image.Pt(tile.place.column*tileSize, tile.place.row*tileSize).Sub(area.Min)
	target := image.Rectangle{Min: corner, Max: corner.Add(image.Pt(tileSize, tileSize))}
	draw.Draw(canvas, target, tile.picture, tile.picture.Bounds().Min, draw.Src)
}

// encodePNG ignores the encode error: PNG encoding into memory only fails
// for images with no pixels, and the canvas always has some.
func encodePNG(canvas image.Image) []byte {
	var encoded bytes.Buffer
	_ = png.Encode(&encoded, canvas)
	return encoded.Bytes()
}
