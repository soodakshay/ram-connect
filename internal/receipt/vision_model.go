package receipt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

var (
	// ErrUnreadable means the model answered, but not with a reading:
	// asking again won't help.
	ErrUnreadable = errors.New("the receipt reader's answer isn't a reading")

	// ErrBadReaderURL means the reader's address isn't an http or https URL.
	ErrBadReaderURL = errors.New("the receipt reader's address must be an http or https URL with a host")
)

// The answer is a few hundred bytes of JSON; the cap stops a broken server
// from filling memory.
const maxAnswerBytes = 1 << 20

// Enough for the reading's JSON with room to spare; the schema keeps the
// model from writing anything else.
const answerTokens = 1000

const instructions = `You read photos of fuel receipts and fuel pump displays for a truck owner's fuel log.
A photo of a pump's display counts: it shows the sale's total in money (often labelled TOTAL or $, the largest digits) and the volume (labelled LITRES or GALLONS, usually the line below). The digits are often seven-segment LCD digits; read each digit carefully and keep the decimal point exactly where it is shown.
Report only what is shown. Never estimate or calculate a number, and never copy one from one field to another. If a price per litre or gallon is not shown, price_per_unit is 0.
Use 0 for a number that isn't shown, and an empty string for a date or time that isn't shown.
Ignore advertising, cash-back offers, pre-authorisation holds, taxes, discounts, loyalty points, change given and card numbers.`

const question = `Read this fill-up. is_fuel_receipt: true for a fuel receipt or a photo of a fuel pump's display, else false.
total_paid: the total paid for the fuel. volume: how much fuel, and volume_unit: litres, gallons, or unknown.
price_per_unit: the price per litre or gallon only if it is shown, and price_in_cents: true when it's in cents or pence (like 145.9¢/L).
date: the date shown, as YYYY-MM-DD. time: the time shown, as 24-hour HH:MM.`

// readingSchema holds the model to the JSON asked for. Missing values are
// zero or empty rather than null, which every structured-output grammar
// handles.
var readingSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"is_fuel_receipt": map[string]any{"type": "boolean"},
		"total_paid":      map[string]any{"type": "number"},
		"volume":          map[string]any{"type": "number"},
		"volume_unit":     map[string]any{"type": "string", "enum": []string{"litres", "gallons", "unknown"}},
		"price_per_unit":  map[string]any{"type": "number"},
		"price_in_cents":  map[string]any{"type": "boolean"},
		"date":            map[string]any{"type": "string"},
		"time":            map[string]any{"type": "string"},
	},
	"required": []string{
		"is_fuel_receipt", "total_paid", "volume", "volume_unit", "price_per_unit", "price_in_cents", "date", "time",
	},
	"additionalProperties": false,
}

// VisionModel reads receipts with a vision model behind an OpenAI-compatible
// chat API, such as LM Studio's on the home server.
type VisionModel struct {
	client   *http.Client
	endpoint string
	host     string
	model    string
}

// NewVisionModel reads with model at baseURL, such as
// http://10.0.2.2:1234/v1. The client never follows a redirect: the photo
// goes to that address or nowhere.
func NewVisionModel(client *http.Client, baseURL, model string) (*VisionModel, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, ErrBadReaderURL
	}
	noRedirects := *client
	noRedirects.CheckRedirect = refuseRedirect
	return &VisionModel{
		client:   &noRedirects,
		endpoint: strings.TrimSuffix(baseURL, "/") + "/chat/completions",
		host:     parsed.Host,
		model:    model,
	}, nil
}

func refuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// Read asks the model what's on the photo, a JPEG. Errors name only the
// reader's host and never hold the model's words, which can name the
// station.
func (m *VisionModel) Read(ctx context.Context, photo []byte) (Reading, error) {
	response, err := m.client.Do(m.requestFor(ctx, photo))
	if err != nil {
		// client.Do's errors are *url.Error, which quote the whole URL.
		return Reading{}, fmt.Errorf("asking the receipt reader at %s: %w", m.host, errors.Unwrap(err))
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Reading{}, fmt.Errorf("the receipt reader at %s answered %d", m.host, response.StatusCode)
	}
	var answer chatAnswer
	err = json.NewDecoder(io.LimitReader(response.Body, maxAnswerBytes)).Decode(&answer)
	if err != nil || len(answer.Choices) == 0 {
		return Reading{}, fmt.Errorf("%w: %s didn't answer with a chat completion", ErrUnreadable, m.host)
	}
	return readingFrom(answer.Choices[0].Message.Content)
}

// requestFor ignores the request error: NewVisionModel checked the
// address, and the body always encodes.
func (m *VisionModel) requestFor(ctx context.Context, photo []byte) *http.Request {
	body, _ := json.Marshal(m.chatFor(photo))
	request, _ := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	return request
}

func (m *VisionModel) chatFor(photo []byte) chatRequest {
	return chatRequest{
		Model: m.model,
		Messages: []chatMessage{
			{Role: "system", Content: instructions},
			{Role: "user", Content: []contentPart{
				{Type: "text", Text: question},
				{Type: "image_url", ImageURL: &imageURL{URL: "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(photo)}},
			}},
		},
		Temperature: 0,
		MaxTokens:   answerTokens,
		ResponseFormat: responseFormat{
			Type:       "json_schema",
			JSONSchema: jsonSchema{Name: "fuel_receipt", Strict: true, Schema: readingSchema},
		},
	}
}

// readingFrom decodes the model's JSON. A model that wrapped it in a
// Markdown fence despite the schema is forgiven the fence.
func readingFrom(content string) (Reading, error) {
	trimmed := strings.TrimSpace(content)
	trimmed = strings.TrimPrefix(trimmed, "```json")
	trimmed = strings.TrimPrefix(trimmed, "```")
	trimmed = strings.TrimSuffix(trimmed, "```")
	var reading Reading
	if err := json.Unmarshal([]byte(strings.TrimSpace(trimmed)), &reading); err != nil {
		return Reading{}, fmt.Errorf("%w: it isn't the JSON asked for", ErrUnreadable)
	}
	return reading, nil
}

// The OpenAI chat completions request and answer, only the parts used.
type chatRequest struct {
	Model          string         `json:"model"`
	Messages       []chatMessage  `json:"messages"`
	Temperature    float64        `json:"temperature"`
	MaxTokens      int            `json:"max_tokens"`
	ResponseFormat responseFormat `json:"response_format"`
}

type chatMessage struct {
	Role string `json:"role"`
	// Content is a string, or the parts of a message with a picture.
	Content any `json:"content"`
}

type contentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

type responseFormat struct {
	Type       string     `json:"type"`
	JSONSchema jsonSchema `json:"json_schema"`
}

type jsonSchema struct {
	Name   string         `json:"name"`
	Strict bool           `json:"strict"`
	Schema map[string]any `json:"schema"`
}

type chatAnswer struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}
