package uconnect_test

import (
	"context"
	"errors"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

const (
	fakeVIN           = "FAKEVIN0000000001"
	vehicleListPath   = "/api/v4/accounts/fake-uid/vehicles/"
	vehiclePrefix     = "/api/v1/accounts/fake-uid/vehicles/" + fakeVIN + "/"
	statusV3Path      = "/api/v3/accounts/fake-uid/vehicles/" + fakeVIN + "/status/"
	statusV4Path      = "/api/v4/accounts/fake-uid/vehicles/" + fakeVIN + "/status/"
	remoteStatusPath  = vehiclePrefix + "remote/status/"
	locationPath      = vehiclePrefix + "location/lastknown/"
	pinPath           = "/mfa/v1/accounts/fake-uid/ignite/pin/authenticate/"
	lastStatusPath    = vehiclePrefix + "remote/fake-command-id/last-status/"
	operationPath     = vehiclePrefix + "remote/fake-command-id/status/"
	notificationsPath = vehiclePrefix + "notifications/"
)

var _ = Describe("VehicleAPI", func() {
	var (
		cloud   *fakeRamCloud
		api     *uconnect.VehicleAPI
		access  uconnect.Access
		vehicle uconnect.Vehicle
		ctx     context.Context
	)

	BeforeEach(func() {
		cloud = newFakeRamCloud()
		DeferCleanup(cloud.Close)
		clock := &fakeClock{now: time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC)}
		api = uconnect.NewVehicleAPI(cloud.Brand(), &http.Client{}, clock)
		access = uconnect.Access{
			UID: "fake-uid",
			Credentials: uconnect.Credentials{
				AccessKeyID:     "FAKEACCESSKEY",
				SecretAccessKey: "fake-secret-key",
				SessionToken:    "fake-session-token",
			},
			PIN: "1234",
		}
		vehicle = uconnect.Vehicle{VIN: fakeVIN, SDP: "IGNITE"}
		ctx = context.Background()
	})

	It("leaves the caller's HTTP client alone", func() {
		callerClient := &http.Client{}
		uconnect.NewVehicleAPI(cloud.Brand(), callerClient, &fakeClock{})

		Expect(callerClient.CheckRedirect).To(BeNil())
	})

	Describe("Vehicles", func() {
		It("lists the vehicles on the account", func() {
			cloud.Answer(vehicleListPath, answerWith(`{"vehicles": [
				{"vin": "FAKEVIN0000000001", "nickname": "Big Red", "make": "RAM",
				 "modelDescription": "1500 Limited", "model": "DT", "year": 2026, "sdp": "IGNITE",
				 "vehicleImageURL": null},
				{"vin": "FAKEVIN0000000002", "make": "RAM", "model": "1500", "year": "2019"},
				{"nickname": "no VIN, so not a vehicle we can use"}
			]}`))

			vehicles, err := api.Vehicles(ctx, access)

			Expect(err).NotTo(HaveOccurred())
			Expect(vehicles).To(Equal([]uconnect.Vehicle{
				{VIN: "FAKEVIN0000000001", Nickname: "Big Red", Make: "RAM", Model: "1500 Limited", Year: 2026, SDP: "IGNITE"},
				{VIN: "FAKEVIN0000000002", Make: "RAM", Model: "1500", Year: 2019},
			}))
		})

		It("asks for every vehicle with signed web-portal headers", func() {
			cloud.Answer(vehicleListPath, answerWith(`{"vehicles": []}`))

			_, err := api.Vehicles(ctx, access)

			Expect(err).NotTo(HaveOccurred())
			request, _ := cloud.Request(vehicleListPath)
			Expect(request.Method).To(Equal(http.MethodGet))
			Expect(request.URL.Query()).To(HaveKeyWithValue("stage", []string{"ALL"}))
			Expect(request.URL.Query()).To(HaveKeyWithValue("sdp", []string{"ALL"}))
			Expect(request.URL.Query()).To(HaveKeyWithValue("brand", []string{"ALL"}))
			Expect(request.Header.Get("X-Api-Key")).To(Equal("fake-api-key"))
			Expect(request.Header.Get("X-Clientapp-Name")).To(Equal("CWP"))
			Expect(request.Header.Get("X-Amz-Date")).To(Equal("20261208T200000Z"))
			Expect(request.Header.Get("X-Amz-Security-Token")).To(Equal("fake-session-token"))
			Expect(request.Header.Get("Authorization")).To(HavePrefix(
				"AWS4-HMAC-SHA256 Credential=FAKEACCESSKEY/20261208/us-east-1/execute-api/aws4_request, "))
		})

		It("says what went wrong when Ram answers with an error", func() {
			cloud.Answer(vehicleListPath, answerWithStatus(http.StatusInternalServerError))

			_, err := api.Vehicles(ctx, access)

			Expect(err).To(MatchError("listing vehicles: HTTP 500"))
			var httpError *uconnect.HTTPError
			Expect(errors.As(err, &httpError)).To(BeTrue())
			Expect(httpError.StatusCode).To(Equal(http.StatusInternalServerError))
		})

		It("doesn't follow redirects", func() {
			cloud.Answer(vehicleListPath, func(writer http.ResponseWriter, request *http.Request) {
				http.Redirect(writer, request, "/elsewhere", http.StatusTemporaryRedirect)
			})

			_, err := api.Vehicles(ctx, access)

			Expect(err).To(MatchError("listing vehicles: HTTP 307"))
			_, followed := cloud.Request("/elsewhere")
			Expect(followed).To(BeFalse())
		})

		It("fails cleanly when the API address is broken", func() {
			brokenBrand := cloud.Brand()
			brokenBrand.APIURL = "http://[::1"
			brokenAPI := uconnect.NewVehicleAPI(brokenBrand, &http.Client{}, &fakeClock{})

			_, err := brokenAPI.Vehicles(ctx, access)

			Expect(err).To(MatchError(ContainSubstring("listing vehicles:")))
		})
	})

	Describe("Status", func() {
		Context("when the truck reports everything", func() {
			BeforeEach(func() {
				cloud.Answer(statusV3Path, answerWith(`{"vehicleInfo": {
					"odometer": {"odometer": {"value": "12345", "unit": "km"}},
					"fuel": {"fuelAmountLevel": 62, "isFuelLevelLow": false,
					         "distanceToEmpty": {"value": "480", "unit": "km"}},
					"tyrePressure": [
						{"type": "RR", "pressure": {"value": "250", "unit": "kPa"}, "warning": "false"},
						{"type": "FL", "pressure": {"value": 248.5, "unit": "kPa"}, "warning": false},
						{"type": "FR", "pressure": {"value": "250", "unit": "kPa"}, "warning": true},
						{"type": "RL", "pressure": {"value": "251", "unit": "kPa"}, "warning": "FALSE"}
					]},
					"timestamp": 1765224000000}`))
				cloud.Answer(remoteStatusPath, answerWith(`{
					"doors": {"driver": {"status": "LOCKED"}, "passenger": {"status": "UNLOCKED"},
					          "leftRear": {"status": "locked"}, "rightRear": {"status": "LOCKED"}},
					"engine": {"status": "OFF"}, "evRunning": {"status": "OFF"},
					"timestamp": 1765227600000}`))
				cloud.Answer(locationPath, answerWith(`{"latitude": 10.5, "longitude": "20.25",
					"isLocationApprox": false, "timeStamp": 1765220000000}`))
			})

			It("reads the doors, engine, fuel, tires, odometer and location", func() {
				status, err := api.Status(ctx, access, fakeVIN)

				Expect(err).NotTo(HaveOccurred())
				Expect(status.Doors).To(Equal([]uconnect.Door{
					{Name: "driver", Locked: true}, {Name: "passenger", Locked: false},
					{Name: "leftRear", Locked: true}, {Name: "rightRear", Locked: true},
				}))
				Expect(status.EngineOn).To(HaveValue(BeFalse()))
				Expect(status.Fuel).To(Equal(uconnect.Fuel{
					Percent: ptr(62.0), Low: false, Range: &uconnect.Measurement{Value: 480, Unit: "km"},
					ReportedAt: ptr(time.UnixMilli(1765224000000).UTC()),
				}))
				Expect(status.Tires).To(Equal([]uconnect.Tire{
					{Position: "frontLeft", Pressure: &uconnect.Measurement{Value: 248.5, Unit: "kPa"}},
					{Position: "frontRight", Pressure: &uconnect.Measurement{Value: 250, Unit: "kPa"}, Warning: true},
					{Position: "rearLeft", Pressure: &uconnect.Measurement{Value: 251, Unit: "kPa"}},
					{Position: "rearRight", Pressure: &uconnect.Measurement{Value: 250, Unit: "kPa"}},
				}))
				Expect(status.Odometer).To(Equal(&uconnect.Measurement{Value: 12345, Unit: "km"}))
				Expect(status.Location).To(Equal(&uconnect.Location{
					Latitude: 10.5, Longitude: 20.25, UpdatedAt: ptr(time.UnixMilli(1765220000000).UTC()),
				}))
			})

			It("dates the status by the newest of its parts", func() {
				status, err := api.Status(ctx, access, fakeVIN)

				Expect(err).NotTo(HaveOccurred())
				Expect(status.UpdatedAt).To(HaveValue(Equal(time.UnixMilli(1765227600000).UTC())))
			})

			It("dates the doors by the time the truck reported them", func() {
				status, err := api.Status(ctx, access, fakeVIN)

				Expect(err).NotTo(HaveOccurred())
				Expect(status.DoorsReportedAt).To(HaveValue(Equal(time.UnixMilli(1765227600000).UTC())))
			})

			It("gives no doors time when the report said nothing about the doors", func() {
				cloud.Answer(remoteStatusPath, answerWith(`{"engine": {"status": "ON"}, "timestamp": 1765227600000}`))

				status, err := api.Status(ctx, access, fakeVIN)

				Expect(err).NotTo(HaveOccurred())
				Expect(status.DoorsReportedAt).To(BeNil())
			})

			It("dates the engine by the time the truck reported it", func() {
				status, err := api.Status(ctx, access, fakeVIN)

				Expect(err).NotTo(HaveOccurred())
				Expect(status.EngineReportedAt).To(HaveValue(Equal(time.UnixMilli(1765227600000).UTC())))
			})

			It("gives no engine time when the report said nothing about the engine", func() {
				cloud.Answer(remoteStatusPath, answerWith(`{"doors": {"driver": {"status": "LOCKED"}}, "timestamp": 1765227600000}`))

				status, err := api.Status(ctx, access, fakeVIN)

				Expect(err).NotTo(HaveOccurred())
				Expect(status.EngineOn).To(BeNil())
				Expect(status.EngineReportedAt).To(BeNil())
			})

			It("says the engine is on when it is", func() {
				cloud.Answer(remoteStatusPath, answerWith(`{"engine": {"status": "ON"}}`))

				status, err := api.Status(ctx, access, fakeVIN)

				Expect(err).NotTo(HaveOccurred())
				Expect(status.EngineOn).To(HaveValue(BeTrue()))
			})
		})

		Context("when the truck reports its health, shaped like the real answer (Dec 8)", func() {
			BeforeEach(func() {
				cloud.Answer(statusV3Path, answerWith(`{"vehicleInfo": {
					"ibs3_soc": "62", "ibs3_vbatt": "14.75",
					"batteryInfo": {"batteryStateOfCharge": "null", "batteryStatus": "0",
					                "batteryVoltage": {"unit": "volts", "value": "14.55"}},
					"oilLevel": {"oilLevel": 90}, "oilPressure": "144",
					"engineoiltemperature": 82, "enginewatertemp": 88, "transmissiontemperature": "32.0",
					"daysToService": "null", "distanceToService": {"distanceToService": {"unit": "km", "value": "null"}},
					"absfailsts": 0, "brakefluidlevelsts": 0, "eps_stat": 1, "transmissionfailsts": 0,
					"fuel": {"fuelAmountLevel": 71, "fuelAmount": {"unit": "l", "value": "86.0"}},
					"tyrePressure": [
						{"type": "FL", "pressure": {"value": "248", "unit": "kPa"}, "status": "NORMAL", "warning": false},
						{"type": "FR", "pressure": {"value": "190", "unit": "kPa"}, "status": "LOW", "warning": true}
					]},
					"timestamp": 1765224000000}`))
				cloud.Answer(remoteStatusPath, answerWith(`{}`))
			})

			It("reads the battery sensor, oil, temperatures and warning lights, dated by the report", func() {
				status, err := api.Status(ctx, access, fakeVIN)

				Expect(err).NotTo(HaveOccurred())
				Expect(status.Health).To(Equal(&uconnect.Health{
					BatteryCharge:           ptr(62.0),
					BatteryVolts:            ptr(14.75),
					OilLevel:                ptr(90.0),
					OilPressure:             &uconnect.Measurement{Value: 144, Unit: "kPa"},
					OilTemperature:          &uconnect.Measurement{Value: 82, Unit: "°C"},
					CoolantTemperature:      &uconnect.Measurement{Value: 88, Unit: "°C"},
					TransmissionTemperature: &uconnect.Measurement{Value: 32, Unit: "°C"},
					Checks: []uconnect.SystemCheck{
						{Name: "abs"}, {Name: "brakeFluid"}, {Name: "powerSteering", Warning: true}, {Name: "transmission"},
					},
					ReportedAt: ptr(time.UnixMilli(1765224000000).UTC()),
				}))
			})

			It("reads the litres in the tank and each tire's own word", func() {
				status, err := api.Status(ctx, access, fakeVIN)

				Expect(err).NotTo(HaveOccurred())
				Expect(status.Fuel.Amount).To(Equal(&uconnect.Measurement{Value: 86, Unit: "l"}))
				Expect(status.Tires).To(Equal([]uconnect.Tire{
					{Position: "frontLeft", Pressure: &uconnect.Measurement{Value: 248, Unit: "kPa"}, Status: "NORMAL"},
					{Position: "frontRight", Pressure: &uconnect.Measurement{Value: 190, Unit: "kPa"}, Warning: true, Status: "LOW"},
				}))
			})
		})

		It("takes the battery from batteryInfo when the battery sensor isn't there", func() {
			cloud.Answer(statusV3Path, answerWith(`{"vehicleInfo": {"batteryInfo": {
				"batteryStateOfCharge": "70", "batteryVoltage": {"unit": "volts", "value": "12.6"}}}}`))
			cloud.Answer(remoteStatusPath, answerWith(`{}`))

			status, err := api.Status(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(status.Health).To(Equal(&uconnect.Health{BatteryCharge: ptr(70.0), BatteryVolts: ptr(12.6)}))
		})

		It("reads when the next service is due", func() {
			cloud.Answer(statusV3Path, answerWith(`{"vehicleInfo": {"daysToService": 120,
				"distanceToService": {"distanceToService": {"unit": "km", "value": "5000"}}}}`))
			cloud.Answer(remoteStatusPath, answerWith(`{}`))

			status, err := api.Status(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(status.Health).To(Equal(&uconnect.Health{
				ServiceInDays: ptr(120.0), ServiceIn: &uconnect.Measurement{Value: 5000, Unit: "km"},
			}))
		})

		Context("when the truck leaves things out", func() {
			BeforeEach(func() {
				cloud.Answer(statusV3Path, answerWith(`{"vehicleInfo": {
					"fuel": {"fuelAmountLevel": "null", "isFuelLevelLow": "maybe",
					         "distanceToEmpty": {"value": "NaN", "unit": "km"}},
					"tyrePressure": [{"type": "FL", "pressure": {"value": "null", "unit": "kPa"}, "warning": 1}]},
					"timestamp": "null"}`))
				cloud.Answer(remoteStatusPath, answerWith(`{
					"doors": {"driver": {"status": "NA"}, "passenger": {"status": ""}},
					"engine": {"status": "null"}}`))
				cloud.Answer(locationPath, answerWithStatus(http.StatusForbidden))
			})

			It("leaves out what it doesn't know instead of guessing", func() {
				status, err := api.Status(ctx, access, fakeVIN)

				Expect(err).NotTo(HaveOccurred())
				Expect(status).To(Equal(uconnect.Status{
					Doors: []uconnect.Door{},
					Tires: []uconnect.Tire{{Position: "frontLeft"}},
				}))
			})
		})

		It("leaves out a location that has no longitude", func() {
			cloud.Answer(statusV3Path, answerWith(`{}`))
			cloud.Answer(remoteStatusPath, answerWith(`{}`))
			cloud.Answer(locationPath, answerWith(`{"latitude": 10.5}`))

			status, err := api.Status(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(status.Location).To(BeNil())
		})

		It("tries the newer status version when the older one isn't there", func() {
			cloud.Answer(statusV3Path, answerWithStatus(http.StatusNotFound))
			cloud.Answer(statusV4Path, answerWith(`{"vehicleInfo": {"fuel": {"fuelAmountLevel": "40"}}}`))
			cloud.Answer(remoteStatusPath, answerWith(`{}`))

			status, err := api.Status(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(status.Fuel.Percent).To(HaveValue(Equal(40.0)))
		})

		It("gives up when neither status version is there", func() {
			cloud.Answer(statusV3Path, answerWithStatus(http.StatusBadRequest))
			cloud.Answer(statusV4Path, answerWithStatus(http.StatusBadGateway))

			_, err := api.Status(ctx, access, fakeVIN)

			Expect(err).To(MatchError("reading the status: HTTP 502"))
		})

		It("doesn't try another version when Ram is simply failing", func() {
			cloud.Answer(statusV3Path, answerWithStatus(http.StatusInternalServerError))

			_, err := api.Status(ctx, access, fakeVIN)

			Expect(err).To(MatchError("reading the status: HTTP 500"))
			_, triedV4 := cloud.Request(statusV4Path)
			Expect(triedV4).To(BeFalse())
		})

		It("fails when the doors and engine can't be read", func() {
			cloud.Answer(statusV3Path, answerWith(`{}`))
			cloud.Answer(remoteStatusPath, answerWithStatus(http.StatusInternalServerError))

			_, err := api.Status(ctx, access, fakeVIN)

			Expect(err).To(MatchError("reading the doors and engine: HTTP 500"))
		})

		It("keeps the VIN out of its errors", func() {
			cloud.Answer(statusV3Path, answerWith(`not json`))

			_, err := api.Status(ctx, access, fakeVIN)

			Expect(err).To(MatchError(ContainSubstring("reading the status: decoding the answer")))
			Expect(err.Error()).NotTo(ContainSubstring(fakeVIN))
		})

		It("keeps the VIN and account out of network errors, which quote the URL", func() {
			cloud.Close()

			_, err := api.Status(ctx, access, fakeVIN)

			Expect(err).To(MatchError(HavePrefix("reading the status: GET 127.0.0.1:")))
			Expect(err.Error()).NotTo(ContainSubstring(fakeVIN))
			Expect(err.Error()).NotTo(ContainSubstring("fake-uid"))
		})
	})

	Describe("CheckPIN", func() {
		It("checks the PIN it's given, not the one in access, and sends the truck nothing", func() {
			cloud.Answer(pinPath, answerWith(`{"token": "fake-pin-token", "expiry": 300000}`))

			Expect(api.CheckPIN(ctx, access, vehicle, "9876")).To(Succeed())

			request, _ := cloud.Request(pinPath)
			Expect(request.JSON()).To(Equal(map[string]any{"pin": "OTg3Ng=="}))
			_, sent := cloud.Request(vehiclePrefix + "remote/")
			Expect(sent).To(BeFalse())
		})

		It("says when Ram turns the PIN down", func() {
			cloud.Answer(pinPath, answerWithStatus(http.StatusForbidden))

			err := api.CheckPIN(ctx, access, vehicle, "9876")

			Expect(err).To(MatchError(uconnect.ErrPINRejected))
			Expect(err.Error()).NotTo(ContainSubstring("9876"))
		})

		It("doesn't ask Ram about an empty PIN", func() {
			err := api.CheckPIN(ctx, access, vehicle, "")

			Expect(err).To(MatchError(uconnect.ErrPINRequired))
			_, checkedPIN := cloud.Request(pinPath)
			Expect(checkedPIN).To(BeFalse())
		})
	})

	Describe("SendCommand", func() {
		BeforeEach(func() {
			cloud.Answer(pinPath, answerWith(`{"token": "fake-pin-token", "expiry": 300000}`))
		})

		DescribeTable("sends each command to its endpoint with a fresh PIN token",
			func(command uconnect.Command, path, name string) {
				cloud.Answer(path, answerWith(`{"correlationId": "fake-command-id", "responseStatus": "pending"}`))

				commandID, err := api.SendCommand(ctx, access, vehicle, command)

				Expect(err).NotTo(HaveOccurred())
				Expect(commandID).To(Equal("fake-command-id"))
				request, _ := cloud.Request(path)
				Expect(request.Method).To(Equal(http.MethodPost))
				Expect(request.JSON()).To(Equal(map[string]any{"command": name, "pinAuth": "fake-pin-token"}))
				Expect(request.Header.Get("X-Api-Key")).To(Equal("fake-api-key"))
				Expect(request.Header.Get("Authorization")).To(HavePrefix("AWS4-HMAC-SHA256 Credential=FAKEACCESSKEY/"))
			},
			Entry("lock", uconnect.LockDoors, vehiclePrefix+"remote/", "RDL"),
			Entry("unlock", uconnect.UnlockDoors, vehiclePrefix+"remote/", "RDU"),
			Entry("start", uconnect.StartEngine, vehiclePrefix+"remote/", "REON"),
			Entry("stop", uconnect.StopEngine, vehiclePrefix+"remote/", "REOFF"),
			Entry("honk and flash", uconnect.HonkAndFlash, vehiclePrefix+"remote/", "HBLF"),
			Entry("ventilate", uconnect.Ventilate, "/api/v2/accounts/fake-uid/vehicles/"+fakeVIN+"/remote/", "ACV"),
			Entry("locate", uconnect.Locate, vehiclePrefix+"location/", "VF"),
		)

		It("checks the PIN, base64-encoded in the body, with the PIN service's key", func() {
			cloud.Answer(vehiclePrefix+"remote/", answerWith(`{"correlationId": "fake-command-id"}`))

			_, err := api.SendCommand(ctx, access, vehicle, uconnect.LockDoors)

			Expect(err).NotTo(HaveOccurred())
			request, _ := cloud.Request(pinPath)
			Expect(request.JSON()).To(Equal(map[string]any{"pin": "MTIzNA=="}))
			Expect(request.URL.RawQuery).To(BeEmpty())
			Expect(request.Header.Get("X-Api-Key")).To(Equal("fake-pin-api-key"))
			Expect(request.Header.Get("Authorization")).To(HavePrefix("AWS4-HMAC-SHA256 Credential=FAKEACCESSKEY/"))
		})

		It("uses the ignite platform for a vehicle that doesn't name one", func() {
			cloud.Answer(vehiclePrefix+"remote/", answerWith(`{"correlationId": "fake-command-id"}`))

			_, err := api.SendCommand(ctx, access, uconnect.Vehicle{VIN: fakeVIN}, uconnect.LockDoors)

			Expect(err).NotTo(HaveOccurred())
			_, checkedPIN := cloud.Request(pinPath)
			Expect(checkedPIN).To(BeTrue())
		})

		Context("when Ram turns down the PIN", func() {
			BeforeEach(func() {
				cloud.Answer(pinPath, answerWithStatus(http.StatusUnauthorized))
			})

			It("says so and doesn't send the command", func() {
				_, err := api.SendCommand(ctx, access, vehicle, uconnect.UnlockDoors)

				Expect(err).To(MatchError(uconnect.ErrPINRejected))
				Expect(err).To(MatchError(ContainSubstring("sending RDU: checking the PIN")))
				_, sent := cloud.Request(vehiclePrefix + "remote/")
				Expect(sent).To(BeFalse())
			})
		})

		It("doesn't blame the PIN when the PIN service is down", func() {
			cloud.Answer(pinPath, answerWithStatus(http.StatusServiceUnavailable))

			_, err := api.SendCommand(ctx, access, vehicle, uconnect.LockDoors)

			Expect(err).To(MatchError("sending RDL: checking the PIN: HTTP 503"))
			Expect(err).NotTo(MatchError(uconnect.ErrPINRejected))
		})

		It("fails when the PIN check gives no token", func() {
			cloud.Answer(pinPath, answerWith(`{"expiry": 300000}`))

			_, err := api.SendCommand(ctx, access, vehicle, uconnect.LockDoors)

			Expect(err).To(MatchError("sending RDL: checking the PIN: ram answered without a token"))
		})

		It("sends nothing, not even the PIN check, when no PIN is set", func() {
			access.PIN = ""

			_, err := api.SendCommand(ctx, access, vehicle, uconnect.LockDoors)

			Expect(err).To(MatchError(uconnect.ErrPINRequired))
			_, checkedPIN := cloud.Request(pinPath)
			Expect(checkedPIN).To(BeFalse())
		})

		It("reports Ram's HTTP status when the command can't be sent", func() {
			cloud.Answer(vehiclePrefix+"remote/", answerWithStatus(http.StatusForbidden))

			_, err := api.SendCommand(ctx, access, vehicle, uconnect.LockDoors)

			Expect(err).To(MatchError("sending RDL: HTTP 403"))
		})

		DescribeTable("treats an answer without a go-ahead as refused",
			func(answer, wantedText string) {
				cloud.Answer(vehiclePrefix+"remote/", answerWith(answer))

				_, err := api.SendCommand(ctx, access, vehicle, uconnect.LockDoors)

				Expect(err).To(MatchError(uconnect.ErrCommandRefused))
				Expect(err).To(MatchError(ContainSubstring(wantedText)))
			},
			Entry("no correlation ID", `{}`, `status ""`),
			Entry("a failed response status", `{"correlationId": "fake-command-id", "responseStatus": "failure"}`, `status "failure"`),
			Entry("a rejected request status", `{"correlationId": "fake-command-id", "requestStatus": "REJECTED"}`, `status "REJECTED"`),
		)
	})

})

var _ = Describe("Vehicle", func() {
	It("goes by its nickname when it has one", func() {
		Expect(uconnect.Vehicle{Nickname: "Big Red", Make: "RAM", Model: "1500"}.DisplayName()).To(Equal("Big Red"))
	})

	It("goes by make and model otherwise", func() {
		Expect(uconnect.Vehicle{Make: "RAM", Model: "1500 Limited"}.DisplayName()).To(Equal("RAM 1500 Limited"))
	})
})

func ptr[T any](value T) *T {
	return &value
}
