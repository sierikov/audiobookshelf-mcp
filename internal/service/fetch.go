package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/net/idna"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
)

// ImageFetcher downloads an image from a web URL.
//
// A failure is [ErrNotWebURL], one of this package's own errors for a
// response that is not a usable image, or the error of the request itself,
// which names the URL and may carry text the server chose. So callers show a
// phrase of their own for it (see [problemOf]), never the error.
type ImageFetcher interface {
	Fetch(ctx context.Context, imageURL string) (abs.Image, error)
}

const (
	// fetchTimeout bounds one download, redirects and body included.
	fetchTimeout = 15 * time.Second
	// maxRedirects is the most redirects a download follows.
	maxRedirects = 3
	// lookupTimeout bounds the lookup of a name before it goes to a proxy,
	// which only the proxy may be able to resolve.
	lookupTimeout = 2 * time.Second
)

// imageTypes are the media types a download may have, and the ones
// Audiobookshelf's own covers come in.
var imageTypes = []string{"image/jpeg", "image/png", "image/webp", "image/gif"}

var (
	errLocalNetwork     = errors.New("points into a local network")
	errNotImage         = errors.New("not an image")
	errImageTooLarge    = fmt.Errorf("image is over %d MiB", abs.MaxImageBytes>>20)
	errTooManyRedirects = fmt.Errorf("more than %d redirects", maxRedirects)
)

// statusError is a response with a status other than 200. It keeps the
// status and nothing the server said.
type statusError struct{ Code int }

func (e *statusError) Error() string { return fmt.Sprintf("HTTP %d", e.Code) }

// webImageFetcher downloads images with a client of its own: it carries no
// Audiobookshelf token, no cookies and no credentials of any kind.
type webImageFetcher struct {
	client *http.Client
}

// NewImageFetcher creates an [ImageFetcher] for the web. A download takes at
// most 15 seconds and follows at most 3 redirects, each to an http or https
// URL. It never connects into the user's own network (see [isOwnNetwork]),
// only to the proxy the environment names, if any. The response must be a
// JPEG, PNG, WebP or GIF of at most [abs.MaxImageBytes]: its Content-Type must
// say so, and so must its first bytes. Nothing is written to disk.
func NewImageFetcher() ImageFetcher {
	return newImageFetcher(fetchTimeout, newWebTransport(isOwnNetwork, http.ProxyFromEnvironment, lookupHost))
}

func newImageFetcher(timeout time.Duration, transport http.RoundTripper) *webImageFetcher {
	return &webImageFetcher{client: &http.Client{Timeout: timeout, CheckRedirect: checkRedirect, Transport: transport}}
}

// newWebTransport is a transport like [http.DefaultTransport] that never
// connects to an address refused reports, so a cover's link, or a redirect,
// can't reach into the user's own network. proxy picks the proxy for a
// request, as [http.ProxyFromEnvironment] does, and lookup resolves a name,
// as [lookupHost] does.
//
// The check is made on each connection, after the name is resolved, so a name
// that points at a refused address is caught too, even one that changes
// between lookups. A proxy is the user's own choice, so it may be anywhere,
// and a corporate one is usually on a private address: connections to it are
// not checked. What is sent through a proxy is checked as well as this
// machine can: the host is read as net/http and the proxy read it (see
// [canonicalHost]), and a name is looked up here and refused if it points at
// a refused address. A name that doesn't resolve here in [lookupTimeout] is
// sent on, as it may resolve at the proxy, and nothing is looked up for a
// SOCKS proxy, to which net/http sends names for it to look up. The proxy may
// still get another answer than this machine did.
func newWebTransport(
	refused func(netip.Addr) bool,
	proxy func(*http.Request) (*url.URL, error),
	lookup func(ctx context.Context, host string) ([]netip.Addr, error),
) *http.Transport {
	g := &webGuard{refused: refused, proxy: proxy, lookup: lookup}
	g.plain = &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	checked := *g.plain
	checked.Control = g.control
	g.checked = &checked
	g.addKnownProxies()

	t, _ := http.DefaultTransport.(*http.Transport)
	t = t.Clone()
	t.Proxy = g.proxyFor
	t.DialContext = g.dial
	return t
}

