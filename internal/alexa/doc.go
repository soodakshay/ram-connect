// Package alexa answers the owner's own Alexa skill: lock the truck, stop
// the engine, and start it with a spoken voice PIN. There is no unlock, by
// the owner's choice (Dec 15). The skill's requests come from Amazon over
// the internet, so each one must carry Amazon's signature and the
// owner's skill ID before anything reaches the truck.
package alexa
