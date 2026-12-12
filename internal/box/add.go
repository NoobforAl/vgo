// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package box

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/download"
	"github.com/NoobforAl/vgo/internal/state"
)

// directVersion is the version of a box added without a catalog.
const directVersion = "0"

// AddRequest is what `box add` was asked to do.
type AddRequest struct {
	// Sources is a path, a file: or http(s) URL of a box or of its catalog
	// metadata, or a catalog name such as "org/name". Further ones are mirrors
	// of a box file.
	Sources []string
	// Name is required for a box file, and must match a catalog's name.
	Name string
	// Version constrains the catalog version.
	Version string
	// Providers are acceptable ones, the preferred first.
	Providers []string
	// Architecture is ArchAuto (or empty), ArchNone or a name.
	Architecture string
	// Checksum is for a box file. A catalog gives its own.
	Checksum download.Checksum
	Force    bool // replace an installed box
	Clean    bool // start an interrupted download over

	TLS             download.TLS
	LocationTrusted bool
	// ServerURL is the configured box_server_url.
	ServerURL string

	// Choose picks one of several providers. Nil fails.
	Choose func(ctx context.Context, providers []string) (string, error)
	// Confirm accepts a lack of disk space. Nil refuses.
	Confirm func(ctx context.Context, shortage Shortage) (bool, error)
	// Report receives messages about the progress. Nil drops them.
	Report func(message string)
}

type sourceKind int

const (
	sourceLocal sourceKind = iota + 1
	sourceRemote
	sourceShort
)

type source struct {
	kind  sourceKind
	value string // an absolute path, a URL or a catalog name
}

