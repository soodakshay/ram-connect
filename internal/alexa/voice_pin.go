package alexa

import (
	"sync"
	"time"
)

// Three wrong voice PINs in 15 minutes stop starting by voice for a while,
// like the app's own PIN guard: anyone near the speaker can guess.
const (
	wrongVoicePINsAllowed = 3
	wrongVoicePINWindow   = 15 * time.Minute
)

type voicePINGuard struct {
	now    func() time.Time
	mutex  sync.Mutex
	wrongs []time.Time
}

func newVoicePINGuard(now func() time.Time) *voicePINGuard {
	return &voicePINGuard{now: now}
}

func (g *voicePINGuard) allowsAnotherTry() bool {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	g.forgetOld()
	return len(g.wrongs) < wrongVoicePINsAllowed
}

func (g *voicePINGuard) noteWrong() {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	g.wrongs = append(g.wrongs, g.now())
}

func (g *voicePINGuard) noteRight() {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	g.wrongs = nil
}

// forgetOld drops wrong tries older than the window. The caller holds the
// lock.
func (g *voicePINGuard) forgetOld() {
	cutoff := g.now().Add(-wrongVoicePINWindow)
	kept := g.wrongs[:0]
	for _, at := range g.wrongs {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	g.wrongs = kept
}
