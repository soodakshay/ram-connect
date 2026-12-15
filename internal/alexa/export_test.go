package alexa

import (
	"crypto/x509"
	"net/http"
	"time"
)

// AnswerWithin shortens how long the skill waits for Ram, for specs.
func (s *Skill) AnswerWithin(wait time.Duration) {
	s.answerWithin = wait
}

// NewSignatureCheckerWithRoots trusts only roots, for specs.
func NewSignatureCheckerWithRoots(client *http.Client, roots *x509.CertPool, now func() time.Time) *SignatureChecker {
	return newSignatureChecker(client, roots, now)
}
