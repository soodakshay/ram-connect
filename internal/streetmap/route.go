package streetmap

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"math"
)

var (
	// ErrNoRoute means there were no points to draw.
	ErrNoRoute = errors.New("there's no route to draw")

	// ErrBadSize means the picture was asked for with no width or height.
	ErrBadSize = errors.New("a picture needs a width and a height")
)

// Point is a place on a route.
type Point struct {
	Latitude, Longitude float64
}

const (
	// Routes are drawn at the closest zoom that fits them, but never closer
	// than street level or wider than a continent.
	closestRouteZoom = streetZoom
	widestRouteZoom  = 3

	// The route keeps this share of the picture clear on every side.
	routeMargin = 0.12

	// Route pictures are photos of a map; JPEG keeps them small enough for
	// a list of thumbnails.
	routeJPEGQuality = 85
)

// The route's colours: the app's coral line on a white casing, a mint dot
// where the trip started and a coral one where it ended.
var (
	routeCasing = color.RGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	routeLine   = color.RGBA{R: 0xE8, G: 0x73, B: 0x4A, A: 0xFF}
	routeStart  = color.RGBA{R: 0x0F, G: 0x6E, B: 0x56, A: 0xFF}
	routeEnd    = routeLine
)

// RoutePicture returns a JPEG street map of the route, zoomed to fit it,
// with the route drawn on top.
func (m *Maker) RoutePicture(ctx context.Context, route []Point, width, height int) ([]byte, error) {
	if len(route) == 0 {
		return nil, ErrNoRoute
	}
	if width < 1 || height < 1 {
		return nil, ErrBadSize
	}
	if !allOnTheGlobe(route) {
		return nil, ErrBadPlace
	}

	zoom := zoomToFit(route, width, height)
	pixels := routePixels(route, zoom)
	area := areaAround(middleOf(pixels), width, height)
	canvas, err := m.mapOf(ctx, area, zoom)
	if err != nil {
		return nil, err
	}
	drawRoute(canvas, shiftedInto(area, pixels), routeSizes(width))
	return encodeJPEG(canvas), nil
}

func allOnTheGlobe(route []Point) bool {
	for _, point := range route {
		if !onTheGlobe(point.Latitude, point.Longitude) {
			return false
		}
	}
	return true
}

// zoomToFit is the closest zoom at which the route fits inside the
// picture's margins.
func zoomToFit(route []Point, width, height int) int {
	usableWidth := float64(width) * (1 - 2*routeMargin)
	usableHeight := float64(height) * (1 - 2*routeMargin)
	for zoom := closestRouteZoom; zoom > widestRouteZoom; zoom-- {
		low, high := boundsOf(routePixels(route, zoom))
		if high.x-low.x <= usableWidth && high.y-low.y <= usableHeight {
			return zoom
		}
	}
	return widestRouteZoom
}

func routePixels(route []Point, zoom int) []worldPixel {
	pixels := make([]worldPixel, len(route))
	for index, point := range route {
		pixels[index] = worldPixelAt(point.Latitude, point.Longitude, zoom)
	}
	return pixels
}

func boundsOf(pixels []worldPixel) (low, high worldPixel) {
	low, high = pixels[0], pixels[0]
	for _, pixel := range pixels[1:] {
		low = worldPixel{x: math.Min(low.x, pixel.x), y: math.Min(low.y, pixel.y)}
		high = worldPixel{x: math.Max(high.x, pixel.x), y: math.Max(high.y, pixel.y)}
	}
	return low, high
}

func middleOf(pixels []worldPixel) worldPixel {
	low, high := boundsOf(pixels)
	return worldPixel{x: (low.x + high.x) / 2, y: (low.y + high.y) / 2}
}

// shiftedInto turns world pixels into the picture's own pixels.
func shiftedInto(area image.Rectangle, pixels []worldPixel) []worldPixel {
	shifted := make([]worldPixel, len(pixels))
	for index, pixel := range pixels {
		shifted[index] = worldPixel{x: pixel.x - float64(area.Min.X), y: pixel.y - float64(area.Min.Y)}
	}
	return shifted
}

// routeSize is how thick the line is and how big the dots are, in the
// picture's pixels. Bigger pictures get a slightly bolder line.
type routeSize struct {
	line, casing, dot, ring float64
}

func routeSizes(width int) routeSize {
	line := 2.5 + float64(width)/480
	return routeSize{line: line, casing: line + 2, dot: line * 2, ring: line*2 + 2.5}
}

func drawRoute(canvas *image.RGBA, pixels []worldPixel, size routeSize) {
	strokeRoute(canvas, pixels, size.casing, routeCasing)
	strokeRoute(canvas, pixels, size.line, routeLine)
	start, end := pixels[0], pixels[len(pixels)-1]
	fillDisc(canvas, end, size.ring, routeCasing)
	fillDisc(canvas, end, size.dot, routeEnd)
	fillDisc(canvas, start, size.ring, routeCasing)
	fillDisc(canvas, start, size.dot, routeStart)
}

// strokeRoute draws the line by stamping discs along each leg, close enough
// together to read as one line with round corners.
func strokeRoute(canvas *image.RGBA, pixels []worldPixel, radius float64, colour color.RGBA) {
	fillDisc(canvas, pixels[0], radius, colour)
	for index := 1; index < len(pixels); index++ {
		from, to := pixels[index-1], pixels[index]
		steps := int(math.Ceil(math.Hypot(to.x-from.x, to.y-from.y) / (radius / 2)))
		for step := 1; step <= steps; step++ {
			share := float64(step) / float64(steps)
			fillDisc(canvas, worldPixel{x: from.x + (to.x-from.x)*share, y: from.y + (to.y-from.y)*share}, radius, colour)
		}
	}
}

// fillDisc paints a disc, blending its edge pixel so it isn't jagged.
// Pixels off the picture are skipped.
func fillDisc(canvas *image.RGBA, center worldPixel, radius float64, colour color.RGBA) {
	bounds := canvas.Bounds()
	for y := int(math.Floor(center.y - radius - 1)); y <= int(math.Ceil(center.y+radius+1)); y++ {
		for x := int(math.Floor(center.x - radius - 1)); x <= int(math.Ceil(center.x+radius+1)); x++ {
			if !image.Pt(x, y).In(bounds) {
				continue
			}
			distance := math.Hypot(float64(x)+0.5-center.x, float64(y)+0.5-center.y)
			coverage := math.Max(0, math.Min(1, radius+0.5-distance))
			if coverage > 0 {
				canvas.SetRGBA(x, y, blended(canvas.RGBAAt(x, y), colour, coverage))
			}
		}
	}
}

func blended(under, over color.RGBA, coverage float64) color.RGBA {
	mix := func(below, above uint8) uint8 {
		return uint8(math.Round(float64(below)*(1-coverage) + float64(above)*coverage))
	}
	return color.RGBA{R: mix(under.R, over.R), G: mix(under.G, over.G), B: mix(under.B, over.B), A: mix(under.A, over.A)}
}

// encodeJPEG ignores the encode error: encoding into memory only fails for
// pictures with no pixels, and RoutePicture refuses those.
func encodeJPEG(canvas image.Image) []byte {
	var encoded bytes.Buffer
	_ = jpeg.Encode(&encoded, canvas, &jpeg.Options{Quality: routeJPEGQuality})
	return encoded.Bytes()
}
