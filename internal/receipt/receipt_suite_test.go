package receipt_test

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestReceipt(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Receipt Suite")
}

// fakePhoto is a small grey JPEG, as the phone would send, with nothing on it.
func fakePhoto(width, height int) []byte {
	var encoded bytes.Buffer
	Expect(jpeg.Encode(&encoded, greyPicture(width, height), nil)).To(Succeed())
	return encoded.Bytes()
}

func fakePNG() []byte {
	var encoded bytes.Buffer
	Expect(png.Encode(&encoded, greyPicture(8, 8))).To(Succeed())
	return encoded.Bytes()
}

func greyPicture(width, height int) image.Image {
	picture := image.NewGray(image.Rect(0, 0, width, height))
	for x := range width {
		for y := range height {
			picture.SetGray(x, y, color.Gray{Y: 200})
		}
	}
	return picture
}
