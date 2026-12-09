package streetmap

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type steppingClock struct {
	now time.Time
}

func (c *steppingClock) Now() time.Time {
	c.now = c.now.Add(time.Second)
	return c.now
}

// keptTile is the tile's data, or nil when the cache doesn't have it.
func keptTile(cache *tileCache, place tilePlace) []byte {
	data, _ := cache.get(place)
	return data
}

var _ = Describe("tileCache", func() {
	var (
		cache                *tileCache
		first, second, third tilePlace
	)

	BeforeEach(func() {
		cache = newTileCache(&steppingClock{now: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)}, 2)
		first, second, third = tilePlace{column: 1, row: 1}, tilePlace{column: 2, row: 1}, tilePlace{column: 3, row: 1}
	})

	It("drops the oldest tile when it's full", func() {
		cache.put(first, []byte("first"))
		cache.put(second, []byte("second"))
		cache.put(third, []byte("third"))

		Expect(keptTile(cache, first)).To(BeNil())
		Expect(keptTile(cache, second)).To(Equal([]byte("second")))
		Expect(keptTile(cache, third)).To(Equal([]byte("third")))
	})

	It("keeps tiles of each zoom apart", func() {
		cache.put(tilePlace{zoom: 17, column: 1, row: 1}, []byte("street"))

		Expect(keptTile(cache, tilePlace{zoom: 16, column: 1, row: 1})).To(BeNil())
		Expect(keptTile(cache, tilePlace{zoom: 17, column: 1, row: 1})).To(Equal([]byte("street")))
	})

	It("replaces a tile it already has without dropping another", func() {
		cache.put(first, []byte("first"))
		cache.put(second, []byte("second"))
		cache.put(first, []byte("first again"))

		Expect(keptTile(cache, first)).To(Equal([]byte("first again")))
		Expect(keptTile(cache, second)).To(Equal([]byte("second")))
	})
})
