package server

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

var _ = Describe("Remembering Ram's word for each command", func() {
	var (
		words *commandWords
		now   time.Time
	)

	BeforeEach(func() {
		words = newCommandWords()
		now = time.Date(2026, 12, 8, 17, 40, 0, 0, time.UTC)
	})

	queued := uconnect.CommandProgress{State: uconnect.CommandPending, RamStatus: "QUEUED", Source: "last-status"}

	It("treats the first word for a command as news, and the same word again as not", func() {
		Expect(words.isNews("fake-command-id", queued, now)).To(BeTrue())
		Expect(words.isNews("fake-command-id", queued, now.Add(3*time.Second))).To(BeFalse())
	})

	It("treats the same word from another place as news", func() {
		words.isNews("fake-command-id", queued, now)
		fromStatus := queued
		fromStatus.Source = "status"

		Expect(words.isNews("fake-command-id", fromStatus, now)).To(BeTrue())
	})

	It("forgets a command once it's finished", func() {
		words.isNews("fake-command-id", queued, now)

		words.finished("fake-command-id")

		Expect(words.words).To(BeEmpty())
	})

	It("forgets commands it last heard about more than a quarter of an hour ago", func() {
		words.isNews("old-command-id", queued, now)
		words.isNews("recent-command-id", queued, now.Add(10*time.Minute))

		words.isNews("new-command-id", queued, now.Add(16*time.Minute))

		Expect(words.words).To(HaveLen(2))
		Expect(words.words).NotTo(HaveKey("old-command-id"))
	})

	It("never remembers more than its limit, dropping the one heard from longest ago", func() {
		for count := range mostCommandWords {
			words.isNews(fmt.Sprintf("command-%d", count), queued, now.Add(time.Duration(count)*time.Second))
		}
		words.isNews("command-0", queued, now.Add(time.Hour/60))

		words.isNews("one-too-many", queued, now.Add(2*time.Minute))

		Expect(words.words).To(HaveLen(mostCommandWords))
		Expect(words.words).To(HaveKey("command-0"))
		Expect(words.words).NotTo(HaveKey("command-1"))
		Expect(words.words).To(HaveKey("one-too-many"))
	})

	It("keeps hearing about a command it remembers even when full", func() {
		for count := range mostCommandWords {
			words.isNews(fmt.Sprintf("command-%d", count), queued, now)
		}

		Expect(words.isNews("command-5", queued, now)).To(BeFalse())
		Expect(words.words).To(HaveLen(mostCommandWords))
	})
})
