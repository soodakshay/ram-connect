package server

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"

	"ram-connect/internal/auth"
	"ram-connect/internal/receipt"
	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
	"ram-connect/internal/warmup"
	"ram-connect/internal/warmup/schedule"
)

// PasskeyService registers and checks the device's passkeys before a
// command. *auth.Service is the real one; nil turns passkeys off.
type PasskeyService interface {
	Available() bool
	Origin() string
	BeginRegistration(ctx context.Context, deviceHash []byte) (*protocol.CredentialCreation, error)
	FinishRegistration(ctx context.Context, deviceHash []byte, request *http.Request) error
	BeginAssertion(ctx context.Context, deviceHash []byte, action string) (*protocol.CredentialAssertion, error)
	FinishAssertion(ctx context.Context, deviceHash []byte, action string, request *http.Request) (string, time.Time, error)
	ConsumeToken(token string, deviceHash []byte, action string) error
	List(ctx context.Context, deviceHash []byte) ([]auth.PasskeyView, error)
	Delete(ctx context.Context, deviceHash []byte, credentialID string) error
	DeleteForDevice(ctx context.Context, deviceHash []byte) error
}

// RamSession is the signed-in Ram account. *uconnect.SessionKeeper is the
// real one.
type RamSession interface {
	SignIn(ctx context.Context, email, password string) error
	SignOut(ctx context.Context) error
	Access(ctx context.Context) (uconnect.Access, error)
}

// Truck is the truck on the signed-in account. *truck.Truck is the real one.
type Truck interface {
	Overview(ctx context.Context) (truck.Overview, error)
	Send(ctx context.Context, action truck.Action) (string, error)
	SendWithPIN(ctx context.Context, action truck.Action, pin string) (string, error)
	CommandProgress(ctx context.Context, commandID string) (uconnect.CommandProgress, error)
	Image(ctx context.Context) (uconnect.Image, error)
	Map(ctx context.Context) ([]byte, error)
	LastTrip(ctx context.Context) (uconnect.Trip, error)
	SavedTrips(ctx context.Context, below int) (truck.TripPage, error)
	TripMap(ctx context.Context, tripNumber int, size truck.TripMapSize) ([]byte, error)
	Battery(ctx context.Context, view truck.BatteryView) (truck.BatteryReport, error)
	Extras(ctx context.Context) (truck.Extras, error)
	Stats(ctx context.Context, now time.Time) (truck.Stats, error)
	Insights(ctx context.Context, now time.Time) (truck.Insights, error)
	Activity(ctx context.Context) (truck.Activity, error)
	Warmup(ctx context.Context) (warmup.View, error)
	SaveWarmup(ctx context.Context, plan schedule.Plan) (warmup.View, error)
	Plate(ctx context.Context) (store.Plate, error)
	SetPlate(ctx context.Context, plate store.Plate) (store.Plate, error)
	SetPIN(ctx context.Context, pin string) error
	TripTags(ctx context.Context) (map[int]store.TripTag, error)
	SetTripTag(ctx context.Context, number int, tag store.TripTag) (store.TripTag, error)
	MileageLog(ctx context.Context, from, to time.Time, onlyWork bool) (truck.MileageLog, error)
	Fuel(ctx context.Context, now time.Time) (truck.FuelReport, error)
	SetFillUp(ctx context.Context, id int64, change truck.FillUpChange) error
	AddFillUp(ctx context.Context, added truck.NewFillUp) error
	SetFuelSettings(ctx context.Context, settings store.FuelSettings) (store.FuelSettings, error)
	Service(ctx context.Context, now time.Time) (truck.ServiceReport, error)
	SetServiceItem(ctx context.Context, id int64, change truck.ServiceChange) (store.ServiceItem, error)
	AddServiceItem(ctx context.Context, change truck.ServiceChange) (store.ServiceItem, error)
	RecordService(ctx context.Context, itemID int64, done truck.ServiceDone) (truck.ServiceDone, error)
	ForgetServiceRecord(ctx context.Context, recordID int64) error
	ScanReceipt(ctx context.Context, photo []byte, fillUpID *int64) (receipt.ScanView, error)
	Receipts(ctx context.Context, now time.Time) (receipt.ScanList, error)
	ForgetReceipt(ctx context.Context, id int64) error
}

// The PWA only loads files from this server, so anything else is refused.
const contentSecurityPolicy = "default-src 'self'; img-src 'self' data:; base-uri 'none'; " +
	"form-action 'self'; frame-ancestors 'none'"

