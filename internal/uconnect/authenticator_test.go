package uconnect_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

var _ = Describe("Authenticator", func() {
	var (
		cloud         *fakeRamCloud
		brand         uconnect.Brand
		callerClient  *http.Client
		authenticator *uconnect.Authenticator
		ctx           context.Context
	)

	BeforeEach(func() {
		cloud = newFakeRamCloud()
		DeferCleanup(cloud.Close)
		brand = cloud.Brand()
		callerClient = &http.Client{}
		ctx = context.Background()
	})

	JustBeforeEach(func() {
		authenticator = uconnect.NewAuthenticator(brand, callerClient)
	})

	Describe("signing in", func() {
		It("returns the session Gigya gives back", func() {
			session, err := authenticator.SignIn(ctx, "driver@example.com", "fake-password")

			Expect(err).NotTo(HaveOccurred())
			Expect(session.UID).To(Equal("fake-uid"))
			Expect(session.LoginToken).To(Equal("fake-login-token"))
		})

		It("sends the email and password in the body, never the URL", func() {
			_, err := authenticator.SignIn(ctx, "driver@example.com", "fake-password")
			Expect(err).NotTo(HaveOccurred())

			login, _ := cloud.Request(loginPath)
			Expect(login.Method).To(Equal(http.MethodPost))
			Expect(login.Form().Get("loginID")).To(Equal("driver@example.com"))
			Expect(login.Form().Get("password")).To(Equal("fake-password"))
			Expect(login.URL.RawQuery).To(BeEmpty())
		})

		It("asks Gigya for a 90-day session", func() {
			_, err := authenticator.SignIn(ctx, "driver@example.com", "fake-password")
			Expect(err).NotTo(HaveOccurred())

			login, _ := cloud.Request(loginPath)
			Expect(login.Form().Get("sessionExpiration")).To(Equal("7776000"))
		})

		It("sends the login API key and the params the Gigya web SDK sends", func() {
			_, err := authenticator.SignIn(ctx, "driver@example.com", "fake-password")
			Expect(err).NotTo(HaveOccurred())

			bootstrap, _ := cloud.Request(bootstrapPath)
			Expect(bootstrap.Method).To(Equal(http.MethodGet))
			Expect(bootstrap.URL.Query().Get("apiKey")).To(Equal("fake-login-api-key"))

			login, _ := cloud.Request(loginPath)
			Expect(login.Form().Get("APIKey")).To(Equal("fake-login-api-key"))
			Expect(login.Form().Get("targetEnv")).To(Equal("jssdk"))
			Expect(login.Form().Get("sdk")).To(Equal("js_latest"))
			Expect(login.Header.Get("User-Agent")).To(ContainSubstring("Mozilla/5.0"))
		})

		It("carries the bootstrap's cookies into the login call", func() {
			_, err := authenticator.SignIn(ctx, "driver@example.com", "fake-password")
			Expect(err).NotTo(HaveOccurred())

			login, _ := cloud.Request(loginPath)
			Expect(login.Cookie("gmid")).To(Equal("fake-gmid-1"))
		})

		It("mints from the same device and cookies the session signed in with", func() {
			session, err := authenticator.SignIn(ctx, "driver@example.com", "fake-password")
			Expect(err).NotTo(HaveOccurred())

			_, err = authenticator.MintCredentials(ctx, session)
			Expect(err).NotTo(HaveOccurred())

			getJWT, _ := cloud.Request(getJWTPath)
			Expect(getJWT.Cookie("gmid")).To(Equal("fake-gmid-1"))
			Expect(getJWT.Cookie("glt_fake-login-api-key")).To(Equal("fake-login-token"))
		})

		Context("when the email or password is wrong", func() {
			BeforeEach(func() {
				cloud.Answer(loginPath, answerWith(`{"statusCode": 403, "errorCode": 403042,
					"errorMessage": "Invalid LoginID", "errorDetails": "invalid loginID or password"}`))
			})

			It("fails with ErrSignInRejected and keeps Gigya's error", func() {
				_, err := authenticator.SignIn(ctx, "driver@example.com", "wrong-password")

				Expect(err).To(MatchError(uconnect.ErrSignInRejected))
				var gigyaError *uconnect.GigyaError
				Expect(errors.As(err, &gigyaError)).To(BeTrue())
				Expect(gigyaError.Code).To(Equal(403042))
				Expect(err.Error()).To(ContainSubstring("invalid loginID or password"))
			})
		})

		Context("when Gigya answers without a session", func() {
			BeforeEach(func() {
				cloud.Answer(loginPath, answerWith(`{"statusCode": 200, "errorCode": 0, "UID": "fake-uid"}`))
			})

			It("fails without blaming the password", func() {
				_, err := authenticator.SignIn(ctx, "driver@example.com", "fake-password")

				Expect(err).To(MatchError(ContainSubstring("answered without a session")))
				Expect(err).NotTo(MatchError(uconnect.ErrSignInRejected))
			})
		})

		Context("when the bootstrap fails", func() {
			BeforeEach(func() {
				cloud.Answer(bootstrapPath, answerWithStatus(http.StatusInternalServerError))
			})

			It("fails before sending the password", func() {
				_, err := authenticator.SignIn(ctx, "driver@example.com", "fake-password")

				Expect(err).To(MatchError(ContainSubstring("accounts.webSdkBootstrap: HTTP 500")))
				_, loginSent := cloud.Request(loginPath)
				Expect(loginSent).To(BeFalse())
			})
		})

		Context("when the login site answers with something that isn't JSON", func() {
			BeforeEach(func() {
				cloud.Answer(loginPath, func(writer http.ResponseWriter, _ *http.Request) {
					_, _ = writer.Write([]byte("<html>maintenance</html>"))
				})
			})

			It("fails without blaming the password", func() {
				_, err := authenticator.SignIn(ctx, "driver@example.com", "fake-password")

				Expect(err).To(MatchError(ContainSubstring("accounts.login: decoding the answer")))
				Expect(err).NotTo(MatchError(uconnect.ErrSignInRejected))
			})
		})

		Context("when the login site redirects", func() {
			var elsewhere *httptest.Server
			var elsewhereHit atomic.Bool

			BeforeEach(func() {
				elsewhereHit.Store(false)
				elsewhere = httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
					elsewhereHit.Store(true)
				}))
				DeferCleanup(elsewhere.Close)
				cloud.Answer(loginPath, func(writer http.ResponseWriter, request *http.Request) {
					http.Redirect(writer, request, elsewhere.URL, http.StatusTemporaryRedirect)
				})
			})

			It("doesn't follow it, so the password stays on the login host", func() {
				_, err := authenticator.SignIn(ctx, "driver@example.com", "fake-password")

				Expect(err).To(MatchError(ContainSubstring("accounts.login: HTTP 307")))
				Expect(elsewhereHit.Load()).To(BeFalse())
			})

			It("leaves the caller's HTTP client alone", func() {
				_, _ = authenticator.SignIn(ctx, "driver@example.com", "fake-password")

				Expect(callerClient.CheckRedirect).To(BeNil())
			})
		})

		Context("when the login URL is malformed", func() {
			BeforeEach(func() {
				brand.LoginURL = "://no-scheme"
			})

			It("fails", func() {
				_, err := authenticator.SignIn(ctx, "driver@example.com", "fake-password")

				Expect(err).To(MatchError(ContainSubstring("accounts.webSdkBootstrap")))
			})
		})

		Context("when the login site can't be reached", func() {
			BeforeEach(func() {
				cloud.Close()
			})

			It("fails", func() {
				_, err := authenticator.SignIn(ctx, "driver@example.com", "fake-password")

				Expect(err).To(MatchError(ContainSubstring("signing in")))
			})
		})
	})

	Describe("minting credentials", func() {
		var session uconnect.Session

		BeforeEach(func() {
			session = uconnect.Session{UID: "fake-uid", LoginToken: "fake-login-token"}
		})

		It("returns the AWS credentials Cognito gives back", func() {
			credentials, err := authenticator.MintCredentials(ctx, session)

			Expect(err).NotTo(HaveOccurred())
			Expect(credentials.AccessKeyID).To(Equal("FAKEACCESSKEY"))
			Expect(credentials.SecretAccessKey).To(Equal("fake-secret-key"))
			Expect(credentials.SessionToken).To(Equal("fake-session-token"))
			Expect(credentials.ExpiresAt).To(BeTemporally("==", time.UnixMilli(1765238400500)))
		})

		It("sends only the login token to Gigya, in the body", func() {
			_, err := authenticator.MintCredentials(ctx, session)
			Expect(err).NotTo(HaveOccurred())

			getJWT, _ := cloud.Request(getJWTPath)
			Expect(getJWT.Form().Get("login_token")).To(Equal("fake-login-token"))
			Expect(getJWT.Form().Get("fields")).To(ContainSubstring("profile.email"))
			Expect(getJWT.Form()).NotTo(HaveKey("password"))
			Expect(getJWT.URL.RawQuery).To(BeEmpty())
			Expect(getJWT.Cookie("gmid")).NotTo(BeEmpty())
		})

		It("swaps the JWT at the token URL with the web portal's headers", func() {
			_, err := authenticator.MintCredentials(ctx, session)
			Expect(err).NotTo(HaveOccurred())

			exchange, _ := cloud.Request(tokenPath)
			Expect(exchange.JSON()).To(Equal(map[string]any{"gigya_token": "fake-id-token"}))
			Expect(exchange.Header.Get("X-Api-Key")).To(Equal("fake-api-key"))
			Expect(exchange.Header.Get("X-Clientapp-Name")).To(Equal("CWP"))
			Expect(exchange.Header.Get("X-Originator-Type")).To(Equal("web"))
			Expect(exchange.Header.Get("Locale")).To(Equal("en_us"))
			Expect(exchange.Header.Get("Clientrequestid")).To(MatchRegexp(`^[0-9A-F]{16}$`))
		})

		It("asks Cognito for the credentials of the identity", func() {
			_, err := authenticator.MintCredentials(ctx, session)
			Expect(err).NotTo(HaveOccurred())

			cognito, _ := cloud.Request(cognitoPath)
			Expect(cognito.Header.Get("X-Amz-Target")).To(Equal("AWSCognitoIdentityService.GetCredentialsForIdentity"))
			Expect(cognito.Header.Get("Content-Type")).To(Equal("application/x-amz-json-1.1"))
			Expect(cognito.JSON()).To(Equal(map[string]any{
				"IdentityId": "us-east-1:fake-identity",
				"Logins":     map[string]any{"cognito-identity.amazonaws.com": "fake-cognito-token"},
			}))
		})

		Context("when Gigya no longer accepts the session", func() {
			BeforeEach(func() {
				cloud.Answer(getJWTPath, answerWith(`{"statusCode": 403, "errorCode": 403005,
					"errorMessage": "Unauthorized user"}`))
			})

			It("fails with ErrSessionExpired", func() {
				_, err := authenticator.MintCredentials(ctx, session)

				Expect(err).To(MatchError(uconnect.ErrSessionExpired))
				Expect(err.Error()).To(HaveSuffix("accounts.getJWT: gigya error 403005: Unauthorized user"))
			})
		})

		Context("when Gigya answers without a JWT", func() {
			BeforeEach(func() {
				cloud.Answer(getJWTPath, answerWith(`{"statusCode": 200, "errorCode": 0}`))
			})

			It("fails without calling the session expired", func() {
				_, err := authenticator.MintCredentials(ctx, session)

				Expect(err).To(MatchError(ContainSubstring("without an id_token")))
				Expect(err).NotTo(MatchError(uconnect.ErrSessionExpired))
			})
		})

		Context("when the bootstrap fails", func() {
			BeforeEach(func() {
				cloud.Answer(bootstrapPath, answerWithStatus(http.StatusBadGateway))
			})

			It("fails without calling the session expired", func() {
				_, err := authenticator.MintCredentials(ctx, session)

				Expect(err).To(MatchError(ContainSubstring("HTTP 502")))
				Expect(err).NotTo(MatchError(uconnect.ErrSessionExpired))
			})
		})

		Context("when the token exchange refuses the JWT", func() {
			BeforeEach(func() {
				cloud.Answer(tokenPath, answerWithStatus(http.StatusForbidden))
			})

			It("fails without calling the session expired", func() {
				_, err := authenticator.MintCredentials(ctx, session)

				Expect(err).To(MatchError(ContainSubstring("token exchange: HTTP 403")))
				Expect(err).NotTo(MatchError(uconnect.ErrSessionExpired))
			})
		})

		Context("when the token exchange answers without an identity", func() {
			BeforeEach(func() {
				cloud.Answer(tokenPath, answerWith(`{"Token": "fake-cognito-token"}`))
			})

			It("fails", func() {
				_, err := authenticator.MintCredentials(ctx, session)

				Expect(err).To(MatchError(ContainSubstring("token exchange answered without an identity")))
			})
		})

		Context("when the token URL is malformed", func() {
			BeforeEach(func() {
				brand.TokenURL = "://no-scheme"
			})

			It("fails", func() {
				_, err := authenticator.MintCredentials(ctx, session)

				Expect(err).To(MatchError(ContainSubstring("token exchange")))
			})
		})

		Context("when Cognito fails", func() {
			BeforeEach(func() {
				cloud.Answer(cognitoPath, answerWithStatus(http.StatusBadRequest))
			})

			It("fails", func() {
				_, err := authenticator.MintCredentials(ctx, session)

				Expect(err).To(MatchError(ContainSubstring("GetCredentialsForIdentity: HTTP 400")))
			})
		})

		Context("when Cognito answers without complete credentials", func() {
			BeforeEach(func() {
				cloud.Answer(cognitoPath, answerWith(`{"Credentials": {"AccessKeyId": "FAKEACCESSKEY"}}`))
			})

			It("fails", func() {
				_, err := authenticator.MintCredentials(ctx, session)

				Expect(err).To(MatchError(ContainSubstring("without complete credentials")))
			})
		})
	})
})
