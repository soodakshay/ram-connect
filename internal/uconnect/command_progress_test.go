package uconnect_test

import (
	"context"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

// answerAfter answers like handler once delay has passed, unless the caller
// gives up first.
func answerAfter(delay time.Duration, handler http.HandlerFunc) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		select {
		case <-time.After(delay):
			handler(writer, request)
		case <-request.Context().Done():
		}
	}
}

// neverAnswer holds the request until the caller gives up on it.
func neverAnswer(_ http.ResponseWriter, request *http.Request) {
	<-request.Context().Done()
}

var _ = Describe("Checking on a command", func() {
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

	checkOnCommand := func() (uconnect.CommandProgress, error) {
		return api.CommandProgress(ctx, access, fakeVIN, "fake-command-id")
	}

	It("asks all three places Ram reports commands", func() {
		_, _ = checkOnCommand()

		for _, path := range []string{lastStatusPath, operationPath, notificationsPath} {
			_, asked := cloud.Request(path)
			Expect(asked).To(BeTrue(), path)
		}
	})

	It("reports a command done as soon as one place says so, without waiting on the slow ones", func() {
		cloud.Answer(lastStatusPath, answerWith(`{"status": "SUCCESS"}`))
		cloud.Answer(operationPath, neverAnswer)
		cloud.Answer(notificationsPath, neverAnswer)
		started := time.Now()

		progress, err := checkOnCommand()

		Expect(err).NotTo(HaveOccurred())
		Expect(progress).To(Equal(uconnect.CommandProgress{
			State: uconnect.CommandSucceeded, RamStatus: "SUCCESS", Source: "last-status"}))
		Expect(time.Since(started)).To(BeNumerically("<", 5*time.Second))
	})

	It("takes a failure from the operation status when last-status doesn't know the command", func() {
		cloud.Answer(lastStatusPath, answerWithStatus(http.StatusNotFound))
		cloud.Answer(operationPath, answerWith(`{"responseStatus": "failed"}`))

		progress, err := checkOnCommand()

		Expect(err).NotTo(HaveOccurred())
		Expect(progress).To(Equal(uconnect.CommandProgress{
			State: uconnect.CommandFailed, RamStatus: "failed", Source: "status"}))
	})

	It("finds the command among the truck's notifications when neither status knows it", func() {
		cloud.Answer(notificationsPath, answerWith(`{"notifications": {"items": [
			{"correlationId": "another-command", "notification": {"data": {"status": "failure"}}},
			{"correlationId": "fake-command-id", "notification": {"data": {"status": "success"}}}
		]}}`))

		progress, err := checkOnCommand()

		Expect(err).NotTo(HaveOccurred())
		Expect(progress).To(Equal(uconnect.CommandProgress{
			State: uconnect.CommandSucceeded, RamStatus: "success", Source: "notifications"}))
	})

	Context("with notifications shaped like the truck's (Dec 8)", func() {
		It("reads a success from the notification's status", func() {
			cloud.Answer(notificationsPath, answerWith(`{"notifications": {"items": [
				{"correlationId": "fake-command-id", "notification": {"data": {
					"roRequestId": "fake-command-id", "response": "SUCCESS", "status": "SUCCESS",
					"notificationId": "S12_RO_DOOR_LOCK_SUCCESS"}}}
			]}}`))

			progress, err := checkOnCommand()

			Expect(err).NotTo(HaveOccurred())
			Expect(progress).To(Equal(uconnect.CommandProgress{
				State: uconnect.CommandSucceeded, RamStatus: "SUCCESS", Source: "notifications"}))
		})

		It("reads a failure that comes with only a reason, and keeps the reason", func() {
			cloud.Answer(notificationsPath, answerWith(`{"notifications": {"items": [
				{"correlationId": "fake-command-id", "notification": {"data": {
					"roRequestId": "fake-command-id", "response": "ERR_ACV_SOC",
					"notificationId": "S12_RO_ACV_FAILED_SOC"}}}
			]}}`))

			progress, err := checkOnCommand()

			Expect(err).NotTo(HaveOccurred())
			Expect(progress).To(Equal(uconnect.CommandProgress{
				State: uconnect.CommandFailed, RamStatus: "ERR_ACV_SOC", Source: "notifications"}))
		})
	})

	It("takes a done word that comes in after the others said the command was still going", func() {
		cloud.Answer(lastStatusPath, answerWith(`{"status": "QUEUED"}`))
		cloud.Answer(operationPath, answerAfter(100*time.Millisecond, answerWith(`{"responseStatus": "COMPLETED"}`)))

		progress, err := checkOnCommand()

		Expect(err).NotTo(HaveOccurred())
		Expect(progress).To(Equal(uconnect.CommandProgress{
			State: uconnect.CommandSucceeded, RamStatus: "COMPLETED", Source: "status"}))
	})

	Context("while the command is still going", func() {
		DescribeTable("gives Ram's word from the first place that had one, whichever answered first",
			func(lastStatusDelay, operationDelay time.Duration) {
				cloud.Answer(lastStatusPath, answerAfter(lastStatusDelay, answerWith(`{"status": "PENDING"}`)))
				cloud.Answer(operationPath, answerAfter(operationDelay, answerWith(`{"responseStatus": "IN_PROGRESS"}`)))
				cloud.Answer(notificationsPath, answerWith(`{"notifications": {"items": [
					{"correlationId": "fake-command-id", "notification": {"data": {}}}
				]}}`))

				progress, err := checkOnCommand()

				Expect(err).NotTo(HaveOccurred())
				Expect(progress).To(Equal(uconnect.CommandProgress{
					State: uconnect.CommandPending, RamStatus: "PENDING", Source: "last-status"}))
			},
			Entry("last-status answering first", time.Duration(0), 100*time.Millisecond),
			Entry("last-status answering last", 100*time.Millisecond, time.Duration(0)),
		)

		It("gives a later place's word when the earlier ones had none", func() {
			cloud.Answer(lastStatusPath, answerWith(`{}`))
			cloud.Answer(operationPath, answerWith(`{"responseStatus": "QUEUED"}`))

			progress, err := checkOnCommand()

			Expect(err).NotTo(HaveOccurred())
			Expect(progress).To(Equal(uconnect.CommandProgress{
				State: uconnect.CommandPending, RamStatus: "QUEUED", Source: "status"}))
		})

		It("reports pending with no word when the places that answered had none", func() {
			cloud.Answer(lastStatusPath, answerWithStatus(http.StatusInternalServerError))
			cloud.Answer(operationPath, answerWith(`{}`))

			progress, err := checkOnCommand()

			Expect(err).NotTo(HaveOccurred())
			Expect(progress).To(Equal(uconnect.CommandProgress{State: uconnect.CommandPending}))
		})

		It("stops waiting on a place that hangs once the time for the check is up", func() {
			var stopWaiting context.CancelFunc
			ctx, stopWaiting = context.WithTimeout(ctx, 300*time.Millisecond)
			DeferCleanup(stopWaiting)
			cloud.Answer(lastStatusPath, neverAnswer)
			cloud.Answer(operationPath, answerWith(`{"responseStatus": "QUEUED"}`))
			started := time.Now()

			progress, err := checkOnCommand()

			Expect(err).NotTo(HaveOccurred())
			Expect(progress).To(Equal(uconnect.CommandProgress{
				State: uconnect.CommandPending, RamStatus: "QUEUED", Source: "status"}))
			Expect(time.Since(started)).To(BeNumerically("<", 5*time.Second))
		})
	})

	Context("when no place answers", func() {
		It("fails with the first place's trouble", func() {
			cloud.Answer(lastStatusPath, answerWithStatus(http.StatusInternalServerError))

			_, err := checkOnCommand()

			Expect(err).To(MatchError("checking on the command: HTTP 500"))
		})

		It("fails as too slow when every place hangs", func() {
			var stopWaiting context.CancelFunc
			ctx, stopWaiting = context.WithTimeout(ctx, 200*time.Millisecond)
			DeferCleanup(stopWaiting)
			cloud.Answer(lastStatusPath, neverAnswer)
			cloud.Answer(operationPath, neverAnswer)
			cloud.Answer(notificationsPath, neverAnswer)

			_, err := checkOnCommand()

			Expect(err).To(MatchError(context.DeadlineExceeded))
			Expect(err).To(MatchError(ContainSubstring("checking on the command")))
		})
	})
})
