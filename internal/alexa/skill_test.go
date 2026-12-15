package alexa_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/alexa"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

const skillID = "amzn1.ask.skill.fake-0000"

type fakeSignatures struct {
	err error
}

func (f fakeSignatures) Check(_ context.Context, chainURL, signature string, _ []byte) error {
	if chainURL == "" || signature == "" {
		return alexa.ErrNotFromAmazon
	}
	return f.err
}

type sentCommand struct {
	action    truck.Action
	sender    string
	cancelled bool
}

type fakeTruck struct {
	mutex sync.Mutex
	sent  []sentCommand
	err   error
	hold  chan struct{}
}

func (f *fakeTruck) Send(ctx context.Context, action truck.Action) (string, error) {
	if f.hold != nil {
		<-f.hold
	}
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.sent = append(f.sent, sentCommand{action: action, sender: truck.SenderOf(ctx), cancelled: ctx.Err() != nil})
	return "fake-command", f.err
}

func (f *fakeTruck) commands() []sentCommand {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return append([]sentCommand{}, f.sent...)
}

type spoken struct {
	Version  string `json:"version"`
	Response struct {
		OutputSpeech *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"outputSpeech"`
		ShouldEndSession bool `json:"shouldEndSession"`
		Directives       []struct {
			Type          string `json:"type"`
			SlotToElicit  string `json:"slotToElicit"`
			UpdatedIntent struct {
				Name string `json:"name"`
			} `json:"updatedIntent"`
		} `json:"directives"`
	} `json:"response"`
}

func (s spoken) words() string {
	if s.Response.OutputSpeech == nil {
		return ""
	}
	return s.Response.OutputSpeech.Text
}

var _ = Describe("The Alexa skill", func() {
	var (
		ramTruck   *fakeTruck
		signatures fakeSignatures
		now        time.Time
		logs       *bytes.Buffer
		startPIN   string
		skill      *alexa.Skill
	)

	BeforeEach(func() {
		ramTruck = &fakeTruck{}
		signatures = fakeSignatures{}
		now = time.Date(2026, 12, 15, 7, 30, 0, 0, time.UTC)
		logs = &bytes.Buffer{}
		startPIN = "0000"
	})

	makeSkill := func() {
		skill = alexa.New(alexa.Parts{
			Truck: ramTruck, Signatures: signatures, SkillID: skillID, StartPIN: startPIN,
			Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(logs, nil)),
		})
	}

	alexaBody := func(skill string, at time.Time, request string) string {
		return fmt.Sprintf(`{"version":"1.0","context":{"System":{"application":{"applicationId":%q}}},"request":%s}`,
			skill, strings.Replace(request, "{", fmt.Sprintf(`{"timestamp":%q,`, at.Format(time.RFC3339)), 1))
	}

	post := func(body string, signed bool) *httptest.ResponseRecorder {
		if skill == nil {
			makeSkill()
		}
		request := httptest.NewRequest(http.MethodPost, "/alexa", strings.NewReader(body))
		if signed {
			request.Header.Set("SignatureCertChainUrl", "https://s3.amazonaws.com/echo.api/echo-api-cert.pem")
			request.Header.Set("Signature-256", "c2lnbmVk")
		}
		recorder := httptest.NewRecorder()
		skill.ServeHTTP(recorder, request)
		return recorder
	}

	ask := func(request string) spoken {
		recorder := post(alexaBody(skillID, now, request), true)
		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(recorder.Header().Get("Content-Type")).To(HavePrefix("application/json"))
		var answer spoken
		Expect(json.Unmarshal(recorder.Body.Bytes(), &answer)).To(Succeed())
		Expect(answer.Version).To(Equal("1.0"))
		return answer
	}

	intent := func(name string) string {
		return fmt.Sprintf(`{"type":"IntentRequest","intent":{"name":%q}}`, name)
	}

	startWith := func(pin string) string {
		return fmt.Sprintf(`{"type":"IntentRequest","intent":{"name":"StartTruckIntent","slots":{"pin":{"name":"pin","value":%q}}}}`, pin)
	}

	AfterEach(func() {
		skill = nil
	})

	Describe("turning away requests", func() {
		It("turns away one without Amazon's signature, sending nothing", func() {
			recorder := post(alexaBody(skillID, now, intent("LockTruckIntent")), false)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(ramTruck.commands()).To(BeEmpty())
			Expect(logs.String()).To(ContainSubstring("Turned away an Alexa request"))
		})

		It("turns away one for another skill", func() {
			recorder := post(alexaBody("amzn1.ask.skill.someone-else", now, intent("LockTruckIntent")), true)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(ramTruck.commands()).To(BeEmpty())
		})

		DescribeTable("turns away one made more than 150 seconds from now, so it can't be played back",
			func(made time.Duration) {
				recorder := post(alexaBody(skillID, now.Add(made), intent("LockTruckIntent")), true)

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(ramTruck.commands()).To(BeEmpty())
			},
			Entry("too old", -151*time.Second),
			Entry("from the future", 151*time.Second),
		)

		It("turns away a body that isn't Alexa's JSON", func() {
			Expect(post("not json", true).Code).To(Equal(http.StatusBadRequest))
		})

		It("turns away a body that's too big", func() {
			Expect(post(strings.Repeat("x", 200<<10), true).Code).To(Equal(http.StatusBadRequest))
		})
	})

	Describe("lock and stop engine", func() {
		It("locks the truck with no PIN, marked as sent by Alexa", func() {
			answer := ask(intent("LockTruckIntent"))

			Expect(answer.words()).To(Equal("Locking the truck."))
			Expect(answer.Response.ShouldEndSession).To(BeTrue())
			Expect(ramTruck.commands()).To(Equal([]sentCommand{{action: truck.Lock, sender: "alexa"}}))
			Expect(logs.String()).To(ContainSubstring(`msg="Alexa sent the truck a command" action=lock`))
		})

		It("stops the engine with no PIN", func() {
			Expect(ask(intent("StopEngineIntent")).words()).To(Equal("Stopping the engine."))
			Expect(ramTruck.commands()).To(Equal([]sentCommand{{action: truck.Stop, sender: "alexa"}}))
		})
	})

	Describe("starting", func() {
		It("asks for the voice PIN and keeps listening when none was said", func() {
			answer := ask(intent("StartTruckIntent"))

			Expect(answer.words()).To(Equal("What's your voice PIN?"))
			Expect(answer.Response.ShouldEndSession).To(BeFalse())
			Expect(answer.Response.Directives).To(HaveLen(1))
			Expect(answer.Response.Directives[0].Type).To(Equal("Dialog.ElicitSlot"))
			Expect(answer.Response.Directives[0].SlotToElicit).To(Equal("pin"))
			Expect(answer.Response.Directives[0].UpdatedIntent.Name).To(Equal("StartTruckIntent"))
			Expect(ramTruck.commands()).To(BeEmpty())
		})

		It("starts the truck with the right voice PIN", func() {
			Expect(ask(startWith("0000")).words()).To(Equal("Starting the truck."))
			Expect(ramTruck.commands()).To(Equal([]sentCommand{{action: truck.Start, sender: "alexa"}}))
		})

		It("sends nothing on a wrong voice PIN, and never logs it", func() {
			Expect(ask(startWith("1234")).words()).To(Equal("That voice PIN isn't right."))

			Expect(ramTruck.commands()).To(BeEmpty())
			Expect(logs.String()).To(ContainSubstring("A wrong voice PIN was spoken"))
			Expect(logs.String()).NotTo(ContainSubstring("1234"))
			Expect(logs.String()).NotTo(ContainSubstring("0000"))
		})

		It("stops taking voice PINs after three wrong ones in 15 minutes, even the right one", func() {
			for range 3 {
				ask(startWith("1234"))
			}

			Expect(ask(startWith("0000")).words()).To(ContainSubstring("Too many wrong voice PINs"))
			Expect(ramTruck.commands()).To(BeEmpty())

			now = now.Add(15 * time.Minute)
			Expect(ask(startWith("0000")).words()).To(Equal("Starting the truck."))
		})

		It("forgets wrong voice PINs once the right one is said", func() {
			ask(startWith("1234"))
			ask(startWith("1234"))
			ask(startWith("0000"))
			ask(startWith("1234"))
			ask(startWith("1234"))

			Expect(ask(startWith("0000")).words()).To(Equal("Starting the truck."))
		})

		It("can't start without a voice PIN set up", func() {
			startPIN = ""

			Expect(ask(startWith("0000")).words()).To(ContainSubstring("Starting by voice isn't set up"))
			Expect(ramTruck.commands()).To(BeEmpty())
		})

		It("has no way to unlock", func() {
			answer := ask(intent("UnlockTruckIntent"))

			Expect(answer.words()).To(ContainSubstring("lock the truck, stop the engine, or start the truck"))
			Expect(ramTruck.commands()).To(BeEmpty())
		})
	})

	DescribeTable("says what went wrong when Ram doesn't take the command",
		func(err error, words string) {
			ramTruck.err = err

			Expect(ask(intent("LockTruckIntent")).words()).To(ContainSubstring(words))
			Expect(logs.String()).To(ContainSubstring("Alexa couldn't send the truck a command"))
		},
		Entry("no Ram PIN saved", uconnect.ErrPINRequired, "no Ram PIN saved"),
		Entry("the saved PIN refused", uconnect.ErrPINRejected, "turned down the saved PIN"),
		Entry("too many wrong PINs", truck.ErrPINAttempts, "too many wrong PINs"),
		Entry("signed out", uconnect.ErrSessionExpired, "sign in to Ram again"),
		Entry("anything else", errors.New("ram is down"), "Ram didn't take it"),
	)

	It("answers before Alexa gives up when Ram is slow, and still sends the command afterwards", func() {
		ramTruck.hold = make(chan struct{})
		makeSkill()
		skill.AnswerWithin(20 * time.Millisecond)

		Expect(ask(intent("LockTruckIntent")).words()).To(ContainSubstring("It's slow to answer"))
		close(ramTruck.hold)

		Eventually(ramTruck.commands).Should(Equal([]sentCommand{{action: truck.Lock, sender: "alexa"}}))
	})

	It("says what it can do when opened, and keeps listening", func() {
		answer := ask(`{"type":"LaunchRequest"}`)

		Expect(answer.words()).To(Equal("You can say lock the truck, stop the engine, or start the truck."))
		Expect(answer.Response.ShouldEndSession).To(BeFalse())
	})

	DescribeTable("says okay and stops listening when told to stop or cancel",
		func(name string) {
			answer := ask(intent(name))

			Expect(answer.words()).To(Equal("Okay."))
			Expect(answer.Response.ShouldEndSession).To(BeTrue())
			Expect(ramTruck.commands()).To(BeEmpty())
		},
		Entry("stop", "AMAZON.StopIntent"),
		Entry("cancel", "AMAZON.CancelIntent"),
		Entry("home", "AMAZON.NavigateHomeIntent"),
	)

	It("ends quietly when the session ends", func() {
		answer := ask(`{"type":"SessionEndedRequest"}`)

		Expect(answer.words()).To(BeEmpty())
		Expect(answer.Response.ShouldEndSession).To(BeTrue())
	})
})
