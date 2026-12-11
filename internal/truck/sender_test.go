package truck_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/truck"
)

var _ = Describe("Who sent a command", func() {
	It("is the app when nothing says otherwise", func() {
		Expect(truck.SenderOf(context.Background())).To(Equal(truck.SenderApp))
	})

	It("is the schedule when the schedule marked it", func() {
		scheduled := truck.WithSender(context.Background(), truck.SenderSchedule)
		Expect(truck.SenderOf(scheduled)).To(Equal(truck.SenderSchedule))
	})
})
