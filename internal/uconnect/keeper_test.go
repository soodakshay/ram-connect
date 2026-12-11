package uconnect_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

// fakeRamLogin answers like Ram's login services would, from whatever the
// test sets, and counts the calls.
type fakeRamLogin struct {
	signInError      error
	mintAnswers      []mintAnswer
	signInEmails     []string
	signInPasswords  []string
	mintedForSession []uconnect.Session
}

type mintAnswer struct {
	credentials uconnect.Credentials
	err         error
}

func (f *fakeRamLogin) SignIn(_ context.Context, email, password string) (uconnect.Session, error) {
	f.signInEmails = append(f.signInEmails, email)
	f.signInPasswords = append(f.signInPasswords, password)
	if f.signInError != nil {
		return uconnect.Session{}, f.signInError
	}
	return uconnect.Session{UID: "fake-uid", LoginToken: "fake-login-token"}, nil
}

// MintCredentials hands out the queued answers in order and repeats the last
// one once the queue runs out.
func (f *fakeRamLogin) MintCredentials(_ context.Context, session uconnect.Session) (uconnect.Credentials, error) {
	f.mintedForSession = append(f.mintedForSession, session)
	answer := f.mintAnswers[0]
	if len(f.mintAnswers) > 1 {
		f.mintAnswers = f.mintAnswers[1:]
	}
	return answer.credentials, answer.err
}

// fakeSessionStore keeps the saved session in memory and fails when told.
type fakeSessionStore struct {
	saved       *uconnect.SavedSession
	saves       int
	loadError   error
	saveError   error
	deleteError error
}

func (s *fakeSessionStore) LoadSession(context.Context) (uconnect.SavedSession, error) {
	if s.loadError != nil {
		return uconnect.SavedSession{}, s.loadError
	}
	if s.saved == nil {
		return uconnect.SavedSession{}, uconnect.ErrNoSavedSession
	}
	return *s.saved, nil
}

func (s *fakeSessionStore) SaveSession(_ context.Context, saved uconnect.SavedSession) error {
	if s.saveError != nil {
		return s.saveError
	}
	s.saved = &saved
	s.saves++
	return nil
}

func (s *fakeSessionStore) DeleteSession(context.Context) error {
	if s.deleteError != nil {
		return s.deleteError
	}
	s.saved = nil
	return nil
}

type fakeClock struct {
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	return c.now
}

func credentialsExpiringAt(expiresAt time.Time, accessKeyID string) uconnect.Credentials {
	return uconnect.Credentials{
		AccessKeyID:     accessKeyID,
		SecretAccessKey: "fake-secret-key",
		SessionToken:    "fake-session-token",
		ExpiresAt:       expiresAt,
	}
}

