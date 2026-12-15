package alexa

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

// ErrNotFromAmazon means a request's signature didn't prove Amazon sent it.
var ErrNotFromAmazon = errors.New("the request isn't signed by Amazon")

// Amazon signs with a certificate for this name, kept in this S3 folder
// (Alexa's "verifying that the request was sent by Alexa").
const (
	signingHost       = "echo-api.amazon.com"
	chainHost         = "s3.amazonaws.com"
	chainFolder       = "/echo.api/"
	chainFetchTimeout = 5 * time.Second
	mostChainBytes    = 64 << 10
)

// SignatureChecker proves a request came from Amazon. Certificate chains
// are fetched once per URL and checked again on every request, since they
// can expire.
type SignatureChecker struct {
	client *http.Client
	roots  *x509.CertPool
	now    func() time.Time

	mutex  sync.Mutex
	chains map[string][]*x509.Certificate
}

// NewSignatureChecker checks against the system's trusted roots.
func NewSignatureChecker(client *http.Client, now func() time.Time) *SignatureChecker {
	return newSignatureChecker(client, nil, now)
}

func newSignatureChecker(client *http.Client, roots *x509.CertPool, now func() time.Time) *SignatureChecker {
	noRedirects := *client
	noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &SignatureChecker{client: &noRedirects, roots: roots, now: now, chains: map[string][]*x509.Certificate{}}
}

// Check proves body was signed (Signature-256) by the certificate at
// chainURL, and that certificate is Amazon's.
func (c *SignatureChecker) Check(ctx context.Context, chainURL, signature string, body []byte) error {
	parsedURL, err := checkChainURL(chainURL)
	if err != nil {
		return err
	}
	chain, err := c.chain(ctx, parsedURL)
	if err != nil {
		return err
	}
	if err := c.checkChain(chain); err != nil {
		return err
	}
	return checkSignature(chain[0], signature, body)
}

// checkChainURL allows only https on Amazon's S3 host, port 443, in the
// echo.api folder once the path is cleaned.
func checkChainURL(chainURL string) (*url.URL, error) {
	parsed, err := url.Parse(chainURL)
	if err != nil {
		return nil, fmt.Errorf("%w: the certificate URL doesn't parse", ErrNotFromAmazon)
	}
	cleanPath := path.Clean(parsed.Path)
	allowed := strings.EqualFold(parsed.Scheme, "https") &&
		strings.EqualFold(parsed.Hostname(), chainHost) &&
		(parsed.Port() == "" || parsed.Port() == "443") &&
		strings.HasPrefix(cleanPath, chainFolder)
	if !allowed {
		return nil, fmt.Errorf("%w: the certificate isn't in Amazon's place for it", ErrNotFromAmazon)
	}
	return parsed, nil
}

func (c *SignatureChecker) chain(ctx context.Context, parsedURL *url.URL) ([]*x509.Certificate, error) {
	chainURL := parsedURL.String()
	c.mutex.Lock()
	kept, found := c.chains[chainURL]
	c.mutex.Unlock()
	if found {
		return kept, nil
	}
	chain, err := c.fetchChain(ctx, parsedURL)
	if err != nil {
		return nil, err
	}
	c.mutex.Lock()
	c.chains[chainURL] = chain
	c.mutex.Unlock()
	return chain, nil
}

func (c *SignatureChecker) fetchChain(ctx context.Context, parsedURL *url.URL) ([]*x509.Certificate, error) {
	ctx, cancel := context.WithTimeout(ctx, chainFetchTimeout)
	defer cancel()
	request := (&http.Request{Method: http.MethodGet, URL: parsedURL, Header: http.Header{}}).WithContext(ctx)
	response, err := c.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetching Amazon's certificate from %s: %w", chainHost, withoutURL(err))
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetching Amazon's certificate from %s: HTTP %d", chainHost, response.StatusCode)
	}
	pemBytes, err := io.ReadAll(io.LimitReader(response.Body, mostChainBytes))
	if err != nil {
		return nil, fmt.Errorf("reading Amazon's certificate: %w", err)
	}
	return parseChain(pemBytes)
}

// withoutURL drops the URL Go's HTTP errors carry, so the error names
// only the host.
func withoutURL(err error) error {
	var urlError *url.Error
	if errors.As(err, &urlError) {
		err = urlError.Err
	}
	return err
}

func parseChain(pemBytes []byte) ([]*x509.Certificate, error) {
	var chain []*x509.Certificate
	for {
		var block *pem.Block
		block, pemBytes = pem.Decode(pemBytes)
		if block == nil {
			break
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: a certificate doesn't parse", ErrNotFromAmazon)
		}
		chain = append(chain, certificate)
	}
	if len(chain) == 0 {
		return nil, fmt.Errorf("%w: no certificate came", ErrNotFromAmazon)
	}
	return chain, nil
}

// checkChain needs the first certificate to be for Amazon's signing name,
// valid now, and chained through the rest to a trusted root.
func (c *SignatureChecker) checkChain(chain []*x509.Certificate) error {
	intermediates := x509.NewCertPool()
	for _, certificate := range chain[1:] {
		intermediates.AddCert(certificate)
	}
	_, err := chain[0].Verify(x509.VerifyOptions{
		DNSName:       signingHost,
		Intermediates: intermediates,
		Roots:         c.roots,
		CurrentTime:   c.now(),
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotFromAmazon, err)
	}
	return nil
}

func checkSignature(certificate *x509.Certificate, signature string, body []byte) error {
	signatureBytes, err := base64.StdEncoding.DecodeString(signature)
	if err != nil || signature == "" {
		return fmt.Errorf("%w: the signature isn't base64", ErrNotFromAmazon)
	}
	publicKey, isRSA := certificate.PublicKey.(*rsa.PublicKey)
	if !isRSA {
		return fmt.Errorf("%w: the certificate's key isn't RSA", ErrNotFromAmazon)
	}
	digest := sha256.Sum256(body)
	if err := rsa.VerifyPKCS1v15(publicKey, crypto.SHA256, digest[:], signatureBytes); err != nil {
		return fmt.Errorf("%w: the signature doesn't match the request", ErrNotFromAmazon)
	}
	return nil
}