// webGuard is what [newWebTransport] adds to a transport.
type webGuard struct {
	refused func(netip.Addr) bool
	proxy   func(*http.Request) (*url.URL, error)
	lookup  func(ctx context.Context, host string) ([]netip.Addr, error)
	// plain dials a proxy; checked dials everything else.
	plain, checked *net.Dialer
	// proxies holds the address of every proxy, as net/http dials it.
	proxies sync.Map
}

// control refuses a connection to an address the guard refuses.
func (g *webGuard) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || g.refused(ap.Addr()) {
		return errLocalNetwork
	}
	return nil
}

func (g *webGuard) addProxy(p *url.URL) { g.proxies.Store(hostPort(p.Hostname(), p), struct{}{}) }

// addKnownProxies adds the proxies for http and https links from the start,
// so that a link to one is refused even while the first request through it
// is still being set up: search_covers fetches its candidates at once.
func (g *webGuard) addKnownProxies() {
	for _, sample := range []string{"http://example.com/", "https://example.com/"} {
		r, err := http.NewRequestWithContext(context.Background(), http.MethodGet, sample, http.NoBody)
		if err != nil {
			continue
		}
		if p, err := g.proxy(r); err == nil && p != nil {
			g.addProxy(p)
		}
	}
}

// isProxy reports whether address, a host as [canonicalHost] gives it and a
// port, is a proxy's.
func (g *webGuard) isProxy(address string) bool {
	found := false
	g.proxies.Range(func(k, _ any) bool {
		known, _ := k.(string)
		if host, port, err := net.SplitHostPort(known); err == nil {
			if h, ok := canonicalHost(host); ok {
				found = net.JoinHostPort(h, port) == address
			}
		}
		return !found
	})
	return found
}

// proxyFor is the transport's Proxy: the guard's proxy for req, once req's
// host has been checked.
func (g *webGuard) proxyFor(req *http.Request) (*url.URL, error) {
	host, ok := canonicalHost(req.URL.Hostname())
	// A link to a proxy's own address would be a connection that isn't
	// checked, as one to the proxy.
	if !ok || isLocalHost(host, g.refused) || g.isProxy(hostPort(host, req.URL)) {
		return nil, errLocalNetwork
	}
	p, err := g.proxy(req)
	if err != nil || p == nil {
		return p, err
	}
	if !strings.HasPrefix(p.Scheme, "socks5") && resolvesTo(req.Context(), g.lookup, host, g.refused) {
		return nil, errLocalNetwork
	}
	g.addProxy(p)
	return p, nil
}

// dial is the transport's DialContext: a proxy is dialled as it is, and any
// other address is checked.
func (g *webGuard) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if _, ok := g.proxies.Load(address); ok {
		return g.plain.DialContext(ctx, network, address)
	}
	return g.checked.DialContext(ctx, network, address)
}

// resolvesTo reports whether host resolves, within [lookupTimeout], to an
// address refused reports. A failed lookup is false.
func resolvesTo(ctx context.Context, lookup func(context.Context, string) ([]netip.Addr, error), host string, refused func(netip.Addr) bool) bool {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	addrs, err := lookup(ctx, host)
	return err == nil && slices.ContainsFunc(addrs, refused)
}

