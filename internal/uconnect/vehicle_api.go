package uconnect

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Status lives under v3 for most vehicles and v4 for newer ones, so both are
// tried, in py-uconnect's order.
var statusVersions = []string{"v3", "v4"}

// VehicleAPI reads the truck's status and sends it commands. Each call
// signs its requests with the credentials in the Access it's given.
//
// Errors never include request paths, because those hold the VIN.
type VehicleAPI struct {
	brand      Brand
	httpClient *http.Client
	clock      Clock
}

// NewVehicleAPI makes its own copy of httpClient so it can refuse redirects
// without changing the caller's client.
func NewVehicleAPI(brand Brand, httpClient *http.Client, clock Clock) *VehicleAPI {
	noRedirectClient := *httpClient
	noRedirectClient.CheckRedirect = refuseRedirect
	return &VehicleAPI{brand: brand, httpClient: &noRedirectClient, clock: clock}
}

// Vehicles lists the vehicles on the account.
func (api *VehicleAPI) Vehicles(ctx context.Context, access Access) ([]Vehicle, error) {
	query := url.Values{"stage": {"ALL"}, "sdp": {"ALL"}, "brand": {api.brand.BrandCode}}
	path := "/v4/accounts/" + url.PathEscape(access.UID) + "/vehicles/"

	var answer vehicleListAnswer
	if err := api.get(ctx, access, path, query, &answer); err != nil {
		return nil, fmt.Errorf("listing vehicles: %w", err)
	}
	return answer.vehicles(), nil
}

// Status reads what the truck last reported. Its location is left out when
// Ram won't give it, since the rest is still worth showing.
func (api *VehicleAPI) Status(ctx context.Context, access Access, vin string) (Status, error) {
	info, err := api.vehicleInfo(ctx, access, vin)
	if err != nil {
		return Status{}, fmt.Errorf("reading the status: %w", err)
	}

	var remote remoteStatusAnswer
	if err := api.get(ctx, access, vehiclePath("v1", access.UID, vin, "remote/status/"), nil, &remote); err != nil {
		return Status{}, fmt.Errorf("reading the doors and engine: %w", err)
	}

	var location locationAnswer
	if err := api.get(ctx, access, vehiclePath("v1", access.UID, vin, "location/lastknown/"), nil, &location); err != nil {
		location = locationAnswer{}
	}
	return buildStatus(info, remote, location), nil
}

// vehicleInfo tries each status version until one is there for the truck.
func (api *VehicleAPI) vehicleInfo(ctx context.Context, access Access, vin string) (vehicleInfoAnswer, error) {
	var lastError error
	for _, version := range statusVersions {
		var info vehicleInfoAnswer
		err := api.get(ctx, access, vehiclePath(version, access.UID, vin, "status/"), nil, &info)
		if err == nil {
			return info, nil
		}
		if !hasStatus(err, http.StatusBadRequest, http.StatusNotFound, http.StatusBadGateway) {
			return vehicleInfoAnswer{}, err
		}
		lastError = err
	}
	return vehicleInfoAnswer{}, lastError
}

type commandAnswer struct {
	CorrelationID  string `json:"correlationId"`
	ResponseStatus string `json:"responseStatus"`
	RequestStatus  string `json:"requestStatus"`
}

// SendCommand checks the PIN, sends the command and returns the ID to
// follow it with in CommandState.
func (api *VehicleAPI) SendCommand(ctx context.Context, access Access, vehicle Vehicle, command Command) (string, error) {
	pinToken, err := api.authenticatePIN(ctx, access, vehicle)
	if err != nil {
		return "", fmt.Errorf("sending %s: %w", command, err)
	}

	payload := map[string]string{"command": command.name, "pinAuth": pinToken}
	var answer commandAnswer
	path := vehiclePath(command.version, access.UID, vehicle.VIN, command.path)
	if err := api.send(ctx, access, http.MethodPost, api.brand.APIURL, api.brand.APIKey, path, nil, payload, &answer); err != nil {
		return "", fmt.Errorf("sending %s: %w", command, err)
	}
	return acceptedCommandID(command, answer)
}

// acceptedCommandID returns the operation ID, or ErrCommandRefused when Ram
// answered without one or said it failed.
func acceptedCommandID(command Command, answer commandAnswer) (string, error) {
	status := cmp.Or(answer.ResponseStatus, answer.RequestStatus)
	if answer.CorrelationID == "" || commandStateFrom(status) == CommandFailed {
		return "", fmt.Errorf("sending %s: %w (status %q)", command, ErrCommandRefused, status)
	}
	return answer.CorrelationID, nil
}

// CheckPIN asks Ram whether pin is the account's PIN, the same check every
// command starts with, without sending anything to the truck.
func (api *VehicleAPI) CheckPIN(ctx context.Context, access Access, vehicle Vehicle, pin string) error {
	access.PIN = pin
	_, err := api.authenticatePIN(ctx, access, vehicle)
	return err
}

type pinAnswer struct {
	Token string `json:"token"`
}

// authenticatePIN swaps the PIN for the short-lived token commands need.
// It's done for every command rather than cached, so the token never
// outlives the request that needed it.
func (api *VehicleAPI) authenticatePIN(ctx context.Context, access Access, vehicle Vehicle) (string, error) {
	// An empty PIN would only count as a wrong one at Ram.
	if access.PIN == "" {
		return "", fmt.Errorf("checking the PIN: %w", ErrPINRequired)
	}
	payload := map[string]string{"pin": base64.StdEncoding.EncodeToString([]byte(access.PIN))}
	path := "/v1/accounts/" + url.PathEscape(access.UID) + "/" + url.PathEscape(vehicle.pinPlatform()) + "/pin/authenticate/"

	var answer pinAnswer
	err := api.send(ctx, access, http.MethodPost, api.brand.PINURL, api.brand.PINAPIKey, path, nil, payload, &answer)
	if isClientError(err) {
		return "", fmt.Errorf("checking the PIN: %w: %w", ErrPINRejected, err)
	}
	if err != nil {
		return "", fmt.Errorf("checking the PIN: %w", err)
	}
	if answer.Token == "" {
		return "", errors.New("checking the PIN: ram answered without a token")
	}
	return answer.Token, nil
}

// isClientError reports whether Ram answered 4xx, which for the PIN check
// means the PIN itself was turned down.
func isClientError(err error) bool {
	var httpError *HTTPError
	return errors.As(err, &httpError) && httpError.StatusCode >= 400 && httpError.StatusCode <= 499
}

func vehiclePath(version, uid, vin, suffix string) string {
	return "/" + version + "/accounts/" + url.PathEscape(uid) + "/vehicles/" + url.PathEscape(vin) + "/" + suffix
}

func (api *VehicleAPI) get(ctx context.Context, access Access, path string, query url.Values, answer any) error {
	return api.send(ctx, access, http.MethodGet, api.brand.APIURL, api.brand.APIKey, path, query, nil, answer)
}

// send signs and sends one request and decodes the answer. A nil payload
// sends no body.
func (api *VehicleAPI) send(ctx context.Context, access Access, method, baseURL, apiKey, path string, query url.Values, payload, answer any) error {
	body := []byte{}
	if payload != nil {
		// Payloads are plain strings, maps and lists, which always marshal.
		body, _ = json.Marshal(payload)
	}

	request, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(baseURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.URL.RawQuery = query.Encode()
	request.Header = portalHeaders(apiKey, api.brand.Locale)
	signRequest(request, body, access.Credentials, api.brand.AWSRegion, api.clock.Now())
	return doJSON(api.httpClient, request, answer)
}
