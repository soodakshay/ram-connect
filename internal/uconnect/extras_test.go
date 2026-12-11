package uconnect_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

const (
	recallPath       = vehiclePrefix + "recall/"
	theftPath        = vehiclePrefix + "theft/status/"
	svlaStatusPath   = vehiclePrefix + "svla/status/"
	healthReportPath = vehiclePrefix + "vhr/"
)

// Recalls shaped like a real answer, with made-up
// campaigns and wording.
const fakeRecalls = `{"lastSystemUpdateTime": 1700000000000, "recallDetails": [
	{"fcaCampaignId": "Z99", "agencyCampaignId": "2026-000", "campaignStartTime": 1700000086298,
	 "campaignEndTime": 1899999999999, "campaignStatus": "INCOMPLETE", "campaignType": "Safety Recall",
	 "campaignDesc": "Fake rear seat buckle", "conditionAndRisk": "A fake buckle may not latch.",
	 "repairDescription": "A dealer replaces the fake buckle.", "ownerLetterUrl": "https://example.com/fake.pdf",
	 "ownerLetterUrlFr": "https://example.com/faux.pdf", "dismissStatus": true},
	{"fcaCampaignId": "Y11", "agencyCampaignId": "null", "campaignStatus": "Complete", "campaignDesc": "Fake wiper",
	 "campaignStartTime": 0, "dismissStatus": false}
]}`

// A health report shaped like the real one: groups of itemKey and value
// pairs, every value text.
const fakeHealthReport = `{"reportCard": {"vin": "FAKEVIN0000000001", "items": [
	{"itemKey": "wheelsAndSteering", "items": [{"itemKey": "tirePressureLF", "value": "36.0"}]},
	{"itemKey": "odometer", "value": "12345.000"},
	{"itemKey": "vehicleStatus", "items": [
		{"itemKey": "ABSIndLampStatus", "value": "0.0"},
		{"itemKey": "milLampStat", "value": "%s"},
		{"itemKey": "brakeFluid", "value": "0.0"}
	]},
	{"itemKey": "later", "items": [{"itemKey": "milLampStat", "value": "1.0"}]}
], "eventId": "FAKE_EVENT", "timestamp": 1700000900000, "latestVehicleUpdateTs": 1700000614051,
"isTPMSVehicle": true, "wheelCount": 4}}`

