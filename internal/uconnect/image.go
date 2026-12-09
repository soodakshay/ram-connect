package uconnect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// The picture is a PNG of a few hundred kilobytes; anything far bigger
// isn't the picture.
const maxImageBytes = 5 << 20

// ErrNoImage means Ram has no picture of the vehicle.
var ErrNoImage = errors.New("ram has no picture of this vehicle")

// Image is a picture of the vehicle, the one the official app shows.
type Image struct {
	ContentType string
	Data        []byte
}

type imageRequest struct {
	ID     string `json:"id"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Format string `json:"resp"`
}

type imageAnswer struct {
	Items []struct {
		PreciseImageURL string `json:"preciseImageURL"`
	} `json:"items"`
}

// VehicleImage gets a picture of the vehicle as it was built (colour, trim,
// wheels). Ram answers with a link to its image server, so the picture is
// downloaded here and the app never loads anything from another site.
func (api *VehicleAPI) VehicleImage(ctx context.Context, access Access, vin string, width, height int) (Image, error) {
	imageURL, err := api.vehicleImageURL(ctx, access, vin, width, height)
	if err != nil {
		return Image{}, fmt.Errorf("getting the truck's picture: %w", err)
	}
	image, err := api.downloadImage(ctx, imageURL)
	if err != nil {
		return Image{}, fmt.Errorf("downloading the truck's picture: %w", err)
	}
	return image, nil
}

func (api *VehicleAPI) vehicleImageURL(ctx context.Context, access Access, vin string, width, height int) (string, error) {
	payload := map[string][]imageRequest{
		"imageURLs": {{ID: vin, Width: width, Height: height, Format: "png"}},
	}
	var answer imageAnswer
	path := vehiclePath("v4", access.UID, vin, "image/")
	if err := api.send(ctx, access, http.MethodPost, api.brand.APIURL, api.brand.APIKey, path, nil, payload, &answer); err != nil {
		return "", err
	}
	if len(answer.Items) == 0 || answer.Items[0].PreciseImageURL == "" {
		return "", ErrNoImage
	}
	return answer.Items[0].PreciseImageURL, nil
}

// downloadImage fetches the picture over HTTPS with none of our keys or
// credentials, and only takes something that really is an image.
func (api *VehicleAPI) downloadImage(ctx context.Context, imageURL string) (Image, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil || request.URL.Scheme != "https" {
		return Image{}, errors.New("ram's picture link isn't an https URL")
	}
	request.Header.Set("User-Agent", browserUserAgent)

	response, err := api.httpClient.Do(request)
	if err != nil {
		return Image{}, withoutPath(request, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Image{}, &HTTPError{StatusCode: response.StatusCode}
	}

	data, err := io.ReadAll(io.LimitReader(response.Body, maxImageBytes+1))
	if err != nil {
		return Image{}, fmt.Errorf("reading the picture: %w", err)
	}
	return checkedImage(data)
}

// checkedImage looks at the bytes themselves rather than trusting the
// server's Content-Type.
func checkedImage(data []byte) (Image, error) {
	if len(data) > maxImageBytes {
		return Image{}, errors.New("the picture is too big")
	}
	contentType := http.DetectContentType(data)
	if !strings.HasPrefix(contentType, "image/") {
		return Image{}, fmt.Errorf("the picture isn't an image (%s)", contentType)
	}
	return Image{ContentType: contentType, Data: data}, nil
}
