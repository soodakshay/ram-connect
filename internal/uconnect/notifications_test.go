package uconnect_test

import (
	"context"
	"fmt"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

var _ = Describe("Reading the truck's notifications", func() {
	var (
		cloud  *fakeRamCloud
		api    *uconnect.VehicleAPI
		access uconnect.Access
		ctx    context.Context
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
		}
		ctx = context.Background()
	})

	// Shaped like the truck's answer on Dec 8, with every value made up.
	const truckNotifications = `{"notifications": {"items": [
		{"id": "gcv-fake-uid-0581-1700007370092-1", "vin": "FAKEVIN0000000001",
		 "timestamp": 1700007369500, "eventName": "Fake event", "read": false,
		 "correlationId": "fake-lock-id",
		 "notification": {
			"in-app": {"title": "Fake title for Fakename", "body": "Fake body at 12 Fake St", "criticality": "LOW"},
			"context": {"nickname": "Fake Truck", "firstName": "Fakename"},
			"data": {"roRequestId": "fake-lock-id", "response": "SUCCESS", "status": "SUCCESS",
			         "userId": "fake-uid", "notificationId": "S12_RO_DOOR_LOCK_SUCCESS"}}},
		{"timestamp": 1700005966906, "correlationId": "fake-vent-id",
		 "notification": {"data": {"roRequestId": "fake-vent-id", "response": "ERR_ACV_SOC",
		                           "notificationId": "S12_RO_ACV_FAILED_SOC"}}},
		{"timestamp": 1700000000000, "notification": {"data": {"notificationId": "FAKE_TRUCK_NOTE"}}}
	]}}`

	It("reads each one's time, kind, command and outcome, newest first as Ram sends them", func() {
		cloud.Answer(notificationsPath, answerWith(truckNotifications))

		notifications, err := api.Notifications(ctx, access, fakeVIN)

		Expect(err).NotTo(HaveOccurred())
		Expect(notifications).To(Equal([]uconnect.Notification{
			{Time: time.UnixMilli(1700007369500).UTC(), Kind: "S12_RO_DOOR_LOCK_SUCCESS", CommandID: "fake-lock-id",
				State: uconnect.CommandSucceeded, RamStatus: "SUCCESS"},
			{Time: time.UnixMilli(1700005966906).UTC(), Kind: "S12_RO_ACV_FAILED_SOC", CommandID: "fake-vent-id",
				State: uconnect.CommandFailed, RamStatus: "ERR_ACV_SOC"},
			{Time: time.UnixMilli(1700000000000).UTC(), Kind: "FAKE_TRUCK_NOTE"},
		}))
	})

	It("leaves out Ram's wording, which can name the owner, the truck and places", func() {
		cloud.Answer(notificationsPath, answerWith(truckNotifications))

		notifications, err := api.Notifications(ctx, access, fakeVIN)

		Expect(err).NotTo(HaveOccurred())
		printed := fmt.Sprintf("%#v", notifications)
		for _, private := range []string{"Fakename", "Fake Truck", "12 Fake St", "fake-uid", "FAKEVIN"} {
			Expect(printed).NotTo(ContainSubstring(private))
		}
	})

	It("has no time for a notification Ram didn't date", func() {
		cloud.Answer(notificationsPath, answerWith(`{"notifications": {"items": [
			{"notification": {"data": {"notificationId": "FAKE_TRUCK_NOTE"}}}]}}`))

		notifications, err := api.Notifications(ctx, access, fakeVIN)

		Expect(err).NotTo(HaveOccurred())
		Expect(notifications).To(HaveLen(1))
		Expect(notifications[0].Time.IsZero()).To(BeTrue())
	})

	It("is an empty list when there are none", func() {
		cloud.Answer(notificationsPath, answerWith(`{}`))

		notifications, err := api.Notifications(ctx, access, fakeVIN)

		Expect(err).NotTo(HaveOccurred())
		Expect(notifications).To(BeEmpty())
	})

	It("says what it was doing when Ram fails", func() {
		cloud.Answer(notificationsPath, answerWithStatus(http.StatusBadGateway))

		_, err := api.Notifications(ctx, access, fakeVIN)

		Expect(err).To(MatchError("reading the notifications: HTTP 502"))
	})
})
