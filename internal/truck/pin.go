package truck

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"ram-connect/internal/uconnect"
)

// ErrPINAttempts means Ram turned down too many PINs lately, so no more
// are tried for a while: Ram may lock remote commands after a few wrong
// ones, and the PWA can't know how many Ram allows.
var ErrPINAttempts = errors.New("too many wrong pins lately")

// Three wrong PINs in a quarter of an hour, counting ones turned down when
// a command went out, and the next try waits.
const (
	wrongPINsAllowed = 3
	wrongPINWindow   = 15 * time.Minute
)

// pinGuard counts the PINs Ram turned down lately, and lets one PIN check
// run at a time so two taps can't both use up a try.
type pinGuard struct {
	checking sync.Mutex

	mutex     sync.Mutex
	clock     uconnect.Clock
	wrongPINs []time.Time
}

func newPINGuard(clock uconnect.Clock) *pinGuard {
	return &pinGuard{clock: clock}
}

// allowsAnotherTry forgets wrong PINs older than the window and says
// whether there's room for one more.
func (g *pinGuard) allowsAnotherTry() bool {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	cutoff := g.clock.Now().Add(-wrongPINWindow)
	g.wrongPINs = slices.DeleteFunc(g.wrongPINs, func(at time.Time) bool { return !at.After(cutoff) })
	return len(g.wrongPINs) < wrongPINsAllowed
}

func (g *pinGuard) noteWrongPIN() {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	g.wrongPINs = append(g.wrongPINs, g.clock.Now())
}

func (g *pinGuard) noteRightPIN() {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	g.wrongPINs = nil
}

// WatchPINAttempts sets the clock the wrong-PIN count goes by. New uses the
// system clock, so this is only needed to swap it.
func (t *Truck) WatchPINAttempts(clock uconnect.Clock) {
	t.pins = newPINGuard(clock)
}

// SetPIN checks pin with Ram and, once Ram takes it, keeps it for
// commands. A PIN Ram turns down leaves the saved one as it was. The check
// sends the truck nothing.
func (t *Truck) SetPIN(ctx context.Context, pin string) error {
	t.pins.checking.Lock()
	defer t.pins.checking.Unlock()

	if !t.pins.allowsAnotherTry() {
		return ErrPINAttempts
	}
	access, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return err
	}
	err = t.ramAPI.CheckPIN(ctx, access, vehicle, pin)
	if errors.Is(err, uconnect.ErrPINRejected) {
		t.pins.noteWrongPIN()
	}
	if err != nil {
		return err
	}
	t.pins.noteRightPIN()
	return t.keeper.SetPIN(ctx, pin)
}