var _ = Describe("Reading the truck's extras", func() {
	var (
		cloud  *fakeRamCloud
		api    *uconnect.VehicleAPI
		access uconnect.Access
		ctx    context.Context
	)

	BeforeEach(func() {
		cloud = newFakeRamCloud()
		DeferCleanup(cloud.Close)
		api = uconnect.NewVehicleAPI(cloud.Brand(), &http.Client{}, &fakeClock{now: time.Now()})
		access = uconnect.Access{UID: "fake-uid", Credentials: uconnect.Credentials{AccessKeyID: "FAKEACCESSKEY"}}
		ctx = context.Background()
	})

	Describe("Recalls", func() {
		It("reads each campaign's numbers, kind, wording, start, status and whether it was dismissed", func() {
			cloud.Answer(recallPath, answerWith(fakeRecalls))

			recalls, err := api.Recalls(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(recalls).To(Equal([]uconnect.Recall{
				{
					ID: "Z99", RecallNumber: "2026-000", Kind: "Safety Recall", Title: "Fake rear seat buckle",
					ConditionAndRisk: "A fake buckle may not latch.", Repair: "A dealer replaces the fake buckle.",
					StartedOn: ptr(time.UnixMilli(1700000086298).UTC()), Status: "INCOMPLETE", Dismissed: true,
				},
				{ID: "Y11", Title: "Fake wiper", Status: "Complete"},
			}))
		})

		It("leaves out the owner letters, which it can't vouch for", func() {
			cloud.Answer(recallPath, answerWith(fakeRecalls))

			recalls, err := api.Recalls(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			encoded, err := json.Marshal(recalls)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(encoded)).NotTo(ContainSubstring("example.com"))
		})

		It("is an empty list when Ram lists none", func() {
			cloud.Answer(recallPath, answerWith(`{}`))

			recalls, err := api.Recalls(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(recalls).To(BeEmpty())
		})

		It("asks with a signed GET", func() {
			cloud.Answer(recallPath, answerWith(`{"recallDetails": []}`))

			_, err := api.Recalls(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			request, found := cloud.Request(recallPath)
			Expect(found).To(BeTrue())
			Expect(request.Method).To(Equal(http.MethodGet))
			Expect(request.Header.Get("Authorization")).To(ContainSubstring("FAKEACCESSKEY"))
		})

		It("says Ram doesn't offer recalls when it answers 404", func() {
			cloud.Answer(recallPath, answerWithStatus(http.StatusNotFound))

			_, err := api.Recalls(ctx, access, fakeVIN)

			Expect(err).To(MatchError(uconnect.ErrNotOffered))
		})

		It("names what it was doing when Ram has trouble", func() {
			cloud.Answer(recallPath, answerWithStatus(http.StatusBadGateway))

			_, err := api.Recalls(ctx, access, fakeVIN)

			Expect(err).To(MatchError(ContainSubstring("reading recalls: HTTP 502")))
			Expect(err).NotTo(MatchError(uconnect.ErrNotOffered))
		})
	})

	Describe("whether a recall is open", func() {
		It("is open until Ram calls it complete, whatever the case", func() {
			Expect(uconnect.Recall{Status: "INCOMPLETE"}.Open()).To(BeTrue())
			Expect(uconnect.Recall{}.Open()).To(BeTrue())
			Expect(uconnect.Recall{Status: "COMPLETE"}.Open()).To(BeFalse())
			Expect(uconnect.Recall{Status: " complete "}.Open()).To(BeFalse())
		})

		It("stays open when it was only dismissed in Ram's app", func() {
			Expect(uconnect.Recall{Status: "INCOMPLETE", Dismissed: true}.Open()).To(BeTrue())
		})
	})

	Describe("TheftAlarm", func() {
		It("says the alerts are on when Ram says NOTSUPPRESSED, as on Dec 8", func() {
			cloud.Answer(theftPath, answerWith(`{"suppressionStatus": "NOTSUPPRESSED", "suppressionDuration": "", "suppressionTimestamp": 0}`))

			alarm, err := api.TheftAlarm(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(alarm).To(Equal(uconnect.TheftAlarm{}))
		})

		It("says the alerts are paused, for how long and since when, for any other word", func() {
			cloud.Answer(theftPath, answerWith(`{"suppressionStatus": "SUPPRESSED", "suppressionDuration": "TWOHOURS", "suppressionTimestamp": 1700000086298}`))

			alarm, err := api.TheftAlarm(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(alarm).To(Equal(uconnect.TheftAlarm{
				AlertsPaused: true, PausedFor: "TWOHOURS", PausedSince: ptr(time.UnixMilli(1700000086298).UTC()),
			}))
		})

		It("leaves out a length and start Ram didn't give", func() {
			cloud.Answer(theftPath, answerWith(`{"suppressionStatus": "SUPPRESSED", "suppressionDuration": "", "suppressionTimestamp": 0}`))

			alarm, err := api.TheftAlarm(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(alarm).To(Equal(uconnect.TheftAlarm{AlertsPaused: true}))
		})

		It("can't tell without a status", func() {
			cloud.Answer(theftPath, answerWith(`{"suppressionStatus": null}`))

			_, err := api.TheftAlarm(ctx, access, fakeVIN)

			Expect(err).To(MatchError(uconnect.ErrUnreadable))
			Expect(err).To(MatchError(ContainSubstring("reading the theft alarm")))
		})

		It("says Ram doesn't offer it when it answers 404", func() {
			cloud.Answer(theftPath, answerWithStatus(http.StatusNotFound))

			_, err := api.TheftAlarm(ctx, access, fakeVIN)

			Expect(err).To(MatchError(uconnect.ErrNotOffered))
		})
	})

	Describe("StolenVehicleTracking", func() {
		It("is off when svlaStatus is false, as on Dec 8", func() {
			cloud.Answer(svlaStatusPath, answerWith(`{"svlaStatus": false, "activationTimestamp": 0}`))

			tracking, err := api.StolenVehicleTracking(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(tracking).To(Equal(uconnect.StolenVehicleTracking{}))
		})

		It("is on, since when Ram says, when svlaStatus is true", func() {
			cloud.Answer(svlaStatusPath, answerWith(`{"svlaStatus": true, "activationTimestamp": 1700000086298}`))

			tracking, err := api.StolenVehicleTracking(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(tracking).To(Equal(uconnect.StolenVehicleTracking{
				Active: true, Since: ptr(time.UnixMilli(1700000086298).UTC()),
			}))
		})

		It("leaves out a start time of zero", func() {
			cloud.Answer(svlaStatusPath, answerWith(`{"svlaStatus": "true", "activationTimestamp": 0}`))

			tracking, err := api.StolenVehicleTracking(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(tracking).To(Equal(uconnect.StolenVehicleTracking{Active: true}))
		})

		It("can't tell without svlaStatus", func() {
			cloud.Answer(svlaStatusPath, answerWith(`{"status": "INACTIVE"}`))

			_, err := api.StolenVehicleTracking(ctx, access, fakeVIN)

			Expect(err).To(MatchError(uconnect.ErrUnreadable))
		})

		It("names what it was doing when Ram has trouble", func() {
			cloud.Answer(svlaStatusPath, answerWithStatus(http.StatusInternalServerError))

			_, err := api.StolenVehicleTracking(ctx, access, fakeVIN)

			Expect(err).To(MatchError(ContainSubstring("reading stolen vehicle tracking: HTTP 500")))
		})
	})

	Describe("HealthReport", func() {
		DescribeTable("reads the check engine light from milLampStat, taking its first mention",
			func(value string, lit bool) {
				cloud.Answer(healthReportPath, answerWith(fmt.Sprintf(fakeHealthReport, value)))

				report, err := api.HealthReport(ctx, access, fakeVIN)

				Expect(err).NotTo(HaveOccurred())
				Expect(report.CheckEngineLight).To(HaveValue(Equal(lit)))
			},
			Entry("off as 0.0, as on Dec 8", "0.0", false),
			Entry("off as null, as on Dec 8", "null", false),
			Entry("on as 1", "1", true),
			Entry("on as 1.0", "1.0", true),
			Entry("on as ON", "on", true),
			Entry("on as true", "TRUE", true),
			Entry("off as anything else", "2.0", false),
		)

		It("dates it by the truck's latest update", func() {
			cloud.Answer(healthReportPath, answerWith(fmt.Sprintf(fakeHealthReport, "0.0")))

			report, err := api.HealthReport(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(report.ReportedAt).To(HaveValue(Equal(time.UnixMilli(1700000614051).UTC())))
		})

		It("dates it by the report itself when the truck's update time is missing", func() {
			cloud.Answer(healthReportPath, answerWith(`{"reportCard": {"items": [], "timestamp": 1700000900000, "latestVehicleUpdateTs": 0}}`))

			report, err := api.HealthReport(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(report.ReportedAt).To(HaveValue(Equal(time.UnixMilli(1700000900000).UTC())))
		})

		It("doesn't know about the check engine light when the report doesn't mention it", func() {
			cloud.Answer(healthReportPath, answerWith(`{"reportCard": {"items": [{"itemKey": "odometer", "value": "12345.000"}]}}`))

			report, err := api.HealthReport(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(report).To(Equal(uconnect.HealthReport{}))
		})

		It("says Ram doesn't offer it when it answers 404", func() {
			cloud.Answer(healthReportPath, answerWithStatus(http.StatusNotFound))

			_, err := api.HealthReport(ctx, access, fakeVIN)

			Expect(err).To(MatchError(uconnect.ErrNotOffered))
		})

		It("names what it was doing when Ram has trouble", func() {
			cloud.Answer(healthReportPath, answerWithStatus(http.StatusBadGateway))

			_, err := api.HealthReport(ctx, access, fakeVIN)

			Expect(err).To(MatchError(ContainSubstring("reading the health report: HTTP 502")))
		})
	})

	Describe("trailer tires in the status", func() {
		BeforeEach(func() {
			cloud.Answer(remoteStatusPath, answerWith(`{}`))
			cloud.Answer(locationPath, answerWith(`{}`))
		})

		It("lists the tires beyond the truck's four under Ram's own codes", func() {
			cloud.Answer(statusV3Path, answerWith(`{"vehicleInfo": {"tyrePressure": [
				{"type": "FL", "pressure": {"value": "250", "unit": "kPa"}, "warning": false, "status": "NORMAL"},
				{"type": "TFL", "pressure": {"value": "380", "unit": "kPa"}, "warning": false, "status": "NORMAL"},
				{"type": "TRL", "pressure": {"value": "null", "unit": "kPa"}, "warning": true, "status": "LOW"},
				{"type": "", "pressure": {"value": "300", "unit": "kPa"}}
			]}}`))

			status, err := api.Status(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(status.Tires).To(HaveLen(1))
			Expect(status.TrailerTires).To(Equal([]uconnect.Tire{
				{Position: "TFL", Pressure: &uconnect.Measurement{Value: 380, Unit: "kPa"}, Status: "NORMAL"},
				{Position: "TRL", Warning: true, Status: "LOW"},
			}))
		})

		It("has none when Ram lists only the truck's four, as on Dec 8", func() {
			cloud.Answer(statusV3Path, answerWith(`{"vehicleInfo": {"tyrePressure": [
				{"type": "FL"}, {"type": "FR"}, {"type": "RL"}, {"type": "RR"}
			]}}`))

			status, err := api.Status(ctx, access, fakeVIN)

			Expect(err).NotTo(HaveOccurred())
			Expect(status.TrailerTires).To(BeNil())
		})
	})
})
