package server_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing/fstest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-remote/internal/server"
	"ram-remote/internal/store"
	"ram-remote/internal/streetmap"
	"ram-remote/internal/truck"
	"ram-remote/internal/uconnect"
	"ram-remote/internal/warmup"
	"ram-remote/internal/warmup/schedule"
)

// fakeRamSession answers from whatever the test sets and records sign-ins.
type fakeRamSession struct {
	access      uconnect.Access
	accessError error
	signInError error
	signedIn    []signInCall
	signedOut   bool
	signOutErr  error
}

type signInCall struct {
	email, password string
}

func (f *fakeRamSession) SignIn(_ context.Context, email, password string) error {
	f.signedIn = append(f.signedIn, signInCall{email: email, password: password})
	return f.signInError
}

func (f *fakeRamSession) SignOut(context.Context) error {
	f.signedOut = true
	return f.signOutErr
}

// fakeDeviceStore is the memory store, failing when told.
type fakeDeviceStore struct {
	*store.Memory
	addError    error
	hasError    error
	forgetError error
}

func (f *fakeDeviceStore) AddDevice(ctx context.Context, tokenHash []byte, expiresAt time.Time) error {
	if f.addError != nil {
		return f.addError
	}
	return f.Memory.AddDevice(ctx, tokenHash, expiresAt)
}

func (f *fakeDeviceStore) HasDevice(ctx context.Context, tokenHash []byte, now time.Time) (bool, error) {
	if f.hasError != nil {
		return false, f.hasError
	}
	return f.Memory.HasDevice(ctx, tokenHash, now)
}

func (f *fakeDeviceStore) ForgetDevices(ctx context.Context) error {
	if f.forgetError != nil {
		return f.forgetError
	}
	return f.Memory.ForgetDevices(ctx)
}

func (f *fakeRamSession) Access(context.Context) (uconnect.Access, error) {
	return f.access, f.accessError
}

// fakeTruck answers from whatever the test sets and records what it's asked.
type fakeTruck struct {
	overview      truck.Overview
	overviewError error

	sendError   error
	sent        []truck.Action
	sentWithPIN []sentCommandPIN

	commandProgress      uconnect.CommandProgress
	commandProgressError error
	checkedCommands      []string

	image      uconnect.Image
	imageError error

	streetMap      []byte
	streetMapError error

	lastTrip      uconnect.Trip
	lastTripError error

	tripPage   truck.TripPage
	tripsError error
	tripsFrom  []int

	savedTripPage   truck.TripPage
	savedTripsError error

	tripMap       []byte
	tripMapError  error
	tripMapsAsked []tripMapAsked

	battery      truck.BatteryReport
	batteryError error
	batteryView  truck.BatteryView

	extras      truck.Extras
	extrasError error
	extrasAsked int

	stats      truck.Stats
	statsError error
	statsAsOf  []time.Time

	insights      truck.Insights
	insightsError error
	insightsAsOf  []time.Time

	activity      truck.Activity
	activityError error

	warmup          warmup.View
	warmupError     error
	savedPlans      []schedule.Plan
	saveWarmupError error

	plate         store.Plate
	plateError    error
	platesSet     []store.Plate
	setPlateError error

	pinsSet     []string
	setPINError error

	tripTags         map[int]store.TripTag
	tripTagsError    error
	tagsSet          []setTripTag
	setTripTagError  error
	mileageLog       truck.MileageLog
	mileageLogError  error
	mileageLogsAsked []mileageAsked
	fuel             fakeFuel
	service          fakeService
}

func (f *fakeTruck) SetPIN(_ context.Context, pin string) error {
	f.pinsSet = append(f.pinsSet, pin)
	return f.setPINError
}

type tripMapAsked struct {
	number int
	size   truck.TripMapSize
}

func (f *fakeTruck) TripMap(_ context.Context, tripNumber int, size truck.TripMapSize) ([]byte, error) {
	f.tripMapsAsked = append(f.tripMapsAsked, tripMapAsked{number: tripNumber, size: size})
	return f.tripMap, f.tripMapError
}

func (f *fakeTruck) SavedTrips(context.Context) (truck.TripPage, error) {
	return f.savedTripPage, f.savedTripsError
}

func (f *fakeTruck) Trips(_ context.Context, from int) (truck.TripPage, error) {
	f.tripsFrom = append(f.tripsFrom, from)
	return f.tripPage, f.tripsError
}

func (f *fakeTruck) LastTrip(context.Context) (uconnect.Trip, error) {
	return f.lastTrip, f.lastTripError
}

func (f *fakeTruck) Image(context.Context) (uconnect.Image, error) {
	return f.image, f.imageError
}

func (f *fakeTruck) Map(context.Context) ([]byte, error) {
	return f.streetMap, f.streetMapError
}

func (f *fakeTruck) Overview(context.Context) (truck.Overview, error) {
	return f.overview, f.overviewError
}

func (f *fakeTruck) Send(_ context.Context, action truck.Action) (string, error) {
	f.sent = append(f.sent, action)
	return "fake-command-id", f.sendError
}

