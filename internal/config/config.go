package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

const (
	defaultListenAddress = "0.0.0.0:8080"

	// OpenStreetMap's own tile server. Its policy asks for an app-specific
	// User-Agent, caching, and the attribution the PWA shows.
	defaultMapTileURL   = "https://tile.openstreetmap.org/{z}/{x}/{y}.png"
	defaultMapUserAgent = "ram-connect/1.0 (self-hosted truck dashboard)"

	// The vision model the owner runs in LM Studio on the home server. The
	// 12B one on the NUC's CPU: the small e2b misread a real pump's
	// LCD digits (8803.12 for 88.03) whatever it was told, Dec 11.
	defaultReceiptReaderModel = "google/gemma-4-12b"

	sealingKeyLength = 32
)

var (
	// ErrMissingSealingKey means a database was given without the key that
	// seals the Ram session in it.
	ErrMissingSealingKey = errors.New("RAM_CONNECT_DATABASE_URL needs RAM_CONNECT_SEALING_KEY: 32 random bytes in base64, e.g. from `openssl rand -base64 32`")

	// ErrBadSealingKey means the key isn't 32 bytes of base64.
	ErrBadSealingKey = errors.New("RAM_CONNECT_SEALING_KEY must be 32 bytes in base64, e.g. from `openssl rand -base64 32`")

	// ErrBadPublicURL means the public URL isn't an https origin.
	ErrBadPublicURL = errors.New("RAM_CONNECT_PUBLIC_URL must be an https URL with a host, e.g. https://ram-connect.example.ts.net")

	// ErrBadReceiptReaderURL means the receipt reader's address isn't a
	// plain http or https URL.
	ErrBadReceiptReaderURL = errors.New("RAM_CONNECT_RECEIPT_READER_URL must be an http or https URL with a host and " +
		"no password or query, e.g. http://10.0.2.2:1234/v1 for LM Studio on the VM's host")

	// ErrBadAlexaSkillID means the Alexa skill's ID isn't one Amazon gives.
	ErrBadAlexaSkillID = errors.New("RAM_CONNECT_ALEXA_SKILL_ID must be the skill's ID from the Alexa developer console, " +
		"starting amzn1.ask.skill.")

	// ErrBadAlexaStartPIN means the voice PIN for starting isn't four digits.
	ErrBadAlexaStartPIN = errors.New("RAM_CONNECT_ALEXA_START_PIN must be four digits")
)

// Config is what ram-connect runs with. The database URL can hold a password
// and the sealing key is secret, so it prints redacted.
type Config struct {
	ListenAddress string
	// DatabaseURL is empty to keep everything in memory.
	DatabaseURL string
	// PublicURL is the origin browsers reach the app at, such as
	// https://ram-connect.example.ts.net. It's empty when passkeys are off.
	PublicURL    string
	SealingKey   []byte
	MapTileURL   string
	MapUserAgent string
	// WarmupSends lets the morning warm-up actually start the truck. Off
	// unless RAM_CONNECT_WARMUP_SENDS is exactly "on" or "true": until
	// the owner says go, warm-ups are only decided and logged.
	WarmupSends bool
	// ReceiptReaderURL is the OpenAI-compatible API of the vision model that
	// reads fuel receipts, such as LM Studio's on the home server. It's
	// empty when receipt scanning is off.
	ReceiptReaderURL   string
	ReceiptReaderModel string
	// AlexaSkillID is the owner's own Alexa skill, the only one whose
	// requests are taken. Empty turns Alexa off.
	AlexaSkillID string
	// AlexaStartPIN is spoken to start the truck by voice. It isn't the Ram
	// PIN. Empty means Alexa can't start the truck.
	AlexaStartPIN string
}

