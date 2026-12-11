// Package receipt reads photos of fuel receipts into fill-ups. The phone
// sends a photo; it waits in the database, sealed, until a vision model on
// the home server (LM Studio's OpenAI-compatible API) reads it, which can
// take a while; the numbers are kept and the photo dropped; the app picks
// the numbers up from the database and the owner checks them before they
// become a fill-up. Photos never leave the home: the model runs there.
package receipt
