package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrPasskeyDevice means a credential ID already belongs to another device,
// so it can't be moved or saved over.
var ErrPasskeyDevice = errors.New("the passkey belongs to another device")

// Passkey is a WebAuthn credential a device registered, kept as the
// library's opaque JSON. A device can have several; the credential ID names
// one everywhere.
type Passkey struct {
	CredentialID []byte
	DeviceHash   []byte
	Name         string
	Credential   []byte
	CreatedAt    time.Time
	LastUsedAt   *time.Time
}

// SavePasskey keeps a credential. A re-save for the same device changes only
// its name and credential, keeping when it was made and last used. A
// credential ID that belongs to another device is refused.
func (p *Postgres) SavePasskey(ctx context.Context, passkey Passkey) error {
	var stored []byte
	err := p.pool.QueryRow(ctx, `INSERT INTO passkeys
			(credential_id, device_hash, name, credential, created_at, last_used_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (credential_id) DO UPDATE SET
			name = EXCLUDED.name, credential = EXCLUDED.credential
		WHERE passkeys.device_hash = EXCLUDED.device_hash
		RETURNING credential_id`,
		passkey.CredentialID, passkey.DeviceHash, passkey.Name, passkey.Credential,
		passkey.CreatedAt, passkey.LastUsedAt).Scan(&stored)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return passkeyDeviceConflict()
	case err != nil:
		return databaseTrouble("saving a passkey", err)
	}
	return nil
}

// PasskeysForDevice returns a device's credentials, oldest first.
func (p *Postgres) PasskeysForDevice(ctx context.Context, deviceHash []byte) ([]Passkey, error) {
	rows, _ := p.pool.Query(ctx, `SELECT credential_id, device_hash, name, credential, created_at, last_used_at
		FROM passkeys WHERE device_hash = $1 ORDER BY created_at, credential_id`, deviceHash)
	passkeys, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Passkey])
	if err != nil {
		return nil, databaseTrouble("reading the device's passkeys", err)
	}
	return passkeys, nil
}

// UpdatePasskeyUse notes when a credential was last used and its new sign
// count, which lives inside the credential JSON. An unknown credential is
// left alone.
func (p *Postgres) UpdatePasskeyUse(ctx context.Context, credentialID []byte, signCount uint32, usedAt time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE passkeys SET
			credential = jsonb_set(
				jsonb_set(credential, '{authenticator}', COALESCE(credential->'authenticator', '{}'::jsonb), true),
				'{authenticator,signCount}', to_jsonb($3::bigint), true),
			last_used_at = $2
		WHERE credential_id = $1`,
		credentialID, usedAt, signCount)
	if err != nil {
		return databaseTrouble("noting the passkey's use", err)
	}
	return nil
}

// DeletePasskey forgets a credential, but only for the device it belongs to.
func (p *Postgres) DeletePasskey(ctx context.Context, credentialID, deviceHash []byte) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM passkeys WHERE credential_id = $1 AND device_hash = $2`,
		credentialID, deviceHash)
	if err != nil {
		return databaseTrouble("forgetting the passkey", err)
	}
	return nil
}

// DeletePasskeysForDevice forgets every passkey a device registered.
func (p *Postgres) DeletePasskeysForDevice(ctx context.Context, deviceHash []byte) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM passkeys WHERE device_hash = $1`, deviceHash)
	if err != nil {
		return databaseTrouble("forgetting the device's passkeys", err)
	}
	return nil
}

func (m *Memory) SavePasskey(_ context.Context, passkey Passkey) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if m.passkeys == nil {
		m.passkeys = map[string]Passkey{}
	}
	if existing, found := m.passkeys[string(passkey.CredentialID)]; found {
		if !bytes.Equal(existing.DeviceHash, passkey.DeviceHash) {
			return passkeyDeviceConflict()
		}
		passkey.CreatedAt = existing.CreatedAt
		passkey.LastUsedAt = existing.LastUsedAt
	}
	m.passkeys[string(passkey.CredentialID)] = copyPasskey(passkey)
	return nil
}

func (m *Memory) PasskeysForDevice(_ context.Context, deviceHash []byte) ([]Passkey, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	passkeys := []Passkey{}
	for _, passkey := range m.passkeys {
		if bytes.Equal(passkey.DeviceHash, deviceHash) {
			passkeys = append(passkeys, copyPasskey(passkey))
		}
	}
	slices.SortFunc(passkeys, func(a, b Passkey) int {
		if order := a.CreatedAt.Compare(b.CreatedAt); order != 0 {
			return order
		}
		return bytes.Compare(a.CredentialID, b.CredentialID)
	})
	return passkeys, nil
}

func (m *Memory) UpdatePasskeyUse(_ context.Context, credentialID []byte, signCount uint32, usedAt time.Time) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	passkey, found := m.passkeys[string(credentialID)]
	if !found {
		return nil
	}
	credential, err := passkeyWithSignCount(passkey.Credential, signCount)
	if err != nil {
		return fmt.Errorf("updating the passkey's sign count: %w", err)
	}
	passkey.Credential = credential
	passkey.LastUsedAt = &usedAt
	m.passkeys[string(credentialID)] = passkey
	return nil
}

func (m *Memory) DeletePasskey(_ context.Context, credentialID, deviceHash []byte) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	passkey, found := m.passkeys[string(credentialID)]
	if found && bytes.Equal(passkey.DeviceHash, deviceHash) {
		delete(m.passkeys, string(credentialID))
	}
	return nil
}

func (m *Memory) DeletePasskeysForDevice(_ context.Context, deviceHash []byte) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	for credentialID, passkey := range m.passkeys {
		if bytes.Equal(passkey.DeviceHash, deviceHash) {
			delete(m.passkeys, credentialID)
		}
	}
	return nil
}

// passkeyDeviceConflict is the error both stores give for a credential ID
// already owned by another device.
func passkeyDeviceConflict() error {
	return fmt.Errorf("saving a passkey: %w", ErrPasskeyDevice)
}

// copyPasskey keeps the memory store's value apart from the caller's.
func copyPasskey(passkey Passkey) Passkey {
	passkey.CredentialID = slices.Clone(passkey.CredentialID)
	passkey.DeviceHash = slices.Clone(passkey.DeviceHash)
	passkey.Credential = slices.Clone(passkey.Credential)
	if passkey.LastUsedAt != nil {
		lastUsedAt := *passkey.LastUsedAt
		passkey.LastUsedAt = &lastUsedAt
	}
	return passkey
}

// passkeyWithSignCount updates the sign count inside the credential JSON
// without knowing the library's type.
func passkeyWithSignCount(credential []byte, signCount uint32) ([]byte, error) {
	var stored map[string]any
	if err := json.Unmarshal(credential, &stored); err != nil {
		return nil, err
	}
	authenticator, ok := stored["authenticator"].(map[string]any)
	if !ok {
		authenticator = map[string]any{}
		stored["authenticator"] = authenticator
	}
	authenticator["signCount"] = signCount
	return json.Marshal(stored)
}
