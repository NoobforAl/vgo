// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package download

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NoobforAl/vgo/internal/apperr"
)

const (
	maxAttempts  = 5
	maxRedirects = 10
	firstDelay   = time.Second
	maxDelay     = 30 * time.Second
	// A server asking for a longer pause than this is not waited for.
	maxRetryAfter = 2 * time.Minute
	dialTimeout   = 30 * time.Second
	tlsTimeout    = 20 * time.Second
)

var (
	errRedirect = errors.New("redirect refused")
	errStalled  = errors.New("the server stopped sending data")
)

// retryable marks a failure that may not happen again.
type retryable struct {
	err   error
	after time.Duration // the pause the server asked for
}

func (e *retryable) Error() string { return e.err.Error() }
func (e *retryable) Unwrap() error { return e.err }

// client returns an HTTP client for one request. compress lets the transport ask
// for and undo gzip; files are fetched as the server stores them, so that sizes
// and ranges count the same bytes.
func (m *Manager) client(t *target, compress bool) (*http.Client, error) {
	tlsConfig, err := tlsConfig(t.req.TLS)
	if err != nil {
		return nil, ErrBadRequest.With("url", t.shown).With("reason", "the TLS settings cannot be used").Wrap(err)
	}
	transport := &http.Transport{
		Proxy:                 m.proxy,
		DialContext:           (&net.Dialer{Timeout: dialTimeout}).DialContext,
		TLSClientConfig:       tlsConfig,
		TLSHandshakeTimeout:   tlsTimeout,
		ResponseHeaderTimeout: m.stall,
		ForceAttemptHTTP2:     true,
		DisableCompression:    !compress,
	}
	return &http.Client{Transport: transport, CheckRedirect: t.redirect}, nil
}

func tlsConfig(o TLS) (*tls.Config, error) {
	config := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: o.Insecure, // #nosec G402 -- the user asked for it
	}
	if o.CACert != "" || o.CAPath != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			return nil, fmt.Errorf("read the system certificates: %w", err)
		}
		if o.CACert != "" {
			data, err := os.ReadFile(o.CACert)
			if err != nil {
				return nil, fmt.Errorf("read the CA certificate: %w", err)
			}
			if !pool.AppendCertsFromPEM(data) {
				return nil, fmt.Errorf("%s holds no PEM certificate", o.CACert)
			}
		}
		if o.CAPath != "" {
			if err := addDirectory(pool, o.CAPath); err != nil {
				return nil, err
			}
		}
		config.RootCAs = pool
	}
	if o.ClientCert != "" {
		data, err := os.ReadFile(o.ClientCert)
		if err != nil {
			return nil, fmt.Errorf("read the client certificate: %w", err)
		}
		pair, err := tls.X509KeyPair(data, data)
		if err != nil {
			return nil, fmt.Errorf("load the client certificate %s: %w", o.ClientCert, err)
		}
		config.Certificates = []tls.Certificate{pair}
	}
	return config, nil
}

func addDirectory(pool *x509.CertPool, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read the CA directory: %w", err)
	}
	found := false
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return fmt.Errorf("read the CA directory: %w", err)
		}
		found = pool.AppendCertsFromPEM(data) || found
	}
	if !found {
		return fmt.Errorf("%s holds no PEM certificate", dir)
	}
	return nil
}

// redirect decides what may follow the request to the next address.
func (t *target) redirect(next *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("%w: more than %d redirects", errRedirect, maxRedirects)
	}
	if next.URL.Scheme != "http" && next.URL.Scheme != "https" {
		return fmt.Errorf("%w: the server redirected to a %q URL", errRedirect, next.URL.Scheme)
	}
	first, previous := via[0], via[len(via)-1]
	next.Header.Del("Referer") // it repeats the earlier URL and its query
	trusted := t.req.LocationTrusted || sameOrigin(first.URL, next.URL)
	sending := false
	for name, values := range first.Header {
		if slices.Contains(safeHeaders, name) {
			continue
		}
		if trusted {
			next.Header[name] = slices.Clone(values)
			sending = true
		} else {
			next.Header.Del(name)
		}
	}
	if previous.URL.Scheme == "https" && next.URL.Scheme == "http" &&
		(sending || next.URL.User != nil || len(secretValues(next.URL)) > 0) {
		return fmt.Errorf("%w: it would send credentials without encryption, from https to http", errRedirect)
	}
	return nil
}

// sameOrigin reports whether credentials for a may be sent to b: the same host
// and port, or the same host upgraded from http to https.
func sameOrigin(a, b *url.URL) bool {
	if !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	if a.Scheme == "http" && b.Scheme == "https" && port(a) == "80" && port(b) == "443" {
		return true
	}
	return port(a) == port(b)
}

