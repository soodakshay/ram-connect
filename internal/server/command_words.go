package server

import (
	"sync"
	"time"

	"ram-connect/internal/uconnect"
)

// The app follows a command for a minute and a half, so a quarter of an
// hour is plenty to remember Ram's word for it. The cap only matters if
// something polls far more commands than one person would send.
const (
	commandWordLifetime = 15 * time.Minute
	mostCommandWords    = 64
)

// heardWord is what Ram last said about one command, and when.
type heardWord struct {
	ramStatus string
	source    string
	heardAt   time.Time
}

// commandWords remembers Ram's last word for each command the app is
// following, so the log gets a line when the word changes rather than one
// for every poll. It forgets commands once they finish or get old, and
// never holds more than mostCommandWords.
type commandWords struct {
	mutex sync.Mutex
	words map[string]heardWord
}

func newCommandWords() *commandWords {
	return &commandWords{words: map[string]heardWord{}}
}

// isNews records Ram's word for a command that's still going and reports
// whether it differs from the last one heard. The first word heard for a
// command, even none, is news.
func (c *commandWords) isNews(commandID string, progress uconnect.CommandProgress, now time.Time) bool {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	c.forgetOldWords(now)
	previous, heardBefore := c.words[commandID]
	if !heardBefore && len(c.words) >= mostCommandWords {
		c.forgetOldestWord()
	}
	c.words[commandID] = heardWord{ramStatus: progress.RamStatus, source: progress.Source, heardAt: now}
	return !heardBefore || previous.ramStatus != progress.RamStatus || previous.source != progress.Source
}

// finished forgets a command the truck has answered.
func (c *commandWords) finished(commandID string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	delete(c.words, commandID)
}

func (c *commandWords) forgetOldWords(now time.Time) {
	for commandID, word := range c.words {
		if now.Sub(word.heardAt) > commandWordLifetime {
			delete(c.words, commandID)
		}
	}
}

func (c *commandWords) forgetOldestWord() {
	oldestID := ""
	var oldestAt time.Time
	for commandID, word := range c.words {
		if oldestID == "" || word.heardAt.Before(oldestAt) {
			oldestID, oldestAt = commandID, word.heardAt
		}
	}
	delete(c.words, oldestID)
}
