package receipt_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/receipt"
)

// sentChat is the parts of a chat request the specs look at.
type sentChat struct {
	Model       string  `json:"model"`
	Temperature float64 `json:"temperature"`
	MaxTokens   int     `json:"max_tokens"`
	Messages    []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	ResponseFormat struct {
		Type       string `json:"type"`
		JSONSchema struct {
			Name   string         `json:"name"`
			Strict bool           `json:"strict"`
			Schema map[string]any `json:"schema"`
		} `json:"json_schema"`
	} `json:"response_format"`
}

type sentPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL struct {
		URL string `json:"url"`
	} `json:"image_url"`
}

func chatAnswerWith(content string) string {
	answer, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": content}}},
	})
	return string(answer)
}

const readingJSON = `{"is_fuel_receipt": true, "total_paid": 65.83, "volume": 45.123, "volume_unit": "litres",
	"price_per_unit": 1.459, "price_in_cents": false, "date": "2026-12-10", "time": "18:42"}`

var expectedReading = receipt.Reading{
	IsFuelReceipt: true, TotalPaid: 65.83, Volume: 45.123, VolumeUnit: "litres",
	PricePerUnit: 1.459, Date: "2026-12-10", Time: "18:42",
}

var _ = Describe("The vision model", func() {
	var (
		server      *httptest.Server
		answer      string
		answerCode  int
		paths       []string
		sent        sentChat
		contentType string
		model       *receipt.VisionModel
		ctx         context.Context
		photo       []byte
	)

	BeforeEach(func() {
		answer, answerCode, paths, sent = chatAnswerWith(readingJSON), http.StatusOK, nil, sentChat{}
		server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			paths = append(paths, request.URL.Path)
			contentType = request.Header.Get("Content-Type")
			body, _ := io.ReadAll(request.Body)
			_ = json.Unmarshal(body, &sent)
			writer.WriteHeader(answerCode)
			_, _ = io.WriteString(writer, answer)
		}))
		DeferCleanup(server.Close)
		var err error
		model, err = receipt.NewVisionModel(server.Client(), server.URL+"/v1/", "google/gemma-4-e2b")
		Expect(err).NotTo(HaveOccurred())
		ctx = context.Background()
		photo = fakePhoto(16, 24)
	})

	It("asks the model at the chat completions endpoint for the reading, with the photo", func() {
		_, err := model.Read(ctx, photo)
		Expect(err).NotTo(HaveOccurred())

		Expect(paths).To(Equal([]string{"/v1/chat/completions"}))
		Expect(contentType).To(Equal("application/json"))
		Expect(sent.Model).To(Equal("google/gemma-4-e2b"))
		Expect(sent.Temperature).To(BeZero())
		Expect(sent.MaxTokens).To(BeNumerically(">", 0))
		Expect(sent.Messages).To(HaveLen(2))
		Expect(sent.Messages[0].Role).To(Equal("system"))
		Expect(sent.Messages[1].Role).To(Equal("user"))
		var parts []sentPart
		Expect(json.Unmarshal(sent.Messages[1].Content, &parts)).To(Succeed())
		Expect(parts).To(HaveLen(2))
		Expect(parts[0].Type).To(Equal("text"))
		Expect(parts[1].Type).To(Equal("image_url"))
		Expect(parts[1].ImageURL.URL).To(Equal("data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(photo)))
	})

	It("holds the model to the reading's JSON schema", func() {
		_, err := model.Read(ctx, photo)
		Expect(err).NotTo(HaveOccurred())

		format := sent.ResponseFormat
		Expect(format.Type).To(Equal("json_schema"))
		Expect(format.JSONSchema.Strict).To(BeTrue())
		Expect(format.JSONSchema.Schema["additionalProperties"]).To(BeFalse())
		Expect(format.JSONSchema.Schema["required"]).To(ConsistOf(
			"is_fuel_receipt", "total_paid", "volume", "volume_unit", "price_per_unit", "price_in_cents", "date", "time"))
		Expect(format.JSONSchema.Schema["properties"]).To(HaveLen(8))
	})

	It("never asks for the station or its address", func() {
		_, err := model.Read(ctx, photo)
		Expect(err).NotTo(HaveOccurred())

		var properties []string
		for name := range sent.ResponseFormat.JSONSchema.Schema["properties"].(map[string]any) {
			properties = append(properties, name)
		}
		Expect(strings.Join(properties, " ")).NotTo(MatchRegexp(`station|address|location|name`))
	})

	It("answers what the model read", func() {
		reading, err := model.Read(ctx, photo)

		Expect(err).NotTo(HaveOccurred())
		Expect(reading).To(Equal(expectedReading))
	})

	It("forgives a model that fenced its JSON in Markdown", func() {
		answer = chatAnswerWith("```json\n" + readingJSON + "\n```")

		reading, err := model.Read(ctx, photo)

		Expect(err).NotTo(HaveOccurred())
		Expect(reading).To(Equal(expectedReading))
	})

	It("can't read an answer that isn't the JSON asked for, and doesn't repeat it", func() {
		answer = chatAnswerWith("The total at Fake Fuels on 1 Fake Street was $65.83")

		_, err := model.Read(ctx, photo)

		Expect(err).To(MatchError(receipt.ErrUnreadable))
		Expect(err.Error()).NotTo(ContainSubstring("Fake Street"))
	})

	It("can't read a chat completion with no choices", func() {
		answer = `{"choices": []}`

		_, err := model.Read(ctx, photo)

		Expect(err).To(MatchError(receipt.ErrUnreadable))
	})

	It("can't read an answer that isn't a chat completion", func() {
		answer = `<html>LM Studio</html>`

		_, err := model.Read(ctx, photo)

		Expect(err).To(MatchError(receipt.ErrUnreadable))
	})

	It("says what the model's server answered when it isn't OK, naming only its host", func() {
		answerCode, answer = http.StatusBadRequest, `{"error": "model not loaded"}`

		_, err := model.Read(ctx, photo)

		Expect(err).To(HaveOccurred())
		Expect(err).NotTo(MatchError(receipt.ErrUnreadable))
		Expect(err.Error()).To(ContainSubstring("answered 400"))
		Expect(err.Error()).To(ContainSubstring(strings.TrimPrefix(server.URL, "http://")))
		Expect(err.Error()).NotTo(ContainSubstring("/chat/completions"))
	})

	It("never follows a redirect elsewhere", func() {
		elsewhere := 0
		other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere++ }))
		DeferCleanup(other.Close)
		redirecting := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
		DeferCleanup(redirecting.Close)
		redirectingModel, err := receipt.NewVisionModel(redirecting.Client(), redirecting.URL, "google/gemma-4-e2b")
		Expect(err).NotTo(HaveOccurred())

		_, err = redirectingModel.Read(ctx, photo)

		Expect(err).To(MatchError(ContainSubstring("answered 307")))
		Expect(elsewhere).To(BeZero())
	})

	It("says when the model can't be reached, naming only its host", func() {
		server.Close()

		_, err := model.Read(ctx, photo)

		Expect(err).To(MatchError(ContainSubstring("asking the receipt reader at " + strings.TrimPrefix(server.URL, "http://"))))
		Expect(err).NotTo(MatchError(receipt.ErrUnreadable))
		Expect(err.Error()).NotTo(ContainSubstring("/chat/completions"))
	})

	DescribeTable("turns down an address that isn't an http or https URL with a host",
		func(address string) {
			_, err := receipt.NewVisionModel(http.DefaultClient, address, "google/gemma-4-e2b")

			Expect(err).To(MatchError(receipt.ErrBadReaderURL))
		},
		Entry("another scheme", "ftp://nuc.example:1234/v1"),
		Entry("no host", "http:///v1"),
		Entry("not a URL", "http://[::1"),
	)
})
