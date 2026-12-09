// Package auth registers WebAuthn passkeys for a device and checks them
// before a command. A passkey is bound to the device cookie's hash, so a
// credential approves commands for the browser that enrolled it. The service
// wraps go-webauthn: registration and assertion ceremonies behind a small
// interface, credentials kept in the store, and short-lived single-use
// approval tokens. With no public URL passkeys are off and every method
// answers ErrUnavailable.
package auth