func (f *fakeTruck) SendWithPIN(_ context.Context, action truck.Action, pin string) (string, error) {
	f.sentWithPIN = append(f.sentWithPIN, sentCommandPIN{action: action, pin: pin})
	return "fake-command-id", f.sendError
}

type sentCommandPIN struct {
	action truck.Action
	pin    string
}

func (f *fakeTruck) CommandProgress(_ context.Context, commandID string) (uconnect.CommandProgress, error) {
	f.checkedCommands = append(f.checkedCommands, commandID)
	return f.commandProgress, f.commandProgressError
}

const goodSignIn = `{"email": " driver@example.com ", "password": "fake-password"}`

var _ = Describe("Server", func() {
	var (
		ramSession   *fakeRamSession
		ramTruck     *fakeTruck
		devices      *fakeDeviceStore
		logs         *bytes.Buffer
		errDBDown    = errors.New("database is down")
		handler      http.Handler
		deviceCookie *http.Cookie
	)

	// sendWith sends a request carrying the cookie, if there is one.
	sendWith := func(cookie *http.Cookie, method, path, contentType, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		if cookie != nil {
			request.AddCookie(cookie)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}

	// send sends a request from the device that signed in.
	send := func(method, path, contentType, body string) *httptest.ResponseRecorder {
		return sendWith(deviceCookie, method, path, contentType, body)
	}

	cookieFrom := func(recorder *httptest.ResponseRecorder) *http.Cookie {
		for _, cookie := range recorder.Result().Cookies() {
			if cookie.Name == "ram_remote_device" {
				return cookie
			}
		}
		return nil
	}

	signInAnotherDevice := func() *http.Cookie {
		recorder := sendWith(nil, http.MethodPost, "/api/session", "application/json", goodSignIn)
		Expect(recorder.Code).To(Equal(http.StatusNoContent))
		return cookieFrom(recorder)
	}

	BeforeEach(func() {
		ramSession = &fakeRamSession{access: uconnect.Access{UID: "fake-uid"}}
		ramTruck = &fakeTruck{commandProgress: uconnect.CommandProgress{State: uconnect.CommandPending}}
		logs = &bytes.Buffer{}
		webFiles := fstest.MapFS{"index.html": {Data: []byte("<h1>ram-remote</h1>")}}
		devices = &fakeDeviceStore{Memory: store.NewMemory()}
		handler = server.New(ramSession, ramTruck, devices, nil, webFiles, slog.New(slog.NewTextHandler(logs, nil)))

		deviceCookie = signInAnotherDevice()
		ramSession.signedIn = nil
	})

	errorCode := func(recorder *httptest.ResponseRecorder) string {
		var answer struct {
			Error string `json:"error"`
		}
		Expect(json.Unmarshal(recorder.Body.Bytes(), &answer)).To(Succeed())
		return answer.Error
	}

	Describe("checking the session", func() {
		It("says so when the server is signed in to Ram, and that no PIN is set yet", func() {
			recorder := send(http.MethodGet, "/api/session", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"signedIn": true, "pinSet": false}`))
		})

		It("says a PIN is set, without giving it out", func() {
			ramSession.access.PIN = "1234"

			recorder := send(http.MethodGet, "/api/session", "", "")

			Expect(recorder.Body.String()).To(MatchJSON(`{"signedIn": true, "pinSet": true}`))
		})

		It("answers 401 signed_out when nobody has signed in, without logging it", func() {
			ramSession.accessError = uconnect.ErrSignedOut

			recorder := send(http.MethodGet, "/api/session", "", "")

			Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
			Expect(errorCode(recorder)).To(Equal("signed_out"))
			Expect(logs.String()).To(BeEmpty())
		})

		It("answers 401 session_expired and logs Ram's reason when Ram stopped accepting the session", func() {
			ramSession.accessError = fmt.Errorf("%w: accounts.getJWT: gigya error 403005", uconnect.ErrSessionExpired)

			recorder := send(http.MethodGet, "/api/session", "", "")

			Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
			Expect(errorCode(recorder)).To(Equal("session_expired"))
			Expect(logs.String()).To(ContainSubstring("gigya error 403005"))
		})

		It("answers 502 ram_unavailable and logs why when Ram can't be reached", func() {
			ramSession.accessError = errors.New("refreshing credentials: connection refused")

			recorder := send(http.MethodGet, "/api/session", "", "")

			Expect(recorder.Code).To(Equal(http.StatusBadGateway))
			Expect(errorCode(recorder)).To(Equal("ram_unavailable"))
			Expect(logs.String()).To(ContainSubstring("connection refused"))
		})
	})

	Describe("signing in", func() {
		BeforeEach(func() {
			deviceCookie = nil
		})

		It("signs the server in with the trimmed email and the password, no PIN needed", func() {
			recorder := send(http.MethodPost, "/api/session", "application/json", goodSignIn)

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
			Expect(ramSession.signedIn).To(Equal([]signInCall{
				{email: "driver@example.com", password: "fake-password"},
			}))
		})

		It("ignores a PIN an older app still sends", func() {
			recorder := send(http.MethodPost, "/api/session", "application/json",
				`{"email": "driver@example.com", "password": "fake-password", "pin": "12a4"}`)

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
		})

		It("accepts a JSON content type with a charset", func() {
			recorder := send(http.MethodPost, "/api/session", "application/json; charset=utf-8", goodSignIn)

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
		})

		It("answers 401 sign_in_rejected when Ram turns down the password", func() {
			ramSession.signInError = uconnect.ErrSignInRejected

			recorder := send(http.MethodPost, "/api/session", "application/json", goodSignIn)

			Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
			Expect(errorCode(recorder)).To(Equal("sign_in_rejected"))
		})

		It("answers 401 sign_in_incomplete when Ram takes the password but gives no access", func() {
			ramSession.signInError = fmt.Errorf("%w: accounts.getJWT: gigya error 403005", uconnect.ErrSignInIncomplete)

			recorder := send(http.MethodPost, "/api/session", "application/json", goodSignIn)

			Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
			Expect(errorCode(recorder)).To(Equal("sign_in_incomplete"))
			Expect(logs.String()).To(ContainSubstring("gigya error 403005"))
		})

		It("never logs the password when Ram fails", func() {
			ramSession.signInError = errors.New("signing in: accounts.login: HTTP 500")

			recorder := send(http.MethodPost, "/api/session", "application/json", goodSignIn)

			Expect(recorder.Code).To(Equal(http.StatusBadGateway))
			Expect(logs.String()).To(ContainSubstring("HTTP 500"))
			Expect(logs.String()).NotTo(ContainSubstring("fake-password"))
		})

		It("refuses anything that isn't JSON, so other sites can't post a form here", func() {
			recorder := send(http.MethodPost, "/api/session", "application/x-www-form-urlencoded",
				"email=driver@example.com&password=fake-password")

			Expect(recorder.Code).To(Equal(http.StatusUnsupportedMediaType))
			Expect(ramSession.signedIn).To(BeEmpty())
		})

		DescribeTable("refusing bad sign-ins without asking Ram",
			func(body, wantedCode string) {
				recorder := send(http.MethodPost, "/api/session", "application/json", body)

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorCode(recorder)).To(Equal(wantedCode))
				Expect(ramSession.signedIn).To(BeEmpty())
			},
			Entry("broken JSON", `{"email":`, "bad_request"),
			Entry("a body too big to be a sign-in", `{"email": "`+strings.Repeat("a", 5000)+`"}`, "bad_request"),
			Entry("no email", `{"email": "  ", "password": "fake-password"}`, "missing_email_or_password"),
			Entry("no password", `{"email": "driver@example.com", "password": ""}`, "missing_email_or_password"),
		)
	})

	Describe("signing out", func() {
		It("forgets the session", func() {
			recorder := send(http.MethodDelete, "/api/session", "", "")

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
			Expect(ramSession.signedOut).To(BeTrue())
		})

		It("forgets every device, since they share the one Ram session", func() {
			otherDevice := signInAnotherDevice()

			recorder := send(http.MethodDelete, "/api/session", "", "")

			Expect(cookieFrom(recorder).MaxAge).To(BeNumerically("<", 0))
			Expect(sendWith(otherDevice, http.MethodGet, "/api/session", "", "").Code).To(Equal(http.StatusUnauthorized))
			Expect(send(http.MethodGet, "/api/session", "", "").Code).To(Equal(http.StatusUnauthorized))
		})

		DescribeTable("signs out anyway when the database fails, and says 503 storage_unavailable",
			func(breakIt func()) {
				breakIt()

				recorder := send(http.MethodDelete, "/api/session", "", "")

				Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
				Expect(errorCode(recorder)).To(Equal("storage_unavailable"))
				Expect(ramSession.signedOut).To(BeTrue())
				Expect(cookieFrom(recorder).MaxAge).To(BeNumerically("<", 0))
				Expect(logs.String()).To(ContainSubstring("database is down"))
			},
			Entry("deleting the session", func() { ramSession.signOutErr = errDBDown }),
			Entry("forgetting the devices", func() { devices.forgetError = errDBDown }),
		)
	})

	Describe("when the database can't be reached", func() {
		It("answers 503 storage_unavailable instead of signing the device out", func() {
			devices.hasError = errDBDown

			recorder := send(http.MethodGet, "/api/truck", "", "")

			Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
			Expect(errorCode(recorder)).To(Equal("storage_unavailable"))
			Expect(logs.String()).To(ContainSubstring("The database let us down"))
		})

		It("fails the sign-in without a cookie when the device can't be saved", func() {
			devices.addError = errDBDown

			recorder := sendWith(nil, http.MethodPost, "/api/session", "application/json", goodSignIn)

			Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
			Expect(errorCode(recorder)).To(Equal("storage_unavailable"))
			Expect(cookieFrom(recorder)).To(BeNil())
		})

		It("fails the sign-in when the Ram session can't be saved", func() {
			ramSession.signInError = fmt.Errorf("%w: %w", uconnect.ErrSessionNotSaved, errDBDown)

			recorder := sendWith(nil, http.MethodPost, "/api/session", "application/json", goodSignIn)

			Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
			Expect(errorCode(recorder)).To(Equal("storage_unavailable"))
		})
	})

	Describe("the device cookie", func() {
		It("is handed out on signing in, kept from scripts and other sites, and only sent to the API", func() {
			Expect(deviceCookie).NotTo(BeNil())
			Expect(deviceCookie.Value).To(HaveLen(26))
			Expect(deviceCookie.HttpOnly).To(BeTrue())
			Expect(deviceCookie.SameSite).To(Equal(http.SameSiteStrictMode))
			Expect(deviceCookie.Path).To(Equal("/api/"))
			Expect(deviceCookie.MaxAge).To(Equal(90 * 24 * 60 * 60))
		})

		It("is different for each device", func() {
			Expect(signInAnotherDevice().Value).NotTo(Equal(deviceCookie.Value))
		})

		DescribeTable("is Secure only when the browser reached the server over HTTPS",
			func(secure func(*http.Request)) {
				request := httptest.NewRequest(http.MethodPost, "/api/session", strings.NewReader(goodSignIn))
				request.Header.Set("Content-Type", "application/json")
				secure(request)
				recorder := httptest.NewRecorder()

				handler.ServeHTTP(recorder, request)

				Expect(recorder.Code).To(Equal(http.StatusNoContent))
				Expect(cookieFrom(recorder).Secure).To(BeTrue())
			},
			Entry("directly over TLS", func(request *http.Request) {
				request.TLS = &tls.ConnectionState{}
			}),
			Entry("through a proxy that says so", func(request *http.Request) {
				request.Header.Set("X-Forwarded-Proto", "https")
			}),
		)

		It("isn't Secure on the plain-HTTP test URL", func() {
			Expect(deviceCookie.Secure).To(BeFalse())
		})

		It("isn't handed out when Ram turns the sign-in down", func() {
			ramSession.signInError = uconnect.ErrSignInRejected

			recorder := sendWith(nil, http.MethodPost, "/api/session", "application/json", goodSignIn)

			Expect(cookieFrom(recorder)).To(BeNil())
		})

		DescribeTable("is needed for the rest of the API, without Ram being asked",
			func(method, path, contentType, body string) {
				for _, cookie := range []*http.Cookie{nil, {Name: "ram_remote_device", Value: "MADEUPTOKEN"}} {
					recorder := sendWith(cookie, method, path, contentType, body)

					Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
					Expect(errorCode(recorder)).To(Equal("signed_out"))
				}
				Expect(ramSession.signedOut).To(BeFalse())
				Expect(ramTruck.sent).To(BeEmpty())
				Expect(ramTruck.checkedCommands).To(BeEmpty())
			},
			Entry("checking the session", http.MethodGet, "/api/session", "", ""),
			Entry("signing out", http.MethodDelete, "/api/session", "", ""),
			Entry("reading the truck", http.MethodGet, "/api/truck", "", ""),
			Entry("getting the truck's picture", http.MethodGet, "/api/truck/image", "", ""),
			Entry("getting the map", http.MethodGet, "/api/truck/map", "", ""),
			Entry("reading the last trip", http.MethodGet, "/api/truck/trips/last", "", ""),
			Entry("listing trips", http.MethodGet, "/api/truck/trips", "", ""),
			Entry("listing saved trips", http.MethodGet, "/api/truck/trips/saved", "", ""),
			Entry("getting a trip's map", http.MethodGet, "/api/truck/trips/199/map", "", ""),
			Entry("sending a command", http.MethodPost, "/api/truck/commands", "application/json", `{"action": "unlock"}`),
			Entry("checking on a command", http.MethodGet, "/api/truck/commands/fake-command-id", "", ""),
		)
	})

	Describe("reading the truck", func() {
		It("gives its name, VIN and status", func() {
			engineOn := true
			ramTruck.overview = truck.Overview{Name: "Big Red", Year: 2026, VIN: "FAKEVIN0000000001", Status: uconnect.Status{
				Doors:    []uconnect.Door{{Name: "driver", Locked: true}},
				EngineOn: &engineOn,
				Tires:    []uconnect.Tire{},
			}}

			recorder := send(http.MethodGet, "/api/truck", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"name": "Big Red", "year": 2026, "vin": "FAKEVIN0000000001", "status": {
				"doors": [{"name": "driver", "locked": true}], "engineOn": true,
				"fuel": {"low": false}, "tires": []}}`))
		})

		DescribeTable("answers like the session does when Ram says no",
			func(err error, wantedStatus int, wantedCode string) {
				ramTruck.overviewError = err

				recorder := send(http.MethodGet, "/api/truck", "", "")

				Expect(recorder.Code).To(Equal(wantedStatus))
				Expect(errorCode(recorder)).To(Equal(wantedCode))
			},
			Entry("session expired", uconnect.ErrSessionExpired, http.StatusUnauthorized, "session_expired"),
			Entry("PIN rejected, which doesn't sign anyone out", uconnect.ErrPINRejected, http.StatusUnprocessableEntity, "pin_rejected"),
			Entry("no PIN set yet", uconnect.ErrPINRequired, http.StatusConflict, "pin_required"),
			Entry("no vehicle", truck.ErrNoVehicle, http.StatusBadGateway, "no_vehicle"),
			Entry("Ram unreachable", errors.New("connection refused"), http.StatusBadGateway, "ram_unavailable"),
		)
	})

	Describe("getting the truck's picture", func() {
		It("serves the picture and lets this browser keep it for a day", func() {
			ramTruck.image = uconnect.Image{ContentType: "image/png", Data: []byte("fake picture")}

			recorder := send(http.MethodGet, "/api/truck/image", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Header().Get("Content-Type")).To(Equal("image/png"))
			Expect(recorder.Header().Get("Cache-Control")).To(Equal("private, max-age=86400"))
			Expect(recorder.Header().Get("X-Content-Type-Options")).To(Equal("nosniff"))
			Expect(recorder.Body.String()).To(Equal("fake picture"))
		})

		It("answers 404 no_image when Ram has no picture, so the app keeps its drawing", func() {
			ramTruck.imageError = fmt.Errorf("getting the truck's picture: %w", uconnect.ErrNoImage)

			recorder := send(http.MethodGet, "/api/truck/image", "", "")

			Expect(recorder.Code).To(Equal(http.StatusNotFound))
			Expect(errorCode(recorder)).To(Equal("no_image"))
		})
	})

	Describe("getting the map", func() {
		It("serves the picture without letting the browser keep it", func() {
			ramTruck.streetMap = []byte("fake map picture")

			recorder := send(http.MethodGet, "/api/truck/map", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Header().Get("Content-Type")).To(Equal("image/png"))
			Expect(recorder.Header().Get("Cache-Control")).To(Equal("no-store"))
			Expect(recorder.Body.String()).To(Equal("fake map picture"))
		})

		DescribeTable("says why there's no map, so the app keeps its drawing",
			func(err error, wantedStatus int, wantedCode string) {
				ramTruck.streetMapError = err

				recorder := send(http.MethodGet, "/api/truck/map", "", "")

				Expect(recorder.Code).To(Equal(wantedStatus))
				Expect(errorCode(recorder)).To(Equal(wantedCode))
			},
			Entry("the truck hasn't said where it is", truck.ErrNoLocation, http.StatusNotFound, "no_location"),
			Entry("the tiles can't be downloaded", fmt.Errorf("%w: tiles.example answered 503", streetmap.ErrUnavailable),
				http.StatusBadGateway, "map_unavailable"),
			Entry("the place is off the globe", streetmap.ErrBadPlace, http.StatusBadGateway, "map_unavailable"),
			Entry("the session ran out", uconnect.ErrSessionExpired, http.StatusUnauthorized, "session_expired"),
		)
	})

	Describe("getting a trip's map", func() {
		BeforeEach(func() {
			ramTruck.tripMap = []byte("fake route picture")
		})

		It("serves the full map, which the browser may keep for a week", func() {
			recorder := send(http.MethodGet, "/api/truck/trips/199/map", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Header().Get("Content-Type")).To(Equal("image/jpeg"))
			Expect(recorder.Header().Get("Cache-Control")).To(Equal("private, max-age=604800"))
			Expect(recorder.Body.String()).To(Equal("fake route picture"))
			Expect(ramTruck.tripMapsAsked).To(Equal([]tripMapAsked{{number: 199, size: truck.TripMapFull}}))
		})

		It("serves the thumbnail for a trip's tile", func() {
			recorder := send(http.MethodGet, "/api/truck/trips/199/map?size=thumb", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(ramTruck.tripMapsAsked).To(Equal([]tripMapAsked{{number: 199, size: truck.TripMapThumbnail}}))
		})

		DescribeTable("refuses a trip number that isn't one, without asking for a map",
			func(number string) {
				recorder := send(http.MethodGet, "/api/truck/trips/"+number+"/map", "", "")

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorCode(recorder)).To(Equal("bad_trip_number"))
				Expect(ramTruck.tripMapsAsked).To(BeEmpty())
			},
			Entry("zero", "0"),
			Entry("negative", "-1"),
			Entry("letters", "abc"),
			Entry("past what a JavaScript number holds", "9007199254740992"),
		)

		It("refuses a size the app doesn't use", func() {
			recorder := send(http.MethodGet, "/api/truck/trips/199/map?size=huge", "", "")

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("bad_map_size"))
			Expect(ramTruck.tripMapsAsked).To(BeEmpty())
		})

		DescribeTable("says why there's no map, so the app can show its own picture",
			func(err error, wantedStatus int, wantedCode string) {
				ramTruck.tripMapError = err

				recorder := send(http.MethodGet, "/api/truck/trips/199/map", "", "")

				Expect(recorder.Code).To(Equal(wantedStatus))
				Expect(errorCode(recorder)).To(Equal(wantedCode))
			},
			Entry("the trip has no route", truck.ErrNoRoute, http.StatusNotFound, "no_route"),
			Entry("there's no such trip", uconnect.ErrNoTrip, http.StatusNotFound, "no_trip"),
			Entry("the tiles can't be had", streetmap.ErrUnavailable, http.StatusBadGateway, "map_unavailable"),
			Entry("the session ran out", uconnect.ErrSessionExpired, http.StatusUnauthorized, "session_expired"),
		)
	})

	Describe("leaving routes out of the trips the app is sent", func() {
		placedTrip := uconnect.Trip{
			ID:        "42",
			StartedAt: time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
			EndedAt:   time.Date(2026, 1, 15, 10, 8, 0, 0, time.UTC),
			Start:     &uconnect.TripPlace{Latitude: 1.5, Longitude: 2.5, Name: "Fake Place", Address: "12 Fake St, Faketown"},
			End:       &uconnect.TripPlace{Latitude: 3.5, Longitude: 4.5, Address: "34 Pretend Ave, Faketown"},
			Route:     []uconnect.RoutePoint{{Latitude: 1.5, Longitude: 2.5}, {Latitude: 3.5, Longitude: 4.5}},
		}
		wantedJSON := `{"id": "42", "startedAt": "2026-01-15T10:00:00Z", "endedAt": "2026-01-15T10:08:00Z",
			"start": {"latitude": 1.5, "longitude": 2.5, "name": "Fake Place", "address": "12 Fake St, Faketown"},
			"end": {"latitude": 3.5, "longitude": 4.5, "address": "34 Pretend Ave, Faketown"}}`

		It("sends the last trip's places but not its route", func() {
			ramTruck.lastTrip = placedTrip

			recorder := send(http.MethodGet, "/api/truck/trips/last", "", "")

			Expect(recorder.Body.String()).To(MatchJSON(wantedJSON))
		})

		It("sends a page of trips with places but no routes", func() {
			ramTruck.tripPage = truck.TripPage{Trips: []uconnect.Trip{placedTrip}}

			recorder := send(http.MethodGet, "/api/truck/trips", "", "")

			Expect(recorder.Body.String()).To(MatchJSON(`{"trips": [` + wantedJSON + `]}`))
		})

		It("sends saved trips with places but no routes", func() {
			ramTruck.savedTripPage = truck.TripPage{Trips: []uconnect.Trip{placedTrip}}

			recorder := send(http.MethodGet, "/api/truck/trips/saved", "", "")

			Expect(recorder.Body.String()).To(MatchJSON(`{"trips": [` + wantedJSON + `]}`))
		})
	})

	Describe("reading the last trip", func() {
		It("gives its times, distance, speeds and fuel", func() {
			ramTruck.lastTrip = uconnect.Trip{
				ID:           "42",
				StartedAt:    time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
				EndedAt:      time.Date(2026, 1, 15, 10, 8, 0, 0, time.UTC),
				Distance:     &uconnect.Measurement{Value: 5.5, Unit: "km"},
				AverageSpeed: &uconnect.Measurement{Value: 33, Unit: "km/h"},
				FuelUsed:     &uconnect.Measurement{Value: 0.5, Unit: "L"},
			}

			recorder := send(http.MethodGet, "/api/truck/trips/last", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"id": "42",
				"startedAt": "2026-01-15T10:00:00Z", "endedAt": "2026-01-15T10:08:00Z",
				"distance": {"value": 5.5, "unit": "km"},
				"averageSpeed": {"value": 33, "unit": "km/h"},
				"fuelUsed": {"value": 0.5, "unit": "L"}}`))
		})

		It("answers 404 no_trip when Ram has none, so the app hides the card", func() {
			ramTruck.lastTripError = uconnect.ErrNoTrip

			recorder := send(http.MethodGet, "/api/truck/trips/last", "", "")

			Expect(recorder.Code).To(Equal(http.StatusNotFound))
			Expect(errorCode(recorder)).To(Equal("no_trip"))
		})

		It("answers like the session does when Ram says no", func() {
			ramTruck.lastTripError = uconnect.ErrSessionExpired

			recorder := send(http.MethodGet, "/api/truck/trips/last", "", "")

			Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
			Expect(errorCode(recorder)).To(Equal("session_expired"))
		})
	})

	Describe("listing trips", func() {
		BeforeEach(func() {
			ramTruck.tripPage = truck.TripPage{
				Trips: []uconnect.Trip{{
					ID:        "42",
					StartedAt: time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
					EndedAt:   time.Date(2026, 1, 15, 10, 8, 0, 0, time.UTC),
					Distance:  &uconnect.Measurement{Value: 5.5, Unit: "km"},
				}},
				Next: 32,
			}
		})

		It("starts at the last trip and says where the next page starts", func() {
			recorder := send(http.MethodGet, "/api/truck/trips", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"trips": [{"id": "42",
				"startedAt": "2026-01-15T10:00:00Z", "endedAt": "2026-01-15T10:08:00Z",
				"distance": {"value": 5.5, "unit": "km"}}], "next": 32}`))
			Expect(ramTruck.tripsFrom).To(Equal([]int{0}))
		})

		It("says where the page starts and whether it asked Ram", func() {
			ramTruck.tripPage.From = 42
			ramTruck.tripPage.AskedRam = true

			recorder := send(http.MethodGet, "/api/truck/trips", "", "")

			Expect(recorder.Body.String()).To(ContainSubstring(`"from":42`))
			Expect(recorder.Body.String()).To(ContainSubstring(`"askedRam":true`))
		})

		It("says how many trips Ram held back, and logs why", func() {
			ramTruck.tripPage.Missing = 2
			ramTruck.tripPage.MissingBecause = errors.New("reading a trip: HTTP 429")

			recorder := send(http.MethodGet, "/api/truck/trips", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(ContainSubstring(`"missing":2`))
			Expect(recorder.Body.String()).NotTo(ContainSubstring("429"))
			Expect(logs.String()).To(ContainSubstring("Ram held back some trips"))
			Expect(logs.String()).To(ContainSubstring("HTTP 429"))
		})

		It("starts at the trip number it's given", func() {
			recorder := send(http.MethodGet, "/api/truck/trips?from=190", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(ramTruck.tripsFrom).To(Equal([]int{190}))
		})

		It("leaves out next on the last page", func() {
			ramTruck.tripPage = truck.TripPage{Trips: []uconnect.Trip{}}

			recorder := send(http.MethodGet, "/api/truck/trips", "", "")

			Expect(recorder.Body.String()).To(MatchJSON(`{"trips": []}`))
		})

		DescribeTable("turns down a trip number that isn't one",
			func(from string) {
				recorder := send(http.MethodGet, "/api/truck/trips?from="+from, "", "")

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorCode(recorder)).To(Equal("bad_trip_number"))
				Expect(ramTruck.tripsFrom).To(BeEmpty())
			},
			Entry("letters", "abc"),
			Entry("zero", "0"),
			Entry("below zero", "-5"),
			Entry("too big", "9007199254740992"),
			Entry("a path", "..%2F"),
		)

		It("gives the saved trips without waiting for Ram", func() {
			ramTruck.savedTripPage = truck.TripPage{Trips: []uconnect.Trip{{ID: "199"}}, Next: 198}

			recorder := send(http.MethodGet, "/api/truck/trips/saved", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"trips": [{"id": "199",
				"startedAt": "0001-01-01T00:00:00Z", "endedAt": "0001-01-01T00:00:00Z"}], "next": 198}`))
			Expect(ramTruck.tripsFrom).To(BeEmpty())
		})

		It("answers 503 storage_unavailable when the database lets it down", func() {
			ramTruck.savedTripsError = fmt.Errorf("reading the saved trips: %w", store.ErrUnavailable)

			recorder := send(http.MethodGet, "/api/truck/trips/saved", "", "")

			Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
			Expect(errorCode(recorder)).To(Equal("storage_unavailable"))
		})

		It("answers like the session does when saved trips can't be read", func() {
			ramTruck.savedTripsError = uconnect.ErrSignedOut

			recorder := send(http.MethodGet, "/api/truck/trips/saved", "", "")

			Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
		})

		It("answers like the session does when Ram says no", func() {
			ramTruck.tripsError = uconnect.ErrSessionExpired

			recorder := send(http.MethodGet, "/api/truck/trips", "", "")

			Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
			Expect(errorCode(recorder)).To(Equal("session_expired"))
		})
	})

	Describe("sending a command", func() {
		It("sends the action and answers with the command's ID", func() {
			recorder := send(http.MethodPost, "/api/truck/commands", "application/json", `{"action": "lock"}`)

			Expect(recorder.Code).To(Equal(http.StatusAccepted))
			Expect(recorder.Body.String()).To(MatchJSON(`{"commandId": "fake-command-id"}`))
			Expect(ramTruck.sent).To(Equal([]truck.Action{truck.Lock}))
			Expect(ramTruck.sentWithPIN).To(BeEmpty())
			Expect(logs.String()).To(ContainSubstring("action=lock command=fake-command-id"))
		})

		It("uses a PIN typed for this command and leaves the saved one alone", func() {
			recorder := send(http.MethodPost, "/api/truck/commands", "application/json",
				`{"action": "start", "pin": "1234"}`)

			Expect(recorder.Code).To(Equal(http.StatusAccepted))
			Expect(ramTruck.sent).To(BeEmpty())
			Expect(ramTruck.sentWithPIN).To(Equal([]sentCommandPIN{{action: truck.Start, pin: "1234"}}))
			Expect(logs.String()).To(ContainSubstring("action=start command=fake-command-id"))
			Expect(logs.String()).NotTo(ContainSubstring("1234"))
		})

		DescribeTable("refusing a PIN that isn't four digits without asking Ram",
			func(pin string) {
				recorder := send(http.MethodPost, "/api/truck/commands", "application/json",
					`{"action": "lock", "pin": "`+pin+`"}`)

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorCode(recorder)).To(Equal("invalid_pin"))
				Expect(ramTruck.sent).To(BeEmpty())
				Expect(ramTruck.sentWithPIN).To(BeEmpty())
			},
			Entry("too short", "123"),
			Entry("too long", "12345"),
			Entry("not digits", "12a4"),
		)

		It("refuses anything that isn't JSON, so other sites can't post a form here", func() {
			recorder := send(http.MethodPost, "/api/truck/commands", "text/plain", `{"action": "unlock"}`)

			Expect(recorder.Code).To(Equal(http.StatusUnsupportedMediaType))
			Expect(ramTruck.sent).To(BeEmpty())
		})

		DescribeTable("refusing bad commands without asking Ram",
			func(body, wantedCode string) {
				recorder := send(http.MethodPost, "/api/truck/commands", "application/json", body)

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorCode(recorder)).To(Equal(wantedCode))
				Expect(ramTruck.sent).To(BeEmpty())
			},
			Entry("broken JSON", `{"action":`, "bad_request"),
			Entry("a body too big to be a command", `{"action": "`+strings.Repeat("a", 2000)+`"}`, "bad_request"),
			Entry("an action the app doesn't offer", `{"action": "ROCLRPERSDATA"}`, "unknown_action"),
		)

		It("says when Ram refused the command", func() {
			ramTruck.sendError = uconnect.ErrCommandRefused

			recorder := send(http.MethodPost, "/api/truck/commands", "application/json", `{"action": "start"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadGateway))
			Expect(errorCode(recorder)).To(Equal("command_refused"))
		})
	})

	Describe("checking on a command", func() {
		It("says how the command is going, in Ram's words too", func() {
			ramTruck.commandProgress = uconnect.CommandProgress{State: uconnect.CommandPending, RamStatus: "QUEUED"}

			recorder := send(http.MethodGet, "/api/truck/commands/fake-command-id", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"state": "pending", "ramStatus": "QUEUED"}`))
			Expect(ramTruck.checkedCommands).To(Equal([]string{"fake-command-id"}))
		})

		It("logs Ram's word while the command is going, once each time it changes", func() {
			pollWith := func(ramStatus, source string) {
				ramTruck.commandProgress = uconnect.CommandProgress{
					State: uconnect.CommandPending, RamStatus: ramStatus, Source: source}
				send(http.MethodGet, "/api/truck/commands/fake-command-id", "", "")
			}

			pollWith("", "")
			pollWith("", "")
			pollWith("QUEUED", "last-status")
			pollWith("QUEUED", "last-status")
			pollWith("QUEUED", "status")
			pollWith("IN_PROGRESS", "status")

			Expect(strings.Count(logs.String(), "The truck's command is still going")).To(Equal(4))
			Expect(logs.String()).To(ContainSubstring(
				`"The truck's command is still going" command=fake-command-id ram_status="" source=""`))
			Expect(logs.String()).To(ContainSubstring(
				`"The truck's command is still going" command=fake-command-id ram_status=QUEUED source=last-status`))
			Expect(logs.String()).To(ContainSubstring(
				`"The truck's command is still going" command=fake-command-id ram_status=IN_PROGRESS source=status`))
			Expect(logs.String()).NotTo(ContainSubstring("The truck answered"))
		})

		It("logs Ram's answer once the command is done, and forgets the command", func() {
			send(http.MethodGet, "/api/truck/commands/fake-command-id", "", "")
			ramTruck.commandProgress = uconnect.CommandProgress{
				State: uconnect.CommandFailed, RamStatus: "FAILURE", Source: "notifications"}
			send(http.MethodGet, "/api/truck/commands/fake-command-id", "", "")
			ramTruck.commandProgress = uconnect.CommandProgress{State: uconnect.CommandPending}
			send(http.MethodGet, "/api/truck/commands/fake-command-id", "", "")

			Expect(logs.String()).To(ContainSubstring(`"The truck answered a command" command=fake-command-id ` +
				`result=failed ram_status=FAILURE source=notifications`))
			Expect(strings.Count(logs.String(), "The truck's command is still going")).To(Equal(2))
		})

		It("refuses a command ID that isn't a plain ID", func() {
			recorder := send(http.MethodGet, "/api/truck/commands/not.a%2Fplain.id", "", "")

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("bad_command_id"))
			Expect(ramTruck.checkedCommands).To(BeEmpty())
		})

		It("answers like the session does when Ram says no", func() {
			ramTruck.commandProgressError = uconnect.ErrSessionExpired

			recorder := send(http.MethodGet, "/api/truck/commands/fake-command-id", "", "")

			Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
			Expect(errorCode(recorder)).To(Equal("session_expired"))
		})
	})

	Describe("serving the PWA", func() {
		It("serves the files at the root", func() {
			recorder := send(http.MethodGet, "/", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			body, _ := io.ReadAll(recorder.Body)
			Expect(string(body)).To(ContainSubstring("ram-remote"))
		})
	})

	Describe("headers", func() {
		It("locks the page down to this server's own files", func() {
			recorder := send(http.MethodGet, "/", "", "")

			Expect(recorder.Header().Get("Content-Security-Policy")).To(ContainSubstring("default-src 'self'"))
			Expect(recorder.Header().Get("X-Content-Type-Options")).To(Equal("nosniff"))
			Expect(recorder.Header().Get("Referrer-Policy")).To(Equal("no-referrer"))
			Expect(recorder.Header().Get("Cache-Control")).To(BeEmpty())
		})

		It("tells browsers not to cache API answers", func() {
			recorder := send(http.MethodGet, "/api/session", "", "")

			Expect(recorder.Header().Get("Cache-Control")).To(Equal("no-store"))
		})
	})
})