// lookupHost resolves host to its IPv4 and IPv6 addresses.
func lookupHost(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// canonicalHost is host, a URL's host name without its port, as net/http
// connects to it and a proxy reads it: lower case and without a trailing dot.
// net/http writes a name that isn't ASCII in two ways: it connects to the
// IDNA lookup form, which maps full-width letters and digits and the
// ideographic full stop to plain ones, and it sends an http proxy the plain
// Punycode form, which maps nothing. A name whose two forms differ, beyond
// case, could be checked as one host and reach another, so ok is false for
// it, as for a name that can't be written in ASCII at all. No cover's address
// is such a name.
func canonicalHost(host string) (canonical string, ok bool) {
	if strings.ContainsFunc(host, func(r rune) bool { return r > unicode.MaxASCII }) {
		dialled, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return "", false
		}
		sent, err := idna.Punycode.ToASCII(host)
		if err != nil || !strings.EqualFold(dialled, sent) {
			return "", false
		}
		host = dialled
	}
	return strings.ToLower(strings.TrimRight(host, ".")), true
}

// isLocalHost reports whether host, as [canonicalHost] gives it, is an address
// refused reports, a name for this machine (localhost), or an IPv4 address in
// another form, such as 127.1, 2130706433, 0x7f000001 or 0177.0.0.1, which
// some resolvers and proxies accept. Such a request is refused before anything
// is looked up or sent, even when a proxy would carry it.
func isLocalHost(host string, refused func(netip.Addr) bool) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return refused(addr)
	}
	if slices.Contains(localhostNames, host) || strings.HasSuffix(host, ".localhost") {
		return true
	}
	// No top-level domain is a number, so a name whose last label is one is
	// an address written another way.
	return isNumber(host[strings.LastIndex(host, ".")+1:])
}

// localhostNames are the names that hosts files give this machine.
var localhostNames = []string{"localhost", "localhost.localdomain", "ip6-localhost", "ip6-loopback"}

// isNumber reports whether s is a number as inet_aton reads one: decimal
// digits, or 0x and hexadecimal digits.
func isNumber(s string) bool {
	if hex, ok := strings.CutPrefix(s, "0x"); ok {
		return !strings.ContainsFunc(hex, func(r rune) bool { return !unicode.Is(unicode.ASCII_Hex_Digit, r) })
	}
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
}

// proxyPorts are the ports a URL without one is reached on, as net/http has
// them.
var proxyPorts = map[string]string{"http": "80", "https": "443", "socks5": "1080", "socks5h": "1080"}

// hostPort is the address net/http connects to for host at u: host and u's
// port, or the port of u's scheme. For a proxy, host is its URL's host name as
// it is; net/http maps one that isn't ASCII, which then isn't exempted from
// the check and so works only if it isn't on a refused address.
func hostPort(host string, u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = proxyPorts[u.Scheme]
	}
	return net.JoinHostPort(host, port)
}

// localNetworks are the ranges, beyond what [netip.Addr]'s methods name, that
// belong to a local network: "this network" (0.0.0.0/8) and the shared
// address space of carrier NAT and of VPNs such as Tailscale (100.64.0.0/10).
// An IPv4 address in the NAT64 prefix (64:ff9b::/96) is checked as itself.
var nat64 = netip.MustParsePrefix("64:ff9b::/96")

var localNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
}

// isOwnNetwork reports whether a is in the user's own network: an address
// [isLocalNetwork] reports, or one [onNetworks] finds for this machine's
// interface addresses, such as its own global IPv6 address or a neighbour's
// in the same /64.
func isOwnNetwork(a netip.Addr) bool {
	if isLocalNetwork(a) {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	return err == nil && onNetworks(a, addrs)
}

// onNetworks reports whether a is in one of [attachedNetworks] of addrs.
func onNetworks(a netip.Addr, addrs []net.Addr) bool {
	a = a.Unmap().WithZone("")
	return slices.ContainsFunc(attachedNetworks(addrs), func(p netip.Prefix) bool { return p.Contains(a) })
}

// attachedNetworks are what the interface addresses addrs make local: each
// address itself, and for IPv6 the network it is on, when that is between
// /48 and /128. An IPv4 network is left out: one at home or in an office is
// private, which [isLocalNetwork] covers, and a public one is usually a
// cloud provider's or a VPN's, where the neighbours are other people's
// machines, or a tunnel that answers for every address on the internet, as
// fake-IP proxies such as Clash do.
func attachedNetworks(addrs []net.Addr) []netip.Prefix {
	var out []netip.Prefix
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(n.IP)
		if !ok {
			continue
		}
		ones, bits := n.Mask.Size()
		if ip.Is4In6() {
			ip = ip.Unmap()
			if bits == 128 {
				ones -= 96
			}
		}
		ip = ip.WithZone("")
		out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
		if ip.Is6() && ones >= 48 && ones < 128 {
			if p, err := ip.Prefix(ones); err == nil {
				out = append(out, p)
			}
		}
	}
	return out
}