// New returns the handler for the whole app: the JSON API under /api/ and
// the PWA's files everywhere else. Only signing in is open to any browser;
// the rest of the API needs the device cookie signing in hands out.
func New(ramSession RamSession, ramTruck Truck, deviceStore DeviceStore, passkeys PasskeyService, webFiles fs.FS, logger *slog.Logger) http.Handler {
	devices := deviceList{
		store:  deviceStore,
		secure: passkeys != nil && passkeys.Available(),
		logger: logger,
	}
	sessions := sessionAPI{ramSession: ramSession, devices: devices, passkeys: passkeys, logger: logger}
	truckCalls := truckAPI{ramTruck: ramTruck, passkeys: passkeys, commandWords: newCommandWords(), logger: logger}
	passkeyCalls := passkeyAPI{passkeys: passkeys, logger: logger}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/session", sessions.signIn)
	mux.Handle("GET /api/session", devices.require(sessions.status))
	mux.Handle("DELETE /api/session", devices.require(sessions.signOut))
	mux.Handle("PUT /api/session/pin", devices.require(truckCalls.setPIN))
	mux.Handle("GET /api/passkeys", devices.require(passkeyCalls.list))
	mux.Handle("POST /api/passkeys/options", devices.require(passkeyCalls.registrationOptions))
	mux.Handle("POST /api/passkeys", devices.require(passkeyCalls.finishRegistration))
	mux.Handle("DELETE /api/passkeys/{id}", devices.require(passkeyCalls.delete))
	mux.Handle("POST /api/passkeys/assert/options", devices.require(passkeyCalls.assertionOptions))
	mux.Handle("POST /api/passkeys/assert", devices.require(passkeyCalls.finishAssertion))
	mux.Handle("GET /api/truck", devices.require(truckCalls.overview))
	mux.Handle("GET /api/truck/image", devices.require(truckCalls.image))
	mux.Handle("GET /api/truck/map", devices.require(truckCalls.streetMap))
	mux.Handle("GET /api/truck/battery", devices.require(truckCalls.battery))
	mux.Handle("GET /api/truck/trips/last", devices.require(truckCalls.lastTrip))
	mux.Handle("GET /api/truck/trips/saved", devices.require(truckCalls.savedTrips))
	mux.Handle("GET /api/truck/trips/{number}/map", devices.require(truckCalls.tripMap))
	mux.Handle("GET /api/truck/trips/tags", devices.require(truckCalls.tripTags))
	mux.Handle("PUT /api/truck/trips/{number}/tag", devices.require(truckCalls.saveTripTag))
	mux.Handle("GET /api/truck/mileage.csv", devices.require(truckCalls.mileageCSV))
	mux.Handle("GET /api/truck/mileage", devices.require(truckCalls.mileageLog))
	mux.Handle("GET /api/truck/extras", devices.require(truckCalls.extras))
	mux.Handle("GET /api/truck/stats", devices.require(truckCalls.stats))
	mux.Handle("GET /api/truck/insights", devices.require(truckCalls.insights))
	mux.Handle("GET /api/truck/fuel", devices.require(truckCalls.fuel))
	mux.Handle("PUT /api/truck/fuel/fill-ups/{id}", devices.require(truckCalls.setFillUp))
	mux.Handle("POST /api/truck/fuel/fill-ups", devices.require(truckCalls.addFillUp))
	mux.Handle("PUT /api/truck/fuel/settings", devices.require(truckCalls.saveFuelSettings))
	mux.Handle("POST /api/truck/fuel/receipts", devices.require(truckCalls.scanReceipt))
	mux.Handle("GET /api/truck/fuel/receipts", devices.require(truckCalls.receipts))
	mux.Handle("DELETE /api/truck/fuel/receipts/{id}", devices.require(truckCalls.forgetReceipt))
	mux.Handle("GET /api/truck/service", devices.require(truckCalls.service))
	mux.Handle("PUT /api/truck/service/items/{id}", devices.require(truckCalls.setServiceItem))
	mux.Handle("POST /api/truck/service/items", devices.require(truckCalls.addServiceItem))
	mux.Handle("POST /api/truck/service/items/{id}/done", devices.require(truckCalls.recordService))
	mux.Handle("DELETE /api/truck/service/records/{id}", devices.require(truckCalls.forgetServiceRecord))
	mux.Handle("POST /api/truck/commands", devices.require(truckCalls.send))
	mux.Handle("GET /api/truck/commands/{id}", devices.require(truckCalls.commandProgress))
	mux.Handle("GET /api/truck/activity", devices.require(truckCalls.activity))
	mux.Handle("GET /api/truck/warmup", devices.require(truckCalls.warmup))
	mux.Handle("PUT /api/truck/warmup", devices.require(truckCalls.saveWarmup))
	mux.Handle("GET /api/truck/plate", devices.require(truckCalls.plate))
	mux.Handle("PUT /api/truck/plate", devices.require(truckCalls.savePlate))
	appFiles := http.FileServerFS(webFiles)
	mux.HandleFunc("GET /app-shell.json", newAppShellAPI(webFiles, logger).list)
	mux.Handle("GET /"+serviceWorkerFile, noCache(appFiles))
	mux.Handle("GET /", appFiles)
	return withSecurityHeaders(mux)
}

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		header := writer.Header()
		header.Set("Content-Security-Policy", contentSecurityPolicy)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(request.URL.Path, "/api/") {
			header.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(writer, request)
	})
}
