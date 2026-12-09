package uconnect

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// The API sends many values either as JSON numbers or as strings ("32.0"),
// and says "null" or "NA" when it doesn't know. These types read both and
// treat anything unreadable as missing rather than failing the whole answer.

// optionalNumber is a number that may be missing.
type optionalNumber struct {
	value   float64
	present bool
}

func (n *optionalNumber) UnmarshalJSON(data []byte) error {
	value, err := strconv.ParseFloat(jsonText(data), 64)
	present := err == nil && !math.IsNaN(value) && !math.IsInf(value, 0)
	*n = optionalNumber{value: value, present: present}
	return nil
}

// pointer returns the number, or nil when it's missing.
func (n optionalNumber) pointer() *float64 {
	if !n.present {
		return nil
	}
	value := n.value
	return &value
}

// optionalBool is a true/false that may be missing.
type optionalBool struct {
	value   bool
	present bool
}

// pointer returns the true/false, or nil when it's missing.
func (b optionalBool) pointer() *bool {
	if !b.present {
		return nil
	}
	value := b.value
	return &value
}

func (b *optionalBool) UnmarshalJSON(data []byte) error {
	switch strings.ToLower(jsonText(data)) {
	case "true":
		*b = optionalBool{value: true, present: true}
	case "false":
		*b = optionalBool{value: false, present: true}
	default:
		*b = optionalBool{}
	}
	return nil
}

// flexibleText is text the API sends either as a string ("200") or as a
// number (200). Null reads as empty.
type flexibleText string

func (t *flexibleText) UnmarshalJSON(data []byte) error {
	*t = flexibleText(jsonText(data))
	return nil
}

// jsonText returns a JSON string's text, or any other JSON value as written.
func jsonText(data []byte) string {
	var text string
	if json.Unmarshal(data, &text) == nil {
		return text
	}
	return string(data)
}

// statusIs reports whether a status word ("LOCKED", "ON") is the expected
// one, or nil when the API doesn't know.
func statusIs(status, expected string) *bool {
	switch strings.ToUpper(status) {
	case "", "NA", "NULL":
		return nil
	}
	matches := strings.EqualFold(status, expected)
	return &matches
}