var _ = Describe("SessionKeeper", func() {
	var (
		start     time.Time
		clock     *fakeClock
		ramLogin  *fakeRamLogin
		keeper    *uconnect.SessionKeeper
		store     *fakeSessionStore
		logs      *bytes.Buffer
		ctx       context.Context
		errRamOff = errors.New("connection refused")
		errDBDown = errors.New("database is down")
	)

	BeforeEach(func() {
		start = time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC)
		clock = &fakeClock{now: start}
		ramLogin = &fakeRamLogin{
			mintAnswers: []mintAnswer{{credentials: credentialsExpiringAt(start.Add(time.Hour), "FIRSTKEY")}},
		}
		store = &fakeSessionStore{}
		logs = &bytes.Buffer{}
		keeper = uconnect.NewSessionKeeper(ramLogin, clock, store, slog.New(slog.NewTextHandler(logs, nil)))
		ctx = context.Background()
	})

	signIn := func() error {
		return keeper.SignIn(ctx, "driver@example.com", "fake-password")
	}

	Context("before anyone signs in", func() {
		It("says nobody is signed in", func() {
			_, err := keeper.Access(ctx)

			Expect(err).To(MatchError(uconnect.ErrSignedOut))
		})

		It("has nowhere to keep a PIN", func() {
			Expect(keeper.SetPIN(ctx, "1234")).To(MatchError(uconnect.ErrSignedOut))
			Expect(store.saved).To(BeNil())
		})

		It("has no PIN to forget", func() {
			keeper.ForgetRejectedPIN(ctx)

			Expect(store.saves).To(BeZero())
		})
	})

	Context("after signing in", func() {
		BeforeEach(func() {
			Expect(signIn()).To(Succeed())
		})

		It("signs in with the email and password it was given", func() {
			Expect(ramLogin.signInEmails).To(Equal([]string{"driver@example.com"}))
			Expect(ramLogin.signInPasswords).To(Equal([]string{"fake-password"}))
		})

		It("saves the session with no PIN yet, and never the password", func() {
			Expect(store.saved).To(Equal(&uconnect.SavedSession{UID: "fake-uid", LoginToken: "fake-login-token"}))
			Expect(fmt.Sprintf("%#v", *store.saved)).NotTo(ContainSubstring("fake-password"))
		})

		It("gives out the account and the credentials, with no PIN until one is set", func() {
			access, err := keeper.Access(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(access.UID).To(Equal("fake-uid"))
			Expect(access.Credentials.AccessKeyID).To(Equal("FIRSTKEY"))
			Expect(access.PIN).To(BeEmpty())
		})

		Context("and then setting the PIN", func() {
			BeforeEach(func() {
				Expect(keeper.SetPIN(ctx, "1234")).To(Succeed())
			})

			It("gives it out for commands", func() {
				access, err := keeper.Access(ctx)

				Expect(err).NotTo(HaveOccurred())
				Expect(access.PIN).To(Equal("1234"))
			})

			It("saves it with the session, so a restart keeps it", func() {
				Expect(store.saved).To(Equal(&uconnect.SavedSession{UID: "fake-uid", LoginToken: "fake-login-token", PIN: "1234"}))
			})

			It("keeps the old PIN when the new one can't be saved", func() {
				store.saveError = errDBDown

				err := keeper.SetPIN(ctx, "5678")

				Expect(err).To(MatchError(uconnect.ErrSessionNotSaved))
				Expect(err).To(MatchError(ContainSubstring("database is down")))
				access, _ := keeper.Access(ctx)
				Expect(access.PIN).To(Equal("1234"))
			})

			Context("and Ram turning it down", func() {
				It("forgets the PIN but stays signed in", func() {
					keeper.ForgetRejectedPIN(ctx)

					access, err := keeper.Access(ctx)
					Expect(err).NotTo(HaveOccurred())
					Expect(access.PIN).To(BeEmpty())
					Expect(store.saved).To(Equal(&uconnect.SavedSession{UID: "fake-uid", LoginToken: "fake-login-token"}))
				})

				It("logs when the session can't be saved without it", func() {
					store.saveError = errDBDown

					keeper.ForgetRejectedPIN(ctx)

					Expect(logs.String()).To(ContainSubstring("Couldn't save the Ram session without the PIN Ram turned down"))
					Expect(logs.String()).NotTo(ContainSubstring("1234"))
					access, _ := keeper.Access(ctx)
					Expect(access.PIN).To(BeEmpty())
				})
			})
		})

		It("reuses the credentials while they're fresh", func() {
			clock.now = start.Add(54 * time.Minute)

			_, err := keeper.Access(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(ramLogin.mintedForSession).To(HaveLen(1))
		})

		Context("when the credentials are about to expire", func() {
			BeforeEach(func() {
				clock.now = start.Add(55 * time.Minute)
			})

			It("mints new ones from the session", func() {
				ramLogin.mintAnswers = []mintAnswer{{credentials: credentialsExpiringAt(start.Add(2*time.Hour), "SECONDKEY")}}

				access, err := keeper.Access(ctx)

				Expect(err).NotTo(HaveOccurred())
				Expect(access.Credentials.AccessKeyID).To(Equal("SECONDKEY"))
				Expect(ramLogin.mintedForSession[1]).To(Equal(uconnect.Session{UID: "fake-uid", LoginToken: "fake-login-token"}))
			})

			It("saves the session again, in case Gigya changed a cookie", func() {
				_, err := keeper.Access(ctx)

				Expect(err).NotTo(HaveOccurred())
				Expect(store.saves).To(Equal(2))
			})

			It("still gives out the new credentials when saving fails, and logs it", func() {
				store.saveError = errDBDown

				access, err := keeper.Access(ctx)

				Expect(err).NotTo(HaveOccurred())
				Expect(access.Credentials.AccessKeyID).To(Equal("FIRSTKEY"))
				Expect(logs.String()).To(ContainSubstring("Couldn't save the refreshed Ram session"))
			})

			Context("and Ram no longer accepts the session", func() {
				BeforeEach(func() {
					ramLogin.mintAnswers = []mintAnswer{{err: uconnect.ErrSessionExpired}}
				})

				It("says the session expired, and keeps saying so", func() {
					_, err := keeper.Access(ctx)
					Expect(err).To(MatchError(uconnect.ErrSessionExpired))

					_, err = keeper.Access(ctx)
					Expect(err).To(MatchError(uconnect.ErrSessionExpired))
					Expect(ramLogin.mintedForSession).To(HaveLen(2))
				})

				It("deletes the saved session", func() {
					_, _ = keeper.Access(ctx)

					Expect(store.saved).To(BeNil())
				})

				It("logs when the saved session can't be deleted", func() {
					store.deleteError = errDBDown

					_, err := keeper.Access(ctx)

					Expect(err).To(MatchError(uconnect.ErrSessionExpired))
					Expect(logs.String()).To(ContainSubstring("Couldn't delete the saved Ram session after it ran out"))
				})

				It("lets the user sign in again", func() {
					_, _ = keeper.Access(ctx)
					ramLogin.mintAnswers = []mintAnswer{{credentials: credentialsExpiringAt(clock.now.Add(time.Hour), "NEWKEY")}}

					Expect(signIn()).To(Succeed())
					access, err := keeper.Access(ctx)

					Expect(err).NotTo(HaveOccurred())
					Expect(access.Credentials.AccessKeyID).To(Equal("NEWKEY"))
				})
			})

			Context("and Ram can't be reached", func() {
				BeforeEach(func() {
					ramLogin.mintAnswers = []mintAnswer{
						{err: errRamOff},
						{credentials: credentialsExpiringAt(start.Add(2*time.Hour), "RETRYKEY")},
					}
				})

				It("fails this time but keeps the session for the next try", func() {
					_, err := keeper.Access(ctx)
					Expect(err).To(MatchError(errRamOff))
					Expect(err).NotTo(MatchError(uconnect.ErrSessionExpired))

					access, err := keeper.Access(ctx)
					Expect(err).NotTo(HaveOccurred())
					Expect(access.Credentials.AccessKeyID).To(Equal("RETRYKEY"))
				})
			})
		})

		Context("and then signing out", func() {
			It("says nobody is signed in and deletes the saved session", func() {
				Expect(keeper.SignOut(ctx)).To(Succeed())

				_, err := keeper.Access(ctx)
				Expect(err).To(MatchError(uconnect.ErrSignedOut))
				Expect(store.saved).To(BeNil())
			})

			It("signs out anyway when the saved session can't be deleted, and says so", func() {
				store.deleteError = errDBDown

				Expect(keeper.SignOut(ctx)).To(MatchError(errDBDown))

				_, err := keeper.Access(ctx)
				Expect(err).To(MatchError(uconnect.ErrSignedOut))
			})
		})

	})

	Context("when Ram turns down the password", func() {
		BeforeEach(func() {
			ramLogin.signInError = uconnect.ErrSignInRejected
		})

		It("passes the rejection on and stays signed out", func() {
			Expect(signIn()).To(MatchError(uconnect.ErrSignInRejected))

			_, err := keeper.Access(ctx)
			Expect(err).To(MatchError(uconnect.ErrSignedOut))
		})
	})

	Context("when Ram refuses access for the brand-new session", func() {
		BeforeEach(func() {
			ramLogin.mintAnswers = []mintAnswer{{err: fmt.Errorf("%w: accounts.getJWT: gigya error 403005", uconnect.ErrSessionExpired)}}
		})

		It("says the sign-in didn't complete, not that the session expired", func() {
			err := signIn()

			Expect(err).To(MatchError(uconnect.ErrSignInIncomplete))
			Expect(err).NotTo(MatchError(uconnect.ErrSessionExpired))
			Expect(err.Error()).To(ContainSubstring("gigya error 403005"))
		})
	})

	Context("when the session can't be saved", func() {
		BeforeEach(func() {
			store.saveError = errDBDown
		})

		It("fails the sign-in and stays signed out", func() {
			err := signIn()
			Expect(err).To(MatchError(uconnect.ErrSessionNotSaved))
			Expect(err).To(MatchError(ContainSubstring("database is down")))

			_, err = keeper.Access(ctx)
			Expect(err).To(MatchError(uconnect.ErrSignedOut))
		})
	})

	Context("after a restart", func() {
		It("picks up the saved session and mints credentials for it", func() {
			store.saved = &uconnect.SavedSession{UID: "fake-uid", LoginToken: "fake-login-token", PIN: "4321"}

			restored, err := keeper.Restore(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(restored).To(BeTrue())

			access, err := keeper.Access(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(access.UID).To(Equal("fake-uid"))
			Expect(access.Credentials.AccessKeyID).To(Equal("FIRSTKEY"))
			Expect(access.PIN).To(Equal("4321"))
			Expect(ramLogin.mintedForSession).To(Equal([]uconnect.Session{{UID: "fake-uid", LoginToken: "fake-login-token"}}))
		})

		It("stays signed out when nothing was saved", func() {
			restored, err := keeper.Restore(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(restored).To(BeFalse())
			_, err = keeper.Access(ctx)
			Expect(err).To(MatchError(uconnect.ErrSignedOut))
		})

		It("says why the saved session couldn't be read", func() {
			store.loadError = errDBDown

			_, err := keeper.Restore(ctx)

			Expect(err).To(MatchError("restoring the ram session: database is down"))
		})

		It("ignores cookies saved for a site it can't read", func() {
			store.saved = &uconnect.SavedSession{UID: "fake-uid", LoginToken: "fake-login-token",
				CookieSite: "://not a site", Cookies: []uconnect.SavedCookie{{Name: "gmid", Value: "fake-gmid-1"}}}

			_, err := keeper.Restore(ctx)
			Expect(err).NotTo(HaveOccurred())

			_, err = keeper.Access(ctx)
			Expect(err).NotTo(HaveOccurred())
		})
	})

	Context("when the new session can't mint credentials", func() {
		BeforeEach(func() {
			ramLogin.mintAnswers = []mintAnswer{{err: errRamOff}}
		})

		It("fails the sign-in and stays signed out", func() {
			Expect(signIn()).To(MatchError(ContainSubstring("trying out the new session")))

			_, err := keeper.Access(ctx)
			Expect(err).To(MatchError(uconnect.ErrSignedOut))
		})
	})
})

var _ = Describe("Access", func() {
	It("never prints its credentials or PIN", func() {
		access := uconnect.Access{
			UID:         "fake-uid",
			Credentials: credentialsExpiringAt(time.Now(), "FAKEACCESSKEY"),
			PIN:         "1234",
		}
		printed := everyWayToPrint(access)

		Expect(printed).NotTo(ContainSubstring("fake-secret-key"))
		Expect(printed).NotTo(ContainSubstring("1234"))
		Expect(printed).To(ContainSubstring("redacted"))
	})
})

var _ = Describe("SavedSession", func() {
	It("never prints its token, cookies or PIN", func() {
		saved := uconnect.SavedSession{
			UID: "fake-uid", LoginToken: "fake-login-token", CookieSite: "https://login.example/",
			Cookies: []uconnect.SavedCookie{{Name: "gmid", Value: "fake-gmid-value"}}, PIN: "1234",
		}
		printed := everyWayToPrint(saved) + everyWayToPrint(saved.Cookies[0])

		Expect(printed).NotTo(ContainSubstring("fake-login-token"))
		Expect(printed).NotTo(ContainSubstring("fake-gmid-value"))
		Expect(printed).NotTo(ContainSubstring("1234"))
		Expect(printed).To(ContainSubstring("redacted"))
	})
})

var _ = Describe("SessionKeeper with the real login", func() {
	It("restores the cookies, so minting after a restart goes out as the same device", func() {
		cloud := newFakeRamCloud()
		DeferCleanup(cloud.Close)
		authenticator := uconnect.NewAuthenticator(cloud.Brand(), &http.Client{})
		store := &fakeSessionStore{}
		logger := slog.New(slog.NewTextHandler(GinkgoWriter, nil))
		ctx := context.Background()

		before := uconnect.NewSessionKeeper(authenticator, &fakeClock{now: time.Now()}, store, logger)
		Expect(before.SignIn(ctx, "driver@example.com", "fake-password")).To(Succeed())
		signedInDevice, _ := cloud.Request(getJWTPath)
		Expect(store.saved.Cookies).To(ContainElement(uconnect.SavedCookie{Name: "gmid", Value: cookieNamed(signedInDevice.Cookies, "gmid")}))

		// Far enough on that the restored keeper has to mint.
		after := uconnect.NewSessionKeeper(authenticator, &fakeClock{now: time.Now().Add(48 * time.Hour)}, store, logger)
		restored, err := after.Restore(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(restored).To(BeTrue())
		_, err = after.Access(ctx)
		Expect(err).NotTo(HaveOccurred())

		mintedDevice, _ := cloud.Request(getJWTPath)
		Expect(cookieNamed(mintedDevice.Cookies, "gmid")).To(Equal(cookieNamed(signedInDevice.Cookies, "gmid")))
		Expect(cookieNamed(mintedDevice.Cookies, "glt_fake-login-api-key")).To(Equal("fake-login-token"))
	})
})

func cookieNamed(cookies []*http.Cookie, name string) string {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie.Value
		}
	}
	return ""
}

var _ = Describe("SystemClock", func() {
	It("tells the real time", func() {
		Expect(uconnect.SystemClock{}.Now()).To(BeTemporally("~", time.Now(), time.Second))
	})
})
