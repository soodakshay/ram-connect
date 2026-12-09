package config

import (
	"encoding/base64"
	"errors"
	"fmt"
)

const (
	defaultListenAddress = "0.0.0.0:8080"

	// OpenStreetMap's own tile server. Its policy asks for an app-specific
	// User-Agent, caching, and the attribution the PWA shows.
	defaultMapTileURL   = "https://tile.openstreetmap.org/{z}/{x}/{y}.png"
	defaultMapUserAgent = "ram-remote/1.0 (self-hosted truck dashboard)"

	sealingKeyLength = 32
)

var (
	// ErrMissingSealingKey means a database was given without the key that
	// seals the Ram session in it.
	ErrMissingSealingKey = errors.New("RAM_REMOTE_DATABASE_URL needs RAM_REMOTE_SEALING_KEY: 32 random bytes in base64, e.g. from `openssl rand -base64 32`")

	// ErrBadSealingKey means the key isn't 32 bytes of base64.
	ErrBadSealingKey = errors.New("RAM_REMOTE_SEALING_KEY must be 32 bytes in base64, e.g. from `openssl rand -base64 32`")
)

// Config is what ram-remote runs with. The database URL can hold a password
// and the sealing key is secret, so it prints redacted.
type Config struct {
	ListenAddress string
	// DatabaseURL is empty to keep everything in memory.
	DatabaseURL  string
	SealingKey   []byte
	MapTileURL   string
	MapUserAgent string
	// WarmupSends lets the morning warm-up actually start the truck. Off
	// unless RAM_REMOTE_WARMUP_SENDS is exactly "on" or "true": until
	// the owner says go, warm-ups are only decided and logged.
	WarmupSends bool
}

// Load reads the settings through lookup, which is os.Getenv outside tests.
func Load(lookup func(name string) string) (Config, error) {
	config := Config{
		ListenAddress: valueOr(lookup("RAM_REMOTE_LISTEN"), defaultListenAddress),
		DatabaseURL:   lookup("RAM_REMOTE_DATABASE_URL"),
		MapTileURL:    valueOr(lookup("RAM_REMOTE_MAP_TILE_URL"), defaultMapTileURL),
		MapUserAgent:  valueOr(lookup("RAM_REMOTE_MAP_USER_AGENT"), defaultMapUserAgent),
		WarmupSends:   switchedOn(lookup("RAM_REMOTE_WARMUP_SENDS")),
	}
	if config.DatabaseURL == "" {
		return config, nil
	}
	sealingKey, err := sealingKeyFrom(lookup("RAM_REMOTE_SEALING_KEY"))
	if err != nil {
		return Config{}, err
	}
	config.SealingKey = sealingKey
	return config, nil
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

// String leaves out the database URL and the sealing key.
func (c Config) String() string {
	return fmt.Sprintf("config.Config{ListenAddress: %q, database: %t, MapTileURL: %q, WarmupSends: %t}",
		c.ListenAddress, c.KeepsState(), c.MapTileURL, c.WarmupSends)
}

// GoString covers %#v, which ignores String.
func (c Config) GoString() string {
	return c.String()
}
