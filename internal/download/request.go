// Package download fetches files over HTTP with retry and resume
// (ARCHITECTURE section 15).
package download

import "net/http"

// Checksum is the expected digest of a file. The zero value expects nothing.
type Checksum struct {
	Type  string // md5, sha1, sha256, sha384 or sha512
	Value string // hexadecimal
}

// TLS changes how a server's certificate is checked.
type TLS struct {
	Insecure   bool
	CACert     string // a PEM file added to the system roots
	CAPath     string // a directory of PEM files added to the system roots
	ClientCert string // a PEM file holding a certificate and its key
}

// Request is one thing to fetch. Only http and https URLs are fetched: callers
// read local files themselves.
type Request struct {
	URL      string
	Checksum Checksum
	TLS      TLS
	Header   http.Header
	// LocationTrusted sends credentials on to a redirect to another host.
	LocationTrusted bool
	// Restart throws away a partial file instead of continuing it.
	Restart bool
	// Label names the download in the progress display.
	Label string
}

// Result is a complete, checked file.
type Result struct {
	Path    string
	Size    int64
	Resumed bool // an earlier partial file was continued
}
