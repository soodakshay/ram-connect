// Package store keeps what ram-connect needs across restarts: the devices
// that signed in, the Ram session, and finished trips. Postgres keeps them
// in a database, with the Ram session encrypted; Memory keeps the same
// things in memory, for running without a database and for tests.
package store