func port(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

// send makes one GET. extra holds the range or condition headers.
func (m *Manager) send(ctx context.Context, client *http.Client, t *target, extra http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.url.String(), nil)
	if err != nil {
		return nil, errors.New(t.scrub(err.Error()))
	}
	req.Header = t.header.Clone()
	req.Host = t.host
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", m.userAgent)
	}
	maps.Copy(req.Header, extra)
	resp, err := client.Do(req)
	if err != nil {
		return nil, t.networkError(err)
	}
	return resp, nil
}

// networkError removes the URL from an error of the HTTP client and says whether
// trying again can help.
func (t *target) networkError(err error) error {
	_, badCert := errors.AsType[*tls.CertificateVerificationError](err)
	permanent := badCert || errors.Is(err, errRedirect)
	text := err.Error()
	if ue, ok := errors.AsType[*url.Error](err); ok {
		text = ue.Err.Error()
	}
	clean := errors.New(t.scrub(text))
	if permanent {
		return clean
	}
	return &retryable{err: clean}
}

// statusError describes an answer that is not a success.
func (m *Manager) statusError(resp *http.Response) error {
	err := &StatusError{StatusCode: resp.StatusCode}
	if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
		return err
	}
	var after time.Duration
	value := resp.Header.Get("Retry-After")
	if seconds, parseErr := strconv.ParseInt(value, 10, 32); parseErr == nil {
		after = time.Duration(seconds) * time.Second
	} else if date, parseErr := http.ParseTime(value); parseErr == nil {
		after = date.Sub(m.now())
	}
	return &retryable{err: err, after: max(after, 0)}
}

// retry calls attempt until it succeeds, fails for good or has had its chances.
func (m *Manager) retry(ctx context.Context, t *target, attempt func() error) error {
	for n := 1; ; n++ {
		err := attempt()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ErrInterrupted.Wrap(ctx.Err())
		}
		again, ok := errors.AsType[*retryable](err)
		if !ok {
			return t.failure(err)
		}
		if n == maxAttempts {
			return t.failure(fmt.Errorf("gave up after %d attempts: %w", n, again.err))
		}
		if again.after > maxRetryAfter {
			return t.failure(fmt.Errorf("the server asks to wait %s: %w", again.after.Round(time.Second), again.err))
		}
		delay := min(firstDelay<<(n-1), maxDelay)
		// Jitter, so that several downloads do not return all at once.
		delay = delay/2 + rand.N(delay/2) // #nosec G404 -- jitter, not a secret
		delay = max(delay, again.after)
		m.say(t, fmt.Sprintf("Download failed: %s. Trying again in %s (attempt %d of %d).",
			again.err, delay.Round(100*time.Millisecond), n+1, maxAttempts))
		if err := m.sleep(ctx, delay); err != nil {
			return ErrInterrupted.Wrap(err)
		}
	}
}

// failure turns an error of an attempt into the error the user sees.
func (t *target) failure(err error) error {
	if _, ok := errors.AsType[*apperr.Error](err); ok {
		return err
	}
	return ErrDownload.With("url", t.shown).Wrap(err)
}

// watched is a response body that is abandoned when no data arrives for a while.
type watched struct {
	body  io.Reader
	timer *time.Timer
	stall time.Duration
}

func (w *watched) Read(p []byte) (int, error) {
	w.timer.Reset(w.stall)
	n, err := w.body.Read(p)
	w.timer.Stop()
	switch {
	case err == nil:
		return n, nil
	case errors.Is(err, io.EOF):
		return n, io.EOF
	}
	return n, fmt.Errorf("%w", err)
}

// exchange sends a request and gives handle the answer and its body. The body is
// dropped, and the failure can be retried, if it stalls.
func (m *Manager) exchange(ctx context.Context, client *http.Client, t *target, extra http.Header,
	handle func(resp *http.Response, body io.Reader) error,
) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	resp, err := m.send(ctx, client, t, extra)
	if err != nil {
		return err
	}
	timer := time.AfterFunc(m.stall, func() { cancel(errStalled) })
	timer.Stop()
	defer timer.Stop()
	err = handle(resp, &watched{body: resp.Body, timer: timer, stall: m.stall})
	// Closing a body that was not read in full only drops the connection.
	_ = resp.Body.Close()
	if err != nil && errors.Is(context.Cause(ctx), errStalled) {
		return &retryable{err: errStalled}
	}
	return err
}
