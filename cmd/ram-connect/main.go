package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"ram-connect/internal/alexa"
	"ram-connect/internal/auth"
	"ram-connect/internal/config"
	"ram-connect/internal/receipt"
	"ram-connect/internal/server"
	"ram-connect/internal/store"
	"ram-connect/internal/streetmap"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
	"ram-connect/internal/warmup"
	"ram-connect/web"
)

// Ram's services usually answer in a second or two; this stops a hung call
// from holding a request forever.
const ramTimeout = 30 * time.Second

// A tile is tens of kilobytes; one that takes longer than this isn't coming.
const tileTimeout = 15 * time.Second

// The receipt reader is a vision model on the home server: seconds for a
// photo, longer while it loads itself. The queue gives each read its own
// limit too; this only stops a hung connection.
const receiptReaderTimeout = 5 * time.Minute

// main only wires the pieces from internal/ together and starts the server.
func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	settings, err := config.Load(os.Getenv)
	if err != nil {
		logger.Error("ram-connect can't start", "error", err)
		os.Exit(1)
	}

	state := openState(settings, logger)

	ramClient := &http.Client{Timeout: ramTimeout}
	authenticator := uconnect.NewAuthenticator(uconnect.RamUS, ramClient)
	ramSession := uconnect.NewSessionKeeper(authenticator, uconnect.SystemClock{}, state, logger)
	if restored, err := ramSession.Restore(context.Background()); err != nil {
		logger.Error("Couldn't restore the Ram session; sign in again", "error", err)
	} else if restored {
		logger.Info("Picked up the Ram session saved before the restart")
	}
	vehicleAPI := uconnect.NewVehicleAPI(uconnect.RamUS, ramClient, uconnect.SystemClock{})
	mapMaker, err := streetmap.NewMaker(&http.Client{Timeout: tileTimeout}, settings.MapTileURL,
		settings.MapUserAgent, uconnect.SystemClock{})
	if err != nil {
		logger.Error("ram-connect can't start: check RAM_CONNECT_MAP_TILE_URL", "error", err)
		os.Exit(1)
	}
	ramTruck := truck.New(ramSession, vehicleAPI, state, mapMaker)
	ramTruck.ReadExtrasWith(vehicleAPI, uconnect.SystemClock{})
	ramTruck.WatchBattery(state, uconnect.SystemClock{}, logger)
	ramTruck.WatchFuel(state, uconnect.SystemClock{}, logger)
	ramTruck.KeepActivity(vehicleAPI, state, uconnect.SystemClock{}, logger)
	ramTruck.KeepPlates(state)
	ramTruck.KeepTripTags(state)
	ramTruck.KeepService(state, uconnect.SystemClock{})
	ramTruck.SyncTrips(truck.RealWaiter{}, uconnect.SystemClock{}, logger)
	go ramTruck.RunTripSync(context.Background())
	warmups := scheduleWarmups(settings, ramTruck, state, logger)
	receipts := readReceipts(settings, ramTruck, state, logger)

	passkeys, err := auth.New(passkeyStore{state}, settings.PublicURL, logger)
	if err != nil {
		logger.Error("ram-connect can't start: check RAM_CONNECT_PUBLIC_URL", "error", err)
		os.Exit(1)
	}

	httpServer := &http.Server{
		Addr: settings.ListenAddress,
		Handler: withAlexa(settings, ramTruck, logger,
			server.New(ramSession, truckForServer{ramTruck, warmups, receipts}, state, passkeys, web.Files, logger)),
		ReadHeaderTimeout: 10 * time.Second,
	}

	logger.Info("ram-connect is up", "address", settings.ListenAddress, "keeps_state", settings.KeepsState())
	logger.Warn("plain HTTP and no Tailscale checks yet: only the cookie from signing in guards the truck. " +
		"From other devices, use this machine's Tailscale IP so the password and cookie travel encrypted")
	if err := httpServer.ListenAndServe(); err != nil {
		logger.Error("ram-connect stopped", "error", err)
		os.Exit(1)
	}
}

// appState is everything the server keeps: devices, the Ram session and
// trips. *store.Postgres and *store.Memory both are one.
type appState interface {
	server.DeviceStore
	uconnect.SessionStore
	truck.TripStore
	truck.BatteryStore
	truck.FuelStore
	truck.CommandLog
	truck.PlateStore
	truck.TripTagStore
	truck.ServiceStore
	warmup.Store
	receipt.Store
	SavePasskey(ctx context.Context, passkey store.Passkey) error
	PasskeysForDevice(ctx context.Context, deviceHash []byte) ([]store.Passkey, error)
	UpdatePasskeyUse(ctx context.Context, credentialID []byte, signCount uint32, usedAt time.Time) error
	DeletePasskey(ctx context.Context, credentialID, deviceHash []byte) error
	DeletePasskeysForDevice(ctx context.Context, deviceHash []byte) error
}

// passkeyStore adapts the app's store to what auth needs, so auth stays
// free of the store's own types.
type passkeyStore struct {
	state appState
}

func (s passkeyStore) SavePasskey(ctx context.Context, passkey auth.Passkey) error {
	return s.state.SavePasskey(ctx, store.Passkey{
		CredentialID: passkey.CredentialID,
		DeviceHash:   passkey.DeviceHash,
		Name:         passkey.Name,
		Credential:   passkey.Credential,
		CreatedAt:    passkey.CreatedAt,
		LastUsedAt:   passkey.LastUsedAt,
	})
}

