package alexa

import (
	"encoding/json"
	"net/http"
)

// answer is what Alexa says back, and whether it then listens again.
type answer struct {
	words      string
	endSession bool
	askPIN     bool
}

func say(words string) answer {
	return answer{words: words, endSession: true}
}

func ask(words string) answer {
	return answer{words: words}
}

// askForPIN has Alexa ask for the start intent's PIN and keep listening.
func askForPIN() answer {
	return answer{words: "What's your voice PIN?", askPIN: true}
}

type speech struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type slotAsked struct {
	Name               string `json:"name"`
	ConfirmationStatus string `json:"confirmationStatus"`
}

type intentAsked struct {
	Name               string               `json:"name"`
	ConfirmationStatus string               `json:"confirmationStatus"`
	Slots              map[string]slotAsked `json:"slots"`
}

type directive struct {
	Type          string      `json:"type"`
	SlotToElicit  string      `json:"slotToElicit"`
	UpdatedIntent intentAsked `json:"updatedIntent"`
}

type responseBody struct {
	OutputSpeech     *speech     `json:"outputSpeech,omitempty"`
	ShouldEndSession bool        `json:"shouldEndSession"`
	Directives       []directive `json:"directives,omitempty"`
}

type responseEnvelope struct {
	Version  string       `json:"version"`
	Response responseBody `json:"response"`
}

func writeAnswer(writer http.ResponseWriter, said answer) {
	body := responseBody{ShouldEndSession: said.endSession}
	if said.words != "" {
		body.OutputSpeech = &speech{Type: "PlainText", Text: said.words}
	}
	if said.askPIN {
		body.Directives = []directive{{
			Type:         "Dialog.ElicitSlot",
			SlotToElicit: pinSlot,
			UpdatedIntent: intentAsked{
				Name: startIntent, ConfirmationStatus: "NONE",
				Slots: map[string]slotAsked{pinSlot: {Name: pinSlot, ConfirmationStatus: "NONE"}},
			},
		}}
	}
	writer.Header().Set("Content-Type", "application/json;charset=UTF-8")
	_ = json.NewEncoder(writer).Encode(responseEnvelope{Version: "1.0", Response: body})
}