var (
	driveLetter = regexp.MustCompile(`^[a-zA-Z]:`)
	urlScheme   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]+:`)
	shortName   = regexp.MustCompile(`^[^/]+/[^/]+$`)
)

// classifyURL tells a file of this computer from a URL.
func (s *Store) classifyURL(raw string) (source, error) {
	text := strings.ReplaceAll(raw, `\`, "/")
	switch {
	case strings.HasPrefix(strings.ToLower(text), "file:"):
		path, err := s.fileURLPath(text)
		return source{sourceLocal, path}, err
	case !driveLetter.MatchString(text) && urlScheme.MatchString(text):
		lower := strings.ToLower(text)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			return source{sourceRemote, raw}, nil
		}
		return source{}, ErrUnsupportedSource.With("url", scrub(raw)).
			With("reason", "only files and http, https and file URLs are supported")
	}
	path, err := s.absPath(text)
	return source{sourceLocal, path}, err
}

// classify is classifyURL for a source the user names, which may also be a
// catalog name.
func (s *Store) classify(raw string) (source, error) {
	src, err := s.classifyURL(raw)
	if err != nil || src.kind != sourceLocal {
		return src, err
	}
	text := strings.ReplaceAll(raw, `\`, "/")
	if shortName.MatchString(text) && !strings.HasPrefix(text, ".") && !driveLetter.MatchString(text) &&
		!urlScheme.MatchString(text) && !isFile(src.value) {
		return source{sourceShort, text}, nil
	}
	return src, nil
}

func (s *Store) absPath(path string) (string, error) {
	path = filepath.FromSlash(path)
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	wd, err := s.platform.Getwd()
	if err != nil {
		return "", fmt.Errorf("find the working directory: %w", err)
	}
	return filepath.Join(wd, path), nil
}

func (s *Store) fileURLPath(raw string) (string, error) {
	rest := raw[len("file:"):]
	if after, ok := strings.CutPrefix(rest, "//"); ok {
		host, path, _ := strings.Cut(after, "/")
		switch {
		case driveLetter.MatchString(host): // file://C:/box
			rest = after
		case host == "" || strings.EqualFold(host, "localhost"):
			rest = "/" + path
		default:
			return "", ErrUnsupportedSource.With("url", scrub(raw)).With("reason", "it names another computer")
		}
	}
	if decoded, err := url.PathUnescape(rest); err == nil {
		rest = decoded
	}
	if trimmed := strings.TrimPrefix(rest, "/"); driveLetter.MatchString(trimmed) {
		rest = trimmed
	}
	return s.absPath(rest)
}

func fileURL(path string) string {
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

// serverURL returns the catalog server: VAGRANT_SERVER_URL, else the
// configured one. vgo has no default (ADR-007).
func (s *Store) serverURL(configured, name string) (string, error) {
	server, from := s.platform.Getenv("VAGRANT_SERVER_URL"), "VAGRANT_SERVER_URL"
	if server == "" {
		server, from = configured, "config.vm.box_server_url"
	}
	if server == "" {
		return "", ErrServerNotSet.With("name", name)
	}
	u, err := url.Parse(server)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", ErrServerURL.With("url", scrub(server)).With("source", from)
	}
	return strings.TrimRight(server, "/"), nil
}

// readDocument returns the content of a local file that holds JSON, and false
// for any other file, which is then taken for a box.
func readDocument(path string) (data []byte, ok bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	if !isJSON(head[:n]) {
		return nil, false, nil
	}
	rest, err := io.ReadAll(io.LimitReader(f, maxMetadata))
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	data = slices.Concat(head[:n], rest)
	if len(data) > maxMetadata {
		return nil, false, ErrMetadataMalformed.With("error", "it is larger than 20 MiB")
	}
	return data, true, nil
}

var byteOrderMark = []byte{0xef, 0xbb, 0xbf}

func isJSON(data []byte) bool {
	trimmed := bytes.TrimLeft(bytes.TrimPrefix(data, byteOrderMark), " \t\r\n")
	return len(trimmed) > 0 && trimmed[0] == '{'
}

// adder is one run of Add.
type adder struct {
	store *Store
	req   AddRequest
	arch  archSelector
	lock  *state.Lock
}

// Add installs a box. Nothing is left behind in the store when it fails or is
// interrupted.
func (s *Store) Add(ctx context.Context, req AddRequest) (_ Box, err error) {
	a, sources, err := s.prepare(req)
	if err != nil {
		return Box{}, err
	}
	defer func() {
		if a.lock != nil {
			err = errors.Join(err, a.lock.Unlock())
		}
	}()
	if len(sources) > 1 {
		return a.addMirrors(ctx, sources)
	}
	switch src := sources[0]; src.kind {
	case sourceShort:
		return a.addShort(ctx, src.value)
	case sourceRemote:
		return a.addRemote(ctx, src.value)
	default:
		return a.addLocal(ctx, src.value)
	}
}

// prepare checks the whole request before anything is read or written.
func (s *Store) prepare(req AddRequest) (*adder, []source, error) {
	if len(req.Sources) == 0 || slices.Contains(req.Sources, "") {
		return nil, nil, ErrInvalidOptions.With("reason", "No box path, URL or name was given.")
	}
	arch, err := s.selectArch(req.Architecture)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range req.Providers {
		if err = validPlain("provider", p); err != nil {
			return nil, nil, err
		}
	}
	if _, err = parseConstraints(req.Version); err != nil {
		return nil, nil, err
	}
	if req.Name != "" {
		if _, err = encodeName(s.platform.OS, req.Name); err != nil {
			return nil, nil, err
		}
	}
	if req.Checksum, err = normaliseChecksum(req.Checksum); err != nil {
		return nil, nil, err
	}
	sources := make([]source, len(req.Sources))
	for i, raw := range req.Sources {
		if sources[i], err = s.classify(raw); err != nil {
			return nil, nil, err
		}
		// Among mirrors a catalog name is only a shorter URL.
		if sources[i].kind == sourceShort && len(req.Sources) > 1 {
			server, err := s.serverURL(req.ServerURL, sources[i].value)
			if err != nil {
				return nil, nil, err
			}
			sources[i] = source{sourceRemote, server + "/" + escapePath(sources[i].value)}
		}
	}
	if err := s.home.Check(); err != nil {
		return nil, nil, fmt.Errorf("add a box: %w", err)
	}
	return &adder{store: s, req: req, arch: arch}, sources, nil
}

func escapePath(name string) string {
	parts := strings.Split(name, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func (a *adder) report(format string, args ...any) {
	if a.req.Report != nil {
		a.req.Report(scrub(fmt.Sprintf(format, args...)))
	}
}

// lockName takes the lock of the box name, once.
func (a *adder) lockName(ctx context.Context, name string) error {
	if a.lock != nil {
		return nil
	}
	lock, err := a.store.lockName(ctx, name)
	a.lock = lock
	return err
}

func (a *adder) request(address string) download.Request {
	return download.Request{
		URL:             address,
		TLS:             a.req.TLS,
		Header:          http.Header{"Accept": {"application/json, */*;q=0.9"}},
		LocationTrusted: a.req.LocationTrusted,
	}
}

func (a *adder) needFetcher(address string) error {
	if a.store.fetcher == nil {
		return ErrUnsupportedSource.With("url", scrub(address)).With("reason", "no downloader is set up")
	}
	return nil
}

// get reads a catalog document from a server.
func (a *adder) get(ctx context.Context, address string) ([]byte, error) {
	if err := a.needFetcher(address); err != nil {
		return nil, err
	}
	body, _, _, err := a.store.fetcher.Get(ctx, a.request(address), maxMetadata)
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", scrub(address), scrubbedError{err})
	}
	return body, nil
}

func (a *adder) fetch(ctx context.Context, address, label string, sum download.Checksum) (download.Result, error) {
	if err := a.needFetcher(address); err != nil {
		return download.Result{}, err
	}
	req := a.request(address)
	req.Checksum, req.Restart, req.Label = sum, a.req.Clean, label
	a.report("Downloading: %s", address)
	res, err := a.store.fetcher.Fetch(ctx, req)
	if err != nil {
		return download.Result{}, fmt.Errorf("download the box: %w", scrubbedError{err})
	}
	return res, nil
}

// discard deletes a downloaded file. It is kept, to be used again, when the
// run was stopped or there was no room to unpack it.
func (a *adder) discard(ctx context.Context, res download.Result, failure error) {
	if failure != nil && (ctx.Err() != nil || errors.Is(failure, ErrDiskSpace)) {
		return
	}
	if err := a.store.fetcher.Remove(res); err != nil {
		a.report("The downloaded file %s could not be deleted: %v", res.Path, err)
	}
}

func (a *adder) addLocal(ctx context.Context, path string) (Box, error) {
	if !isFile(path) {
		return Box{}, ErrFileNotExist.With("path", path)
	}
	data, isCatalog, err := readDocument(path)
	if err != nil {
		return Box{}, err
	}
	if isCatalog {
		return a.addCatalog(ctx, data, fileURL(path), true)
	}
	in, err := a.direct(ctx)
	if err != nil {
		return Box{}, err
	}
	return a.installLocal(ctx, in, path, a.req.Checksum)
}

func (a *adder) installLocal(ctx context.Context, in install, path string, sum download.Checksum) (Box, error) {
	if sum != (download.Checksum{}) {
		if err := verifyChecksum(ctx, path, sum); err != nil {
			return Box{}, err
		}
	}
	in.archive = path
	return a.store.install(ctx, in)
}

// direct checks what adding a box file needs, takes the lock and describes the
// installation.
func (a *adder) direct(ctx context.Context) (install, error) {
	if a.req.Name == "" {
		return install{}, ErrAddNameRequired
	}
	if a.req.Version != "" {
		return install{}, ErrAddDirectVersion
	}
	in := install{
		name: a.req.Name, version: directVersion, providers: a.req.Providers,
		arch: a.arch.name, fromBox: a.arch.auto, request: a.arch,
		force: a.req.Force, confirm: a.req.Confirm,
	}
	if err := a.lockName(ctx, in.name); err != nil {
		return install{}, err
	}
	// The provider of the box is not known yet: check the ones asked for.
	if len(in.providers) > 0 {
		if err := a.store.refuseExisting(in, in.providers); err != nil {
			return install{}, err
		}
	}
	return in, nil
}

func (a *adder) addRemote(ctx context.Context, address string) (Box, error) {
	// Only a catalog can be added without a name or with a version.
	if a.req.Name == "" || a.req.Version != "" {
		data, err := a.get(ctx, address)
		if err != nil {
			missing := ""
			if a.req.Name == "" {
				missing = " (a box file needs --name)"
			}
			return Box{}, ErrMetadataDownload.With("message", scrub(err.Error())+missing).Wrap(ctx.Err())
		}
		switch {
		case isJSON(data):
			return a.addCatalog(ctx, data, address, false)
		case a.req.Version != "":
			return Box{}, ErrAddDirectVersion
		default:
			return Box{}, ErrAddNameRequired
		}
	}
	// A URL may hold either: fetch it and look.
	in, err := a.direct(ctx)
	if err != nil {
		return Box{}, err
	}
	res, err := a.fetch(ctx, address, in.name, a.req.Checksum)
	if err != nil {
		return Box{}, err
	}
	data, isCatalog, err := readDocument(res.Path)
	if err != nil {
		a.discard(ctx, res, err)
		return Box{}, err
	}
	if isCatalog {
		a.discard(ctx, res, nil)
		return a.addCatalog(ctx, data, address, false)
	}
	return a.installDownload(ctx, in, res)
}

func (a *adder) installDownload(ctx context.Context, in install, res download.Result) (Box, error) {
	in.archive = res.Path
	added, err := a.store.install(ctx, in)
	a.discard(ctx, res, err)
	return added, err
}

// addMirrors adds a box file from the first of several places that works.
func (a *adder) addMirrors(ctx context.Context, sources []source) (Box, error) {
	in, err := a.direct(ctx)
	if err != nil {
		return Box{}, err
	}
	urls := scrub(strings.Join(a.req.Sources, ", "))
	var last error
	for _, src := range sources {
		path, res, failed := a.obtain(ctx, src, in.name)
		if failed != nil {
			if ctx.Err() != nil {
				return Box{}, failed
			}
			a.report("Error downloading: %v", failed)
			last = failed
			continue
		}
		_, isCatalog, err := readDocument(path)
		if err == nil && isCatalog {
			err = ErrAddMetadataMultiURL.With("urls", urls)
		}
		switch {
		case src.kind != sourceRemote && err == nil:
			return a.installLocal(ctx, in, path, a.req.Checksum)
		case src.kind != sourceRemote:
			return Box{}, err
		case err == nil:
			return a.installDownload(ctx, in, res)
		default:
			a.discard(ctx, res, err)
			return Box{}, err
		}
	}
	return Box{}, last
}

// obtain makes one mirror a local file.
func (a *adder) obtain(ctx context.Context, src source, name string) (string, download.Result, error) {
	if src.kind == sourceRemote {
		res, err := a.fetch(ctx, src.value, name, a.req.Checksum)
		return res.Path, res, err
	}
	if !isFile(src.value) {
		return "", download.Result{}, ErrFileNotExist.With("path", src.value)
	}
	return src.value, download.Result{}, nil
}

// addShort asks the catalog server for a box by its name.
func (a *adder) addShort(ctx context.Context, name string) (Box, error) {
	server, err := a.store.serverURL(a.req.ServerURL, name)
	if err != nil {
		return Box{}, err
	}
	var (
		address string
		last    error
	)
	for _, prefix := range []string{"/api/v2/vagrant/", "/"} {
		address = server + prefix + escapePath(name)
		data, err := a.get(ctx, address)
		switch {
		case ctx.Err() != nil:
			return Box{}, fmt.Errorf("look up box %s: %w", name, ctx.Err())
		case err != nil:
			last = err
		case !isJSON(data):
			last = errors.New("the answer is not box metadata")
		default:
			a.report("URL: %s", address)
			return a.addCatalog(ctx, data, address, false)
		}
	}
	return Box{}, ErrAddShortNotFound.With("name", name).With("url", scrub(address)).
		With("error", scrub(fmt.Sprint(last)))
}

// addCatalog chooses a file from a catalog document and installs it. address
// is where the document came from, and local says it was a file.
func (a *adder) addCatalog(ctx context.Context, data []byte, address string, local bool) (Box, error) {
	if a.req.Checksum != (download.Checksum{}) {
		return Box{}, ErrInvalidOptions.With("reason",
			"A checksum applies to a box file. The catalog gives the checksums of its boxes.")
	}
	catalog, err := ParseCatalog(bytes.TrimPrefix(data, byteOrderMark))
	if err != nil {
		return Box{}, err
	}
	if catalog.Name == "" {
		return Box{}, ErrMetadataMalformed.With("error", "it names no box")
	}
	if a.req.Name != "" && catalog.Name != a.req.Name {
		return Box{}, ErrAddNameMismatch.With("requested_name", a.req.Name).With("actual_name", catalog.Name)
	}
	if _, err = encodeName(a.store.platform.OS, catalog.Name); err != nil {
		return Box{}, err
	}
	a.report("Loading metadata for box '%s'", catalog.Name)
	ver, provider, err := a.choose(ctx, catalog, scrub(address))
	if err != nil {
		return Box{}, err
	}
	if err := validPlain("provider", provider.Name); err != nil {
		return Box{}, err
	}
	arch := provider.Architecture
	if arch == unknownArch && provider.isDefault() {
		arch = ""
	}
	in := install{
		name: catalog.Name, version: ver, providers: []string{provider.Name}, arch: arch,
		request: a.arch, metadataURL: address, force: a.req.Force, confirm: a.req.Confirm,
	}
	if err := a.lockName(ctx, in.name); err != nil {
		return Box{}, err
	}
	if err := a.store.refuseExisting(in, in.providers); err != nil {
		return Box{}, err
	}
	shownArch := ""
	if arch != "" {
		shownArch = " (" + arch + ")"
	}
	a.report("Adding box '%s' (v%s) for provider: %s%s", in.name, ver, provider.Name, shownArch)
	return a.installProvider(ctx, in, provider, local)
}

// installProvider gets the file a catalog names and installs it.
func (a *adder) installProvider(ctx context.Context, in install, p CatalogProvider, localCatalog bool) (Box, error) {
	if p.URL == "" {
		return Box{}, ErrMetadataMalformed.With("error", "a provider has no URL")
	}
	var sum download.Checksum
	if p.Checksum != "" {
		var err error
		if sum, err = normaliseChecksum(download.Checksum{Type: p.ChecksumType, Value: p.Checksum}); err != nil {
			return Box{}, err
		}
	}
	src, err := a.store.classifyURL(p.URL)
	if err != nil {
		return Box{}, err
	}
	if src.kind == sourceLocal {
		// A server must not choose which files of this computer are read.
		if !localCatalog {
			return Box{}, ErrUnsupportedSource.With("url", scrub(p.URL)).
				With("reason", "a catalog from a server may only name http and https files")
		}
		if !isFile(src.value) {
			return Box{}, ErrFileNotExist.With("path", src.value)
		}
		return a.installLocal(ctx, in, src.value, sum)
	}
	if p.Size > 0 {
		// The file and its unpacked copy, which is rarely smaller.
		need := 2 * uint64(p.Size)
		if err = a.store.checkSpace(ctx, "download the box", need, in.confirm); err != nil {
			return Box{}, err
		}
	}
	res, err := a.fetch(ctx, src.value, in.name, sum)
	if err != nil {
		return Box{}, err
	}
	return a.installDownload(ctx, in, res)
}

// choose picks the version and the provider of a catalog.
func (a *adder) choose(ctx context.Context, c *Catalog, address string) (string, CatalogProvider, error) {
	var none CatalogProvider
	req, err := parseConstraints(a.req.Version)
	if err != nil {
		return "", none, err
	}
	v, ok := c.best(req, a.req.Providers, a.arch)
	if !ok {
		return "", none, a.noMatch(c, address)
	}
	names := a.req.Providers
	if len(names) == 0 {
		names = v.providerNames(a.arch)
		if len(names) > 1 {
			name, err := a.ask(ctx, c.Name, names)
			if err != nil {
				return "", none, err
			}
			names = []string{name}
		}
	}
	for _, name := range names {
		if p, ok := v.provider(name, a.arch); ok {
			return v.Version, p, nil
		}
	}
	return "", none, a.noMatch(c, address)
}

func (a *adder) ask(ctx context.Context, name string, providers []string) (string, error) {
	required := ErrProviderRequired.With("name", name).With("providers", strings.Join(providers, ", "))
	if a.req.Choose == nil {
		return "", required
	}
	chosen, err := a.req.Choose(ctx, providers)
	if err != nil {
		return "", fmt.Errorf("choose a provider: %w", err)
	}
	if !slices.Contains(providers, chosen) {
		return "", required
	}
	return chosen, nil
}

// noMatch says why a catalog has nothing for the request.
func (a *adder) noMatch(c *Catalog, address string) error {
	providers := a.req.Providers
	requested := strings.Join(providers, ", ")
	arch := a.arch.name
	if arch == "" {
		arch = ArchNone
	}
	constraints := a.req.Version
	if constraints == "" {
		constraints = ">= 0"
	}
	if len(providers) == 0 {
		return ErrAddNoMatchingVersion.With("name", c.Name).With("url", address).
			With("constraints", constraints).With("versions", c.versionsWith(nil, a.arch))
	}
	if _, ok := c.best(anyVersion, providers, archSelector{name: a.store.HostArchitecture(), auto: true}); !ok {
		return ErrAddNoMatchingProvider.With("name", c.Name).With("url", address).With("requested", requested)
	}
	available := c.versionsWith(providers, a.arch)
	if available != "" {
		return ErrAddNoMatchingProviderVersion.With("name", c.Name).With("url", address).
			With("constraints", constraints).With("provider", requested).With("architecture", arch).
			With("versions", available)
	}
	var supported []string
	for _, v := range c.Versions {
		supported = append(supported, v.providerNames(a.arch)...)
	}
	slices.Sort(supported)
	supported = slices.Compact(supported)
	if len(supported) == 0 {
		return ErrAddNoArchitectureSupport.With("name", c.Name).With("url", address).With("architecture", arch)
	}
	return ErrAddNoMatchingArchitecture.With("name", c.Name).With("url", address).With("architecture", arch).
		With("provider", requested).With("supported_providers", strings.Join(supported, ", "))
}
