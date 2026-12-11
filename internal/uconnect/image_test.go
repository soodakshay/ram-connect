package uconnect_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

const imagePath = "/api/v4/accounts/fake-uid/vehicles/" + fakeVIN + "/image/"

func tinyPNG() []byte {
	picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
	picture.Set(0, 0, color.RGBA{R: 240, G: 153, B: 123, A: 255})
	var encoded bytes.Buffer
	Expect(png.Encode(&encoded, picture)).To(Succeed())
	return encoded.Bytes()
}

var _ = Describe("VehicleAPI.VehicleImage", func() {
	var (
		cloud        *fakeRamCloud
		imageServer  *httptest.Server
		imageHandler http.HandlerFunc
		api          *uconnect.VehicleAPI
		access       uconnect.Access
		ctx          context.Context
	)

	BeforeEach(func() {
		cloud = newFakeRamCloud()
		DeferCleanup(cloud.Close)
		imageHandler = func(writer http.ResponseWriter, _ *http.Request) {
			_, _ = writer.Write(tinyPNG())
		}
		imageServer = httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			imageHandler(writer, request)
		}))
		DeferCleanup(imageServer.Close)

		// The TLS server's client trusts its test certificate and still talks
		// plain HTTP to the fake Ram cloud.
		api = uconnect.NewVehicleAPI(cloud.Brand(), imageServer.Client(), &fakeClock{now: time.Now()})
		access = uconnect.Access{UID: "fake-uid", Credentials: uconnect.Credentials{AccessKeyID: "FAKEACCESSKEY"}}
		ctx = context.Background()
		answerWithImageLink(cloud, imageServer.URL+"/renders/fake-truck.png")
	})

	It("asks Ram for a picture of the truck at the size wanted, then downloads it", func() {
		picture, err := api.VehicleImage(ctx, access, fakeVIN, 1200, 680)

		Expect(err).NotTo(HaveOccurred())
		Expect(picture).To(Equal(uconnect.Image{ContentType: "image/png", Data: tinyPNG()}))
		request, _ := cloud.Request(imagePath)
		Expect(request.Method).To(Equal(http.MethodPost))
		Expect(request.JSON()).To(Equal(map[string]any{"imageURLs": []any{map[string]any{
			"id": fakeVIN, "width": 1200.0, "height": 680.0, "resp": "png",
		}}}))
		Expect(request.Header.Get("Authorization")).To(HavePrefix("AWS4-HMAC-SHA256 Credential=FAKEACCESSKEY/"))
	})

	It("sends none of Ram's keys or credentials to the image server", func() {
		var seen http.Header
		imageHandler = func(writer http.ResponseWriter, request *http.Request) {
			seen = request.Header.Clone()
			_, _ = writer.Write(tinyPNG())
		}

		_, err := api.VehicleImage(ctx, access, fakeVIN, 1200, 680)

		Expect(err).NotTo(HaveOccurred())
		Expect(seen.Get("Authorization")).To(BeEmpty())
		Expect(seen.Get("X-Api-Key")).To(BeEmpty())
		Expect(seen.Get("X-Amz-Security-Token")).To(BeEmpty())
	})

	DescribeTable("says Ram has no picture when the answer has no link",
		func(answer string) {
			cloud.Answer(imagePath, answerWith(answer))

			_, err := api.VehicleImage(ctx, access, fakeVIN, 1200, 680)

			Expect(err).To(MatchError(uconnect.ErrNoImage))
		},
		Entry("no items", `{"items": []}`),
		Entry("an item without a link", `{"items": [{"id": "FAKEVIN0000000001"}]}`),
	)

	It("fails when Ram can't be asked", func() {
		cloud.Answer(imagePath, answerWithStatus(http.StatusForbidden))

		_, err := api.VehicleImage(ctx, access, fakeVIN, 1200, 680)

		Expect(err).To(MatchError("getting the truck's picture: HTTP 403"))
	})

	DescribeTable("only follows an https link",
		func(link string) {
			answerWithImageLink(cloud, link)

			_, err := api.VehicleImage(ctx, access, fakeVIN, 1200, 680)

			Expect(err).To(MatchError(ContainSubstring("isn't an https URL")))
		},
		Entry("plain http", "http://images.example.com/fake-truck.png"),
		Entry("not a URL at all", "://nope"),
	)

	It("fails when the image server answers with an error", func() {
		imageHandler = func(writer http.ResponseWriter, _ *http.Request) {
			writer.WriteHeader(http.StatusNotFound)
		}

		_, err := api.VehicleImage(ctx, access, fakeVIN, 1200, 680)

		Expect(err).To(MatchError("downloading the truck's picture: HTTP 404"))
	})

	It("doesn't follow the image server's redirects", func() {
		imageHandler = func(writer http.ResponseWriter, request *http.Request) {
			http.Redirect(writer, request, "/elsewhere.png", http.StatusFound)
		}

		_, err := api.VehicleImage(ctx, access, fakeVIN, 1200, 680)

		Expect(err).To(MatchError("downloading the truck's picture: HTTP 302"))
	})

	It("keeps the link's path out of network errors", func() {
		imageServer.Close()

		_, err := api.VehicleImage(ctx, access, fakeVIN, 1200, 680)

		Expect(err).To(MatchError(HavePrefix("downloading the truck's picture: GET 127.0.0.1:")))
		Expect(err.Error()).NotTo(ContainSubstring("fake-truck.png"))
	})

	It("fails when the download breaks off", func() {
		imageHandler = func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Length", "1000")
			_, _ = writer.Write([]byte("only a little"))
		}

		_, err := api.VehicleImage(ctx, access, fakeVIN, 1200, 680)

		Expect(err).To(MatchError(ContainSubstring("reading the picture")))
	})

	It("refuses something that isn't an image, whatever the server calls it", func() {
		imageHandler = func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Type", "image/png")
			_, _ = io.WriteString(writer, "<html><script>alert(1)</script></html>")
		}

		_, err := api.VehicleImage(ctx, access, fakeVIN, 1200, 680)

		Expect(err).To(MatchError(ContainSubstring("isn't an image (text/html")))
	})

	It("refuses a picture too big to be the truck's", func() {
		imageHandler = func(writer http.ResponseWriter, _ *http.Request) {
			_, _ = writer.Write(tinyPNG())
			_, _ = io.WriteString(writer, strings.Repeat("x", 5<<20))
		}

		_, err := api.VehicleImage(ctx, access, fakeVIN, 1200, 680)

		Expect(err).To(MatchError(ContainSubstring("too big")))
	})
})

func answerWithImageLink(cloud *fakeRamCloud, link string) {
	answer, _ := json.Marshal(map[string]any{"items": []any{map[string]string{"id": fakeVIN, "preciseImageURL": link}}})
	cloud.Answer(imagePath, answerWith(string(answer)))
}
