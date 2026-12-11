package uconnect_test

import (
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

// everyWayToPrint formats value the ways it could end up in a log line.
func everyWayToPrint(value any) string {
	return fmt.Sprintf("%v | %+v | %#v | %s", value, value, value, value)
}

var _ = Describe("Session", func() {
	It("never prints its login token", func() {
		session := uconnect.Session{UID: "fake-uid", LoginToken: "fake-login-token"}

		Expect(everyWayToPrint(session)).NotTo(ContainSubstring("fake-login-token"))
		Expect(everyWayToPrint(session)).To(ContainSubstring("redacted"))
	})
})

var _ = Describe("Credentials", func() {
	var credentials uconnect.Credentials
	expiresAt := time.Date(2026, 12, 8, 23, 0, 0, 0, time.UTC)

	BeforeEach(func() {
		credentials = uconnect.Credentials{
			AccessKeyID:     "FAKEACCESSKEY",
			SecretAccessKey: "fake-secret-key",
			SessionToken:    "fake-session-token",
			ExpiresAt:       expiresAt,
		}
	})

	Describe("ExpiresWithin", func() {
		It("is false while the credentials outlast the margin", func() {
			Expect(credentials.ExpiresWithin(5*time.Minute, expiresAt.Add(-6*time.Minute))).To(BeFalse())
		})

		It("is true once the margin reaches the expiry", func() {
			Expect(credentials.ExpiresWithin(5*time.Minute, expiresAt.Add(-5*time.Minute))).To(BeTrue())
		})

		It("is true after they've expired", func() {
			Expect(credentials.ExpiresWithin(0, expiresAt.Add(time.Second))).To(BeTrue())
		})
	})

	It("never prints its secret key or session token, only the expiry", func() {
		printed := everyWayToPrint(credentials)

		Expect(printed).NotTo(ContainSubstring("fake-secret-key"))
		Expect(printed).NotTo(ContainSubstring("fake-session-token"))
		Expect(strings.Count(printed, "expires 2026-12-08T23:00:00Z")).To(Equal(4))
	})
})

var _ = Describe("RamUS", func() {
	It("uses HTTPS for every endpoint", func() {
		endpoints := []string{
			uconnect.RamUS.LoginURL, uconnect.RamUS.TokenURL, uconnect.RamUS.CognitoURL,
			uconnect.RamUS.APIURL, uconnect.RamUS.PINURL,
		}
		for _, endpoint := range endpoints {
			Expect(endpoint).To(HavePrefix("https://"))
		}
	})
})
