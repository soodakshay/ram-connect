package streetmap

import (
	"sync"
	"time"
)

const (
	// The tile policy asks for tiles to be kept, not fetched every time.
	tileLifetime = 7 * 24 * time.Hour

	// About 10 MB of tiles, enough for the places the truck is usually seen.
	maxCachedTiles = 400
)

// Clock tells the time, so tests can control it.
type Clock interface {
	Now() time.Time
}

type savedTile struct {
	data    []byte
	savedAt time.Time
}

// tileCache keeps downloaded tiles in memory for a week, dropping the
// oldest when it's full.
type tileCache struct {
	clock    Clock
	maxTiles int

	mutex sync.Mutex
	tiles map[tilePlace]savedTile
}

func newTileCache(clock Clock, maxTiles int) *tileCache {
	return &tileCache{clock: clock, maxTiles: maxTiles, tiles: map[tilePlace]savedTile{}}
}

func (c *tileCache) get(place tilePlace) ([]byte, bool) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	saved, found := c.tiles[place]
	if !found || c.clock.Now().Sub(saved.savedAt) >= tileLifetime {
		return nil, false
	}
	return saved.data, true
}

func (c *tileCache) put(place tilePlace, data []byte) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if _, replacing := c.tiles[place]; !replacing && len(c.tiles) >= c.maxTiles {
		c.forgetOldest()
	}
	c.tiles[place] = savedTile{data: data, savedAt: c.clock.Now()}
}

func (c *tileCache) forgetOldest() {
	var oldestPlace tilePlace
	var oldestTime time.Time
	for place, saved := range c.tiles {
		if oldestTime.IsZero() || saved.savedAt.Before(oldestTime) {
			oldestPlace, oldestTime = place, saved.savedAt
		}
	}
	delete(c.tiles, oldestPlace)
}