func (s passkeyStore) PasskeysForDevice(ctx context.Context, deviceHash []byte) ([]auth.Passkey, error) {
	saved, err := s.state.PasskeysForDevice(ctx, deviceHash)
	if err != nil {
		return nil, err
	}
	passkeys := make([]auth.Passkey, len(saved))
	for index, passkey := range saved {
		passkeys[index] = auth.Passkey{
			CredentialID: passkey.CredentialID,
			DeviceHash:   passkey.DeviceHash,
			Name:         passkey.Name,
			Credential:   passkey.Credential,
			CreatedAt:    passkey.CreatedAt,
			LastUsedAt:   passkey.LastUsedAt,
		}
	}
	return passkeys, nil
}

func (s passkeyStore) UpdatePasskeyUse(ctx context.Context, credentialID []byte, signCount uint32, usedAt time.Time) error {
	return s.state.UpdatePasskeyUse(ctx, credentialID, signCount, usedAt)
}

func (s passkeyStore) DeletePasskey(ctx context.Context, credentialID, deviceHash []byte) error {
	return s.state.DeletePasskey(ctx, credentialID, deviceHash)
}

func (s passkeyStore) DeletePasskeysForDevice(ctx context.Context, deviceHash []byte) error {
	return s.state.DeletePasskeysForDevice(ctx, deviceHash)
}

// truckForServer is the truck, its morning warm-up plan and its receipt
// scans, which the server reaches through the same interface. Scheduler and
// Queue both have a Run, which nothing calls through here.
type truckForServer struct {
	*truck.Truck
	*warmup.Scheduler
	*receipt.Queue
}

// scheduleWarmups starts the warm-up scheduler. Nothing tells it the
// outside temperature yet (Ram's status has none), so it skips every
// warm-up; and unless RAM_CONNECT_WARMUP_SENDS is on it never sends.
// While it's off the scheduler doesn't run at all, so nothing reads Ram
// in the background (the parked truck's battery, Dec 15); the plan can
// still be saved and shown.
func scheduleWarmups(settings config.Config, ramTruck *truck.Truck, state appState, logger *slog.Logger) *warmup.Scheduler {
	scheduler := warmup.New(warmup.Parts{
		Truck: ramTruck, Store: state, Clock: warmup.SystemClock{}, Sends: settings.WarmupSends, Logger: logger,
	})
	if !settings.WarmupSends {
		logger.Info("The warm-up doesn't run while RAM_CONNECT_WARMUP_SENDS is off, so it reads nothing from Ram")
		return scheduler
	}
	logger.Warn("RAM_CONNECT_WARMUP_SENDS is on: the morning warm-up may start the truck by itself")
	go scheduler.Run(context.Background())
	return scheduler
}

// readReceipts starts the queue that reads fuel receipts' photos. Without
// RAM_CONNECT_RECEIPT_READER_URL scanning is off and the app hides it.
func readReceipts(settings config.Config, ramTruck *truck.Truck, state appState, logger *slog.Logger) *receipt.Queue {
	parts := receipt.Parts{Store: state, Truck: ramTruck, Clock: receipt.SystemClock{}, Logger: logger}
	if settings.ReceiptReaderURL != "" {
		model, err := receipt.NewVisionModel(&http.Client{Timeout: receiptReaderTimeout},
			settings.ReceiptReaderURL, settings.ReceiptReaderModel)
		if err != nil {
			logger.Error("ram-connect can't start: check RAM_CONNECT_RECEIPT_READER_URL", "error", err)
			os.Exit(1)
		}
		parts.Model = model
		logger.Info("Fuel receipts are read by a vision model", "model", settings.ReceiptReaderModel)
	}
	queue := receipt.New(parts)
	go queue.Run(context.Background())
	return queue
}

// openState uses Postgres when a database is set (the listen address is
// 0.0.0.0:8080 by default, the owner's call, Dec 8). Without one everything is
// kept in memory and lost on restart.
func openState(settings config.Config, logger *slog.Logger) appState {
	if !settings.KeepsState() {
		logger.Warn("no RAM_CONNECT_DATABASE_URL: sign-ins and trips are kept in memory and lost on restart")
		return store.NewMemory()
	}
	postgres, err := store.OpenPostgres(context.Background(), settings.DatabaseURL, settings.SealingKey)
	if err != nil {
		logger.Error("Couldn't open the database (for local runs, start it with `make db`)", "error", err)
		os.Exit(1)
	}
	return postgres
}

// withAlexa adds the owner's Alexa skill at POST /alexa when
// RAM_CONNECT_ALEXA_SKILL_ID is set. It's the one path that takes requests
// without the device cookie: Amazon's signature and the skill ID guard it
// instead, and it can only lock, stop, or start with the voice PIN.
func withAlexa(settings config.Config, ramTruck *truck.Truck, logger *slog.Logger, app http.Handler) http.Handler {
	if settings.AlexaSkillID == "" {
		return app
	}
	skill := alexa.New(alexa.Parts{
		Truck:      ramTruck,
		Signatures: alexa.NewSignatureChecker(&http.Client{}, time.Now),
		SkillID:    settings.AlexaSkillID,
		StartPIN:   settings.AlexaStartPIN,
		Now:        time.Now,
		Logger:     logger,
	})
	logger.Info("Alexa can lock the truck and stop the engine", "starts", settings.AlexaStartPIN != "")
	routes := http.NewServeMux()
	routes.Handle("POST /alexa", skill)
	routes.Handle("/", app)
	return routes
}
