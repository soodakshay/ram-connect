package truck_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

var _ = Describe("Setting the PIN", func() {
	var (
		keeper     *fakeKeeper
		ramAPI     *fakeRamAPI
		ramTruck   *truck.Truck
		clock      *activityClock
		ctx        context.Context
		errRamDown = errors.New("connection refused")
		errDBDown  = errors.New("database is down")
		pinRefused = fmt.Errorf("checking the PIN: %w", uconnect.ErrPINRejected)
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid"}}
		ramAPI = &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: "FAKEVIN0000000001"}}}
		ramTruck = truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
		clock = &activityClock{now: time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC)}
		ramTruck.WatchPINAttempts(clock)
		ctx = context.Background()
	})

	tryWrongPINs := func(count int) {
		ramAPI.pinCheckError = pinRefused
		for range count {
			Expect(ramTruck.SetPIN(ctx, "0000")).To(MatchError(uconnect.ErrPINRejected))
		}
	}

	It("checks the PIN with Ram, then keeps it, without sending the truck anything", func() {
		Expect(ramTruck.SetPIN(ctx, "1234")).To(Succeed())

		Expect(ramAPI.checkedPINs).To(Equal([]string{"1234"}))
		Expect(keeper.pinsSet).To(Equal([]string{"1234"}))
		Expect(ramAPI.sent).To(BeEmpty())
	})

	It("keeps the old PIN when Ram turns the new one down", func() {
		ramAPI.pinCheckError = pinRefused

		err := ramTruck.SetPIN(ctx, "9999")

		Expect(err).To(MatchError(uconnect.ErrPINRejected))
		Expect(keeper.pinsSet).To(BeEmpty())
	})

	It("passes on trouble reaching Ram without counting it as a wrong PIN", func() {
		ramAPI.pinCheckError = errRamDown
		for range 4 {
			Expect(ramTruck.SetPIN(ctx, "1234")).To(MatchError(errRamDown))
		}

		ramAPI.pinCheckError = nil
		Expect(ramTruck.SetPIN(ctx, "1234")).To(Succeed())
	})

	It("passes on why there's no access", func() {
		keeper.accessError = uconnect.ErrSessionExpired

		Expect(ramTruck.SetPIN(ctx, "1234")).To(MatchError(uconnect.ErrSessionExpired))
		Expect(ramAPI.checkedPINs).To(BeEmpty())
	})

	It("says when the PIN Ram took couldn't be kept", func() {
		keeper.setPINError = errDBDown

		Expect(ramTruck.SetPIN(ctx, "1234")).To(MatchError(errDBDown))
	})

	Context("after three wrong PINs within a quarter of an hour", func() {
		BeforeEach(func() {
			tryWrongPINs(3)
			ramAPI.pinCheckError = nil
		})

		It("doesn't ask Ram about another one", func() {
			err := ramTruck.SetPIN(ctx, "1234")

			Expect(err).To(MatchError(truck.ErrPINAttempts))
			Expect(ramAPI.checkedPINs).To(HaveLen(3))
		})

		It("tries again once the oldest is a quarter of an hour old", func() {
			clock.now = clock.now.Add(15 * time.Minute)

			Expect(ramTruck.SetPIN(ctx, "1234")).To(Succeed())
		})
	})

	It("starts counting afresh after a right PIN", func() {
		tryWrongPINs(2)
		ramAPI.pinCheckError = nil
		Expect(ramTruck.SetPIN(ctx, "1234")).To(Succeed())

		tryWrongPINs(2)

		ramAPI.pinCheckError = nil
		Expect(ramTruck.SetPIN(ctx, "1234")).To(Succeed())
	})

	It("counts a PIN Ram turned down when a command went out", func() {
		keeper.access.PIN = "0000"
		ramAPI.commandError = fmt.Errorf("sending RDL: %w", uconnect.ErrPINRejected)
		_, _ = ramTruck.Send(ctx, truck.Lock)
		tryWrongPINs(2)

		ramAPI.pinCheckError = nil
		Expect(ramTruck.SetPIN(ctx, "1234")).To(MatchError(truck.ErrPINAttempts))
	})

	It("counts a PIN Ram turned down when the user typed it for a command", func() {
		ramAPI.commandError = fmt.Errorf("sending RDL: %w", uconnect.ErrPINRejected)
		_, _ = ramTruck.SendWithPIN(ctx, truck.Lock, "0000")
		tryWrongPINs(2)

		_, err := ramTruck.SendWithPIN(ctx, truck.Lock, "1234")
		Expect(err).To(MatchError(truck.ErrPINAttempts))
		Expect(ramAPI.sent).To(HaveLen(1))
	})

	It("starts counting afresh after a right PIN typed for a command", func() {
		tryWrongPINs(2)
		ramAPI.pinCheckError = nil
		_, err := ramTruck.SendWithPIN(ctx, truck.Lock, "1234")
		Expect(err).NotTo(HaveOccurred())

		tryWrongPINs(2)
		ramAPI.pinCheckError = nil
		Expect(ramTruck.SetPIN(ctx, "1234")).To(Succeed())
	})
})
