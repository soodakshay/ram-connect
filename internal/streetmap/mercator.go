package streetmap

import (
	"image"
	"math"
)

const (
	tileSize = 256

	// Street level: the truck's picture spans a few blocks around it.
	streetZoom = 17

	// Web Mercator stops at this latitude; past it there are no tiles.
	maxLatitude = 85.0511287798
)

// tilePlace is a tile's zoom, column and row.
type tilePlace struct {
	zoom, column, row int
}

// worldPixel is a point on the whole world's map, in pixels at some zoom.
type worldPixel struct {
	x, y float64
}

func onTheGlobe(latitude, longitude float64) bool {
	return latitude >= -90 && latitude <= 90 && longitude >= -180 && longitude <= 180
}

func tilesAcross(zoom int) int {
	return 1 << zoom
}

// worldPixelAt is where the place falls on the world's map at the zoom.
func worldPixelAt(latitude, longitude float64, zoom int) worldPixel {
	worldSize := float64(tileSize * tilesAcross(zoom))
	latitude = math.Max(-maxLatitude, math.Min(maxLatitude, latitude))
	sinLatitude := math.Sin(latitude * math.Pi / 180)
	return worldPixel{
		x: (longitude + 180) / 360 * worldSize,
		y: (0.5 - math.Log((1+sinLatitude)/(1-sinLatitude))/(4*math.Pi)) * worldSize,
	}
}

// areaAround is a picture's rectangle in world pixels, centred on the
// point.
func areaAround(center worldPixel, width, height int) image.Rectangle {
	left := int(math.Round(center.x)) - width/2
	top := int(math.Round(center.y)) - height/2
	return image.Rect(left, top, left+width, top+height)
}

// tilesCovering lists the tiles under the area. Columns past the date line
// are kept as they are, so they draw in the right spot; rows past the
// poles have no tiles and are left out.
func tilesCovering(area image.Rectangle, zoom int) []tilePlace {
	var places []tilePlace
	for row := tileIndex(area.Min.Y); row <= tileIndex(area.Max.Y-1); row++ {
		if row < 0 || row >= tilesAcross(zoom) {
			continue
		}
		for column := tileIndex(area.Min.X); column <= tileIndex(area.Max.X-1); column++ {
			places = append(places, tilePlace{zoom: zoom, column: column, row: row})
		}
	}
	return places
}

func tileIndex(worldPixel int) int {
	return int(math.Floor(float64(worldPixel) / tileSize))
}

// wrapped is the same tile with its column brought back onto the world,
// which is the one the tile server has.
func (p tilePlace) wrapped() tilePlace {
	across := tilesAcross(p.zoom)
	return tilePlace{zoom: p.zoom, column: (p.column%across + across) % across, row: p.row}
}
