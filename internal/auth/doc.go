// Package auth decides who gets to send commands: the caller must be on the
// tailnet as an allowed user, and risky commands (start, unlock) also need a
// passkey confirmation.
package auth
