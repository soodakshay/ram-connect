package warmup

import "time"

// Clock tells the time and waits. SystemClock is the real one.
type Clock interface {
	Now() time.Time
	After(wait time.Duration) <-chan time.Time
}

type SystemClock struct{}

func (SystemClock) Now() time.Time {
	return time.Now()
}

func (SystemClock) After(wait time.Duration) <-chan time.Time {
	return time.After(wait)
}
