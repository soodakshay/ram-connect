package streetmap_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"

	"ram-connect/internal/streetmap"
)

var (
	mint  = color.RGBA{R: 0x0F, G: 0x6E, B: 0x56, A: 0xFF}
	coral = color.RGBA{R: 0xE8, G: 0x73, B: 0x4A, A: 0xFF}
)

// nearColour allows for JPEG's small colour shifts.
func nearColour(wanted color.RGBA) types.GomegaMatcher {
	return WithTransform(func(got color.RGBA) []int {
		return []int{int(got.R) - int(wanted.R), int(got.G) - int(wanted.G), int(got.B) - int(wanted.B)}
	}, HaveEach(BeNumerically("~", 0, 45)))
}

func decodeJPEG(data []byte) image.Image {
	picture, err := jpeg.Decode(bytes.NewReader(data))
	Expect(err).NotTo(HaveOccurred())
	return picture
}

func zoomsAskedFor(requests []string) []string {
	zooms := []string{}
	for _, request := range requests {
		zooms = append(zooms, strings.SplitN(request, "/", 2)[0])
	}
	return zooms
}

var _ = Describe("Maker.RoutePicture", func() {
	var (
		tiles *fakeTileServer
		maker *streetmap.Maker
		ctx   context.Context
		// About 1.1 km east along the equator.
		shortDrive = []streetmap.Point{{Latitude: 0, Longitude: 0}, {Latitude: 0, Longitude: 0.005}, {Latitude: 0, Longitude: 0.01}}
	)

	BeforeEach(func() {
		tiles = newFakeTileServer()
		DeferCleanup(tiles.server.Close)
		var err error
		maker, err = streetmap.NewMaker(tiles.server.Client(), tiles.tileURL(), fakeUserAgent,
			&fakeClock{now: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)})
		Expect(err).NotTo(HaveOccurred())
		ctx = context.Background()
	})

	It("draws a JPEG of the size it was asked for", func() {
		data, err := maker.RoutePicture(ctx, shortDrive, 240, 160)

		Expect(err).NotTo(HaveOccurred())
		Expect(data[:2]).To(Equal([]byte{0xFF, 0xD8}))
		picture := decodeJPEG(data)
		Expect(picture.Bounds().Dx()).To(Equal(240))
		Expect(picture.Bounds().Dy()).To(Equal(160))
	})

	DescribeTable("zooms in as close as the route fits with room around it",
		func(width, height int, wantedZoom string) {
			_, err := maker.RoutePicture(ctx, shortDrive, width, height)

			Expect(err).NotTo(HaveOccurred())
			Expect(zoomsAskedFor(tiles.requests())).To(HaveEach(wantedZoom))
		},
		// 0.01° is 116 px at zoom 14 and 233 at 15; a thumbnail has 182 to spare.
		Entry("a thumbnail", 240, 160, "14"),
		// The full map has 547 px to spare: 466 at zoom 16 fits, 932 at 17 doesn't.
		Entry("the full map", 720, 420, "16"),
	)

	It("draws a single place at street level", func() {
		_, err := maker.RoutePicture(ctx, shortDrive[:1], 240, 160)

		Expect(err).NotTo(HaveOccurred())
		Expect(zoomsAskedFor(tiles.requests())).To(HaveEach("17"))
	})

	It("never zooms out past a continent, even for a route that doesn't fit", func() {
		farApart := []streetmap.Point{{Latitude: -60, Longitude: -170}, {Latitude: 60, Longitude: 170}}

		data, err := maker.RoutePicture(ctx, farApart, 240, 160)

		Expect(err).NotTo(HaveOccurred())
		Expect(zoomsAskedFor(tiles.requests())).To(HaveEach("3"))
		Expect(decodeJPEG(data).Bounds().Dx()).To(Equal(240))
	})

	It("draws the route over the map, mint where it started and coral where it ended", func() {
		data, err := maker.RoutePicture(ctx, shortDrive, 240, 160)

		Expect(err).NotTo(HaveOccurred())
		picture := decodeJPEG(data)
		at := func(x, y int) color.RGBA { return colourAt(picture, x, y) }
		// At zoom 14 the drive runs from x 62 to 178 along y 80, centred in
		// the picture, which starts at world pixel 2097090, 2097072.
		Expect(at(62, 80)).To(nearColour(mint))
		Expect(at(178, 80)).To(nearColour(coral))
		Expect(at(120, 80)).To(nearColour(coral))
		Expect(at(120, 10)).To(nearColour(tileColour(8192, 8191)))
		Expect(at(20, 150)).To(nearColour(tileColour(8191, 8192)))
	})

	It("says there's no route when it has no points, without asking for tiles", func() {
		_, err := maker.RoutePicture(ctx, nil, 240, 160)

		Expect(err).To(MatchError(streetmap.ErrNoRoute))
		Expect(tiles.requests()).To(BeEmpty())
	})

	It("refuses a route with a point off the globe", func() {
		_, err := maker.RoutePicture(ctx, []streetmap.Point{{Latitude: 0, Longitude: 0}, {Latitude: 91, Longitude: 0}}, 240, 160)

		Expect(err).To(MatchError(streetmap.ErrBadPlace))
	})

	It("refuses a picture without a width or height", func() {
		_, err := maker.RoutePicture(ctx, shortDrive, 0, 160)

		Expect(err).To(MatchError(streetmap.ErrBadSize))
	})

	It("fails like the street map when the tiles can't be had, naming only the host", func() {
		tiles.answerWith(func(writer http.ResponseWriter) { writer.WriteHeader(http.StatusTooManyRequests) })

		_, err := maker.RoutePicture(ctx, shortDrive, 240, 160)

		Expect(err).To(MatchError(streetmap.ErrUnavailable))
		Expect(err.Error()).To(ContainSubstring(tiles.host()))
		Expect(err.Error()).NotTo(ContainSubstring("8192"))
	})
})
