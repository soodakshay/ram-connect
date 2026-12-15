package alexa

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

// Sender is the truck, as far as Alexa needs it.
type Sender interface {
	Send(ctx context.Context, action truck.Action) (string, error)
}

// Signatures proves a request came from Amazon; SignatureChecker is the
// real one.
type Signatures interface {
	Check(ctx context.Context, chainURL, signature string, body []byte) error
}

const (
	// Amazon's own limit for a request's timestamp.
	mostRequestAge = 150 * time.Second
	mostBodyBytes  = 128 << 10
	// Alexa gives up after about eight seconds, so the answer goes back
	// sooner; the command carries on and is logged either way.
	answerWithin = 6 * time.Second
	commandLimit = 60 * time.Second
	// Who sent it, in the command log.
	sender = "alexa"
)

// The intents in deploy/alexa/interaction-model.json.
const (
	lockIntent  = "LockTruckIntent"
	stopIntent  = "StopEngineIntent"
	startIntent = "StartTruckIntent"
	pinSlot     = "pin"
)

// Parts is what a Skill is made of.
type Parts struct {
	Truck      Sender
	Signatures Signatures
	SkillID    string
	// StartPIN is the spoken PIN for starting; empty means Alexa can't
	// start the truck.
	StartPIN string
	Now      func() time.Time
	Logger   *slog.Logger
}

// Skill answers Alexa's requests.
type Skill struct {
	parts        Parts
	pins         *voicePINGuard
	answerWithin time.Duration
}

// New makes the skill's handler.
func New(parts Parts) *Skill {
	return &Skill{parts: parts, pins: newVoicePINGuard(parts.Now), answerWithin: answerWithin}
}

type envelope struct {
	Context struct {
		System struct {
			Application struct {
				ApplicationID string `json:"applicationId"`
			} `json:"application"`
		} `json:"System"`
	} `json:"context"`
	Request struct {
		Type      string    `json:"type"`
		Timestamp time.Time `json:"timestamp"`
		Intent    struct {
			Name  string `json:"name"`
			Slots map[string]struct {
				Value string `json:"value"`
			} `json:"slots"`
		} `json:"intent"`
	} `json:"request"`
}

func (s *Skill) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, mostBodyBytes))
	if err != nil {
		http.Error(writer, "bad request", http.StatusBadRequest)
		return
	}
	err = s.parts.Signatures.Check(request.Context(),
		request.Header.Get("SignatureCertChainUrl"), request.Header.Get("Signature-256"), body)
	if err != nil {
		s.parts.Logger.Warn("Turned away an Alexa request", "error", err)
		http.Error(writer, "bad request", http.StatusBadRequest)
		return
	}
	var alexaRequest envelope
	if err := json.Unmarshal(body, &alexaRequest); err != nil || !s.isOurs(alexaRequest) {
		s.parts.Logger.Warn("Turned away an Alexa request that isn't for this skill or is stale")
		http.Error(writer, "bad request", http.StatusBadRequest)
		return
	}
	writeAnswer(writer, s.answer(request.Context(), alexaRequest))
}

// isOurs needs the owner's skill and a request made within Amazon's limit,
// so a recorded one can't be played back later.
func (s *Skill) isOurs(alexaRequest envelope) bool {
	skillID := alexaRequest.Context.System.Application.ApplicationID
	age := s.parts.Now().Sub(alexaRequest.Request.Timestamp)
	return subtle.ConstantTimeCompare([]byte(skillID), []byte(s.parts.SkillID)) == 1 &&
		age <= mostRequestAge && age >= -mostRequestAge
}

func (s *Skill) answer(ctx context.Context, alexaRequest envelope) answer {
	switch alexaRequest.Request.Type {
	case "LaunchRequest":
		return ask(helpWords)
	case "IntentRequest":
		return s.answerIntent(ctx, alexaRequest)
	default:
		return answer{endSession: true}
	}
}

const helpWords = "You can say lock the truck, stop the engine, or start the truck."

func (s *Skill) answerIntent(ctx context.Context, alexaRequest envelope) answer {
	intent := alexaRequest.Request.Intent
	switch intent.Name {
	case lockIntent:
		return say(s.send(ctx, truck.Lock))
	case stopIntent:
		return say(s.send(ctx, truck.Stop))
	case startIntent:
		return s.start(ctx, intent.Slots[pinSlot].Value)
	case "AMAZON.StopIntent", "AMAZON.CancelIntent", "AMAZON.NavigateHomeIntent":
		return say("Okay.")
	default:
		return ask(helpWords)
	}
}

func (s *Skill) start(ctx context.Context, spokenPIN string) answer {
	switch {
	case s.parts.StartPIN == "":
		return say("Starting by voice isn't set up. Use the app to start the truck.")
	case spokenPIN == "":
		return askForPIN()
	case !s.pins.allowsAnotherTry():
		return say("Too many wrong voice PINs. Try again in a few minutes, or use the app.")
	case subtle.ConstantTimeCompare([]byte(spokenPIN), []byte(s.parts.StartPIN)) != 1:
		s.pins.noteWrong()
		s.parts.Logger.Warn("A wrong voice PIN was spoken to start the truck")
		return say("That voice PIN isn't right.")
	}
	s.pins.noteRight()
	return say(s.send(ctx, truck.Start))
}

var doneWords = map[truck.Action]string{
	truck.Lock:  "Locking the truck.",
	truck.Stop:  "Stopping the engine.",
	truck.Start: "Starting the truck.",
}

// send hands the command to Ram, and says how it went if Ram answers in
// time. The command isn't tied to Alexa's request, so it goes on (and is
// logged) after Alexa has had its answer.
func (s *Skill) send(ctx context.Context, action truck.Action) string {
	commandCtx, cancel := context.WithTimeout(truck.WithSender(context.WithoutCancel(ctx), sender), commandLimit)
	sent := make(chan error, 1)
	go func() {
		defer cancel()
		_, err := s.parts.Truck.Send(commandCtx, action)
		sent <- err
	}()
	select {
	case err := <-sent:
		return s.sendWords(action, err)
	case <-time.After(s.answerWithin):
		s.parts.Logger.Info("Alexa answered before Ram took the command", "action", action)
		return "I've asked Ram. It's slow to answer, so check the app."
	}
}

func (s *Skill) sendWords(action truck.Action, err error) string {
	if err == nil {
		s.parts.Logger.Info("Alexa sent the truck a command", "action", action)
		return doneWords[action]
	}
	s.parts.Logger.Warn("Alexa couldn't send the truck a command", "action", action, "error", err)
	switch {
	case errors.Is(err, uconnect.ErrPINRequired):
		return "The app has no Ram PIN saved. Set it in the app first."
	case errors.Is(err, uconnect.ErrPINRejected):
		return "Ram turned down the saved PIN. Set it again in the app."
	case errors.Is(err, truck.ErrPINAttempts):
		return "There were too many wrong PINs lately. Try again in a few minutes."
	case errors.Is(err, uconnect.ErrSessionExpired):
		return "The app needs you to sign in to Ram again."
	default:
		return "Ram didn't take it. Try the app."
	}
}