// Load reads the settings through lookup, which is os.Getenv outside tests.
// Each is RAM_CONNECT_<name>, or the RAM_REMOTE_<name> it was called before
// the rename, so an older env file still works.
func Load(lookupVariable func(name string) string) (Config, error) {
	lookup := func(name string) string {
		return valueOr(lookupVariable(name), lookupVariable(strings.Replace(name, "RAM_CONNECT_", "RAM_REMOTE_", 1)))
	}
	publicURL, err := publicURLFrom(lookup("RAM_CONNECT_PUBLIC_URL"))
	if err != nil {
		return Config{}, err
	}
	receiptReaderURL, err := receiptReaderURLFrom(lookup("RAM_CONNECT_RECEIPT_READER_URL"))
	if err != nil {
		return Config{}, err
	}
	alexaSkillID, alexaStartPIN, err := alexaFrom(lookup("RAM_CONNECT_ALEXA_SKILL_ID"), lookup("RAM_CONNECT_ALEXA_START_PIN"))
	if err != nil {
		return Config{}, err
	}
	config := Config{
		AlexaSkillID:  alexaSkillID,
		AlexaStartPIN: alexaStartPIN,
		ListenAddress: valueOr(lookup("RAM_CONNECT_LISTEN"), defaultListenAddress),
		DatabaseURL:   lookup("RAM_CONNECT_DATABASE_URL"),
		PublicURL:     publicURL,
		MapTileURL:    valueOr(lookup("RAM_CONNECT_MAP_TILE_URL"), defaultMapTileURL),
		MapUserAgent:  valueOr(lookup("RAM_CONNECT_MAP_USER_AGENT"), defaultMapUserAgent),
		WarmupSends:   switchedOn(lookup("RAM_CONNECT_WARMUP_SENDS")),

		ReceiptReaderURL:   receiptReaderURL,
		ReceiptReaderModel: valueOr(lookup("RAM_CONNECT_RECEIPT_READER_MODEL"), defaultReceiptReaderModel),
	}
	if config.DatabaseURL == "" {
		return config, nil
	}
	sealingKey, err := sealingKeyFrom(lookup("RAM_CONNECT_SEALING_KEY"))
	if err != nil {
		return Config{}, err
	}
	config.SealingKey = sealingKey
	return config, nil
}

// publicURLFrom keeps only the origin: WebAuthn matches on scheme and host,
// and the app's paths and queries aren't part of who it is. Hosts are
// canonicalised the way the WebAuthn spec wants them: lower-case, no trailing
// dot, and a domain rather than an IP address.
func publicURLFrom(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", ErrBadPublicURL
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	host = strings.TrimSuffix(host, ".")
	if scheme != "https" || host == "" || net.ParseIP(host) != nil {
		return "", ErrBadPublicURL
	}
	origin := scheme + "://" + host
	if port := parsed.Port(); port != "" {
		origin += ":" + port
	}
	return origin, nil
}

// alexaFrom checks the skill ID and the voice PIN for starting.
func alexaFrom(skillID, startPIN string) (string, string, error) {
	if skillID != "" && !strings.HasPrefix(skillID, "amzn1.ask.skill.") {
		return "", "", ErrBadAlexaSkillID
	}
	if startPIN != "" && !isFourDigits(startPIN) {
		return "", "", ErrBadAlexaStartPIN
	}
	return skillID, startPIN, nil
}

func isFourDigits(value string) bool {
	if len(value) != 4 {
		return false
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

// receiptReaderURLFrom takes plain http as well as https: the reader is on
// the home server, reached from the VM over VirtualBox's own network. It
// refuses a password or query, which would end up in logs.
func receiptReaderURLFrom(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", ErrBadReceiptReaderURL
	}
	scheme := strings.ToLower(parsed.Scheme)
	plain := parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == ""
	if (scheme != "http" && scheme != "https") || parsed.Host == "" || !plain {
		return "", ErrBadReceiptReaderURL
	}
	return strings.TrimSuffix(value, "/"), nil
}

func sealingKeyFrom(encoded string) ([]byte, error) {
	if encoded == "" {
		return nil, ErrMissingSealingKey
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != sealingKeyLength {
		return nil, ErrBadSealingKey
	}
	return key, nil
}

// switchedOn is true only for an exact "on" or "true". Anything else,
// a typo included, leaves the switch off, the safe side.
func switchedOn(value string) bool {
	return value == "on" || value == "true"
}

func valueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// KeepsState reports whether sign-ins and trips survive a restart.
func (c Config) KeepsState() bool {
	return c.DatabaseURL != ""
}

// String leaves out the database URL, the sealing key and the public URL's
// and receipt reader's hosts, which can name a private network.
func (c Config) String() string {
	return fmt.Sprintf("config.Config{ListenAddress: %q, database: %t, MapTileURL: %q, WarmupSends: %t, passkeys: %t, "+
		"receiptReader: %t, alexa: %t, alexaStarts: %t}",
		c.ListenAddress, c.KeepsState(), c.MapTileURL, c.WarmupSends, c.PublicURL != "", c.ReceiptReaderURL != "",
		c.AlexaSkillID != "", c.AlexaStartPIN != "")
}

// GoString covers %#v, which ignores String.
func (c Config) GoString() string {
	return c.String()
}