// isLocalNetwork reports whether a is an address no cover on the web has:
// loopback, private, link-local (including cloud metadata at 169.254.169.254),
// unspecified, multicast, or one of [localNetworks]. An IPv4 address written
// as IPv6 (::ffff:127.0.0.1) counts as the IPv4 address.
func isLocalNetwork(a netip.Addr) bool {
	a = a.Unmap()
	if nat64.Contains(a) {
		v4 := a.As16()
		a = netip.AddrFrom4([4]byte(v4[12:]))
	}
	if a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() || a.IsUnspecified() {
		return true
	}
	return slices.ContainsFunc(localNetworks, func(p netip.Prefix) bool { return p.Contains(a) })
}

// checkRedirect stops a download at too many redirects and at one to
// anything but a web URL, one with a user name or password included.
func checkRedirect(req *http.Request, via []*http.Request) error {
	switch {
	case len(via) > maxRedirects:
		return errTooManyRedirects
	case !isWebTarget(req.URL):
		return ErrNotWebURL
	}
	return nil
}

// Fetch implements [ImageFetcher]. The image's type is what its bytes are,
// which a server's Content-Type may only claim.
func (f *webImageFetcher) Fetch(ctx context.Context, imageURL string) (abs.Image, error) {
	if !isWebURL(imageURL) {
		return abs.Image{}, ErrNotWebURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, http.NoBody)
	if err != nil {
		return abs.Image{}, err
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return abs.Image{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return abs.Image{}, &statusError{Code: resp.StatusCode}
	}
	return readImage(resp)
}

// readImage reads the body of a response that must be an image.
func readImage(resp *http.Response) (abs.Image, error) {
	declared, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || !slices.Contains(imageTypes, declared) {
		return abs.Image{}, errNotImage
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, abs.MaxImageBytes+1))
	if err != nil {
		return abs.Image{}, err
	}
	if len(data) > abs.MaxImageBytes {
		return abs.Image{}, errImageTooLarge
	}
	sniffed := http.DetectContentType(data)
	if !slices.Contains(imageTypes, sniffed) {
		return abs.Image{}, errNotImage
	}
	return abs.Image{Data: data, MIMEType: sniffed}, nil
}

// isWebTarget reports whether u is an http or https URL with a host and
// without a user name or password: Go sends those as an Authorization header,
// and a provider can use them to dress one host up as another
// (https://trusted.example@evil.example/).
func isWebTarget(u *url.URL) bool {
	return (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

// maxWebURLBytes is the longest a web URL may be, in bytes: the length the
// common browsers and servers accept, and more than any cover's address needs.
const maxWebURLBytes = 2048

// isWebURL reports whether s is a URL [isWebTarget] accepts, is at most
// [maxWebURLBytes] long and has no whitespace, control or invisible character,
// which no real URL needs and text meant for a reader could hide in.
func isWebURL(s string) bool {
	if len(s) > maxWebURLBytes {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || !isWebTarget(u) {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || isUnseen(r) })
}

// isUnseen reports whether r is a control character or an invisible one: what
// [isHidden] names, and the line and paragraph separators, which [checkPlain]
// refuses too.
func isUnseen(r rune) bool {
	return unicode.IsControl(r) || isHidden(r) || r == '\u2028' || r == '\u2029'
}
