package streetmap_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/streetmap"
)

const fakeUserAgent = "ram-connect-test/1.0"

// At zoom 17 the world is 131072 tiles across, and 0°, 0° sits on the
// corner of tiles 65535 and 65536.
const middleTile = 65536

func decodePicture(data []byte) image.Image {
	picture, err := png.Decode(bytes.NewReader(data))
	Expect(err).NotTo(HaveOccurred())
	return picture
}

func colourAt(picture image.Image, x, y int) color.RGBA {
	return color.RGBAModel.Convert(picture.At(x, y)).(color.RGBA)
}

var _ = Describe("NewMaker", func() {
	DescribeTable("refuses a tile URL it can't use",
		func(tileURL string) {
			_, err := streetmap.NewMaker(http.DefaultClient, tileURL, fakeUserAgent, &fakeClock{})

			Expect(err).To(MatchError(streetmap.ErrBadTileURL))
		},
		Entry("not http", "ftp://tiles.example/{z}/{x}/{y}.png"),
		Entry("no host", "https:///{z}/{x}/{y}.png"),
		Entry("no {y}", "https://tiles.example/{z}/{x}.png"),
		Entry("not a URL", "://tiles.example/{z}/{x}/{y}.png"),
	)
})

var _ = Describe("Maker", func() {
	var (
		tiles *fakeTileServer
		clock *fakeClock
		maker *streetmap.Maker
		ctx   context.Context
	)

	BeforeEach(func() {
		tiles = newFakeTileServer()
		DeferCleanup(tiles.server.Close)
		clock = &fakeClock{now: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)}
		var err error
		maker, err = streetmap.NewMaker(tiles.server.Client(), tiles.tileURL(), fakeUserAgent, clock)
		Expect(err).NotTo(HaveOccurred())
		ctx = context.Background()
	})

	It("draws a phone-sized picture with the place in the middle", func() {
		data, err := maker.Picture(ctx, 0, 0)

		Expect(err).NotTo(HaveOccurred())
		picture := decodePicture(data)
		Expect(picture.Bounds().Dx()).To(Equal(streetmap.PictureWidth))
		Expect(picture.Bounds().Dy()).To(Equal(streetmap.PictureHeight))
		middleX, middleY := streetmap.PictureWidth/2, streetmap.PictureHeight/2
		Expect(colourAt(picture, middleX, middleY)).To(Equal(tileColour(middleTile, middleTile)))
		Expect(colourAt(picture, middleX-1, middleY-1)).To(Equal(tileColour(middleTile-1, middleTile-1)))
		Expect(colourAt(picture, middleX, middleY-1)).To(Equal(tileColour(middleTile, middleTile-1)))
	})

	It("asks for street-level tiles with its own User-Agent", func() {
		_, err := maker.Picture(ctx, 0, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(tiles.requests()).To(ConsistOf(
			"17/65535/65535.png", "17/65536/65535.png", "17/65535/65536.png", "17/65536/65536.png"))
		Expect(tiles.agents()).To(HaveEach(fakeUserAgent))
	})

	It("never downloads more than two tiles at once", func() {
		tiles.holdDownloads()
		finished := make(chan error, 1)
		go func() {
			_, err := maker.Picture(ctx, 45.4215, -75.6972)
			finished <- err
		}()

		Eventually(tiles.arrived).Should(Receive())
		Eventually(tiles.arrived).Should(Receive())
		Consistently(tiles.arrived, 100*time.Millisecond).ShouldNot(Receive())
		close(tiles.release)
		Eventually(finished).Should(Receive(BeNil()))
		Expect(tiles.busiest()).To(Equal(2))
	})

	It("keeps tiles for a week before downloading them again", func() {
		_, err := maker.Picture(ctx, 0, 0)
		Expect(err).NotTo(HaveOccurred())

		clock.advance(7*24*time.Hour - time.Minute)
		_, err = maker.Picture(ctx, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(tiles.requests()).To(HaveLen(4))

		clock.advance(time.Minute)
		_, err = maker.Picture(ctx, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(tiles.requests()).To(HaveLen(8))
	})

	It("wraps around the date line", func() {
		data, err := maker.Picture(ctx, 0, 180)

		Expect(err).NotTo(HaveOccurred())
		Expect(tiles.requests()).To(ConsistOf(
			"17/131071/65535.png", "17/0/65535.png", "17/131071/65536.png", "17/0/65536.png"))
		picture := decodePicture(data)
		Expect(colourAt(picture, streetmap.PictureWidth/2, streetmap.PictureHeight/2)).To(Equal(tileColour(0, middleTile)))
	})

	It("leaves the sky past the poles blank", func() {
		data, err := maker.Picture(ctx, 90, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(tiles.requests()).To(ConsistOf("17/65535/0.png", "17/65536/0.png"))
		picture := decodePicture(data)
		Expect(colourAt(picture, streetmap.PictureWidth/2, 0)).To(Equal(color.RGBA{}))
		Expect(colourAt(picture, streetmap.PictureWidth/2, streetmap.PictureHeight-1)).To(Equal(tileColour(middleTile, 0)))
	})

	DescribeTable("refuses a place off the globe",
		func(latitude, longitude float64) {
			_, err := maker.Picture(ctx, latitude, longitude)

			Expect(err).To(MatchError(streetmap.ErrBadPlace))
			Expect(tiles.requests()).To(BeEmpty())
		},
		Entry("past the north pole", 90.5, 0.0),
		Entry("past the date line", 0.0, 180.5),
		Entry("not a number", math.NaN(), 0.0),
	)

	Context("when the tile server lets it down", func() {
		It("names only the host when a tile is refused, never the tile", func() {
			tiles.answerWith(func(writer http.ResponseWriter) { writer.WriteHeader(http.StatusServiceUnavailable) })

			_, err := maker.Picture(ctx, 0, 0)

			Expect(err).To(MatchError(streetmap.ErrUnavailable))
			Expect(err.Error()).To(ContainSubstring(tiles.host()))
			Expect(err.Error()).To(ContainSubstring("503"))
			Expect(err.Error()).NotTo(ContainSubstring("65535"))
		})

		It("names only the host when the server can't be reached, never the tile", func() {
			tiles.server.Close()

			_, err := maker.Picture(ctx, 0, 0)

			Expect(err).To(MatchError(streetmap.ErrUnavailable))
			Expect(err.Error()).To(ContainSubstring(tiles.host()))
			Expect(err.Error()).NotTo(ContainSubstring("65535"))
		})

		It("fails when a tile is cut off partway", func() {
			tiles.answerWith(func(writer http.ResponseWriter) {
				writer.Header().Set("Content-Length", "1000")
				_, _ = writer.Write([]byte("only part"))
				writer.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			})

			_, err := maker.Picture(ctx, 0, 0)

			Expect(err).To(MatchError(streetmap.ErrUnavailable))
			Expect(err.Error()).To(ContainSubstring("reading a tile from"))
		})

		It("doesn't keep a tile that isn't a picture", func() {
			tiles.answerWith(func(writer http.ResponseWriter) { _, _ = writer.Write([]byte("not a picture")) })
			_, err := maker.Picture(ctx, 0, 0)
			Expect(err).To(MatchError(streetmap.ErrUnavailable))

			tiles.answerWith(nil)
			_, err = maker.Picture(ctx, 0, 0)
			Expect(err).NotTo(HaveOccurred())
			Expect(tiles.requests()).To(HaveLen(8))
		})

		It("gives up waiting for a download slot when the caller does", func() {
			tiles.holdDownloads()
			firstFinished := make(chan error, 1)
			go func() {
				_, err := maker.Picture(ctx, 0, 0)
				firstFinished <- err
			}()
			Eventually(tiles.arrived).Should(Receive())
			Eventually(tiles.arrived).Should(Receive())

			calledOff, cancel := context.WithCancel(ctx)
			cancel()
			_, err := maker.Picture(calledOff, 45.4215, -75.6972)

			Expect(err).To(MatchError(streetmap.ErrUnavailable))
			Expect(err).To(MatchError(context.Canceled))
			close(tiles.release)
			Eventually(firstFinished).Should(Receive(BeNil()))
		})
	})
})
