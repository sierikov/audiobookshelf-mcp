package service

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
)

// Bodies that start the way real images do, which is all the fetcher looks at.
var (
	jpegBytes = []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00 not a whole picture")
	pngBytes  = []byte("\x89PNG\r\n\x1a\n not a whole picture")
	webpBytes = []byte("RIFF\x24\x00\x00\x00WEBPVP8 not a whole picture")
	gifBytes  = []byte("GIF89a not a whole picture")
)

// loopbackFetcher is the fetcher without its local-network guard, for tests
// against a server on this machine.
func loopbackFetcher() *webImageFetcher {
	return newImageFetcher(fetchTimeout, http.DefaultTransport)
}

func serve(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

// respond answers every request with body under contentType. An empty
// contentType sends no Content-Type header at all.
func respond(contentType string, body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if contentType == "" {
			w.Header()["Content-Type"] = nil // stops the server from guessing one
		} else {
			w.Header().Set("Content-Type", contentType)
		}
		_, _ = w.Write(body)
	}
}

// redirectsThenImage sends a client through hops redirects (/hop/0 to
// /hop/1 and so on) and then serves a JPEG.
func redirectsThenImage(hops int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/hop/"))
		if err != nil || n >= hops {
			respond("image/jpeg", jpegBytes)(w, r)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/hop/%d", n+1), http.StatusFound)
	}
}

func TestImageFetcher_ReturnsTheImageWithItsType(t *testing.T) {
	atLimit := append(bytes.Clone(jpegBytes), make([]byte, abs.MaxImageBytes-len(jpegBytes))...)
	tests := []struct {
		name        string
		contentType string
		body        []byte
		want        abs.Image
	}{
		{"jpeg", "image/jpeg", jpegBytes, abs.Image{Data: jpegBytes, MIMEType: "image/jpeg"}},
		{"png", "image/png", pngBytes, abs.Image{Data: pngBytes, MIMEType: "image/png"}},
		{"webp", "image/webp", webpBytes, abs.Image{Data: webpBytes, MIMEType: "image/webp"}},
		{"gif", "image/gif", gifBytes, abs.Image{Data: gifBytes, MIMEType: "image/gif"}},
		{"webp declared as jpeg, as FantLab does", "image/jpeg", webpBytes, abs.Image{Data: webpBytes, MIMEType: "image/webp"}},
		{"type with parameters, in capitals", "IMAGE/PNG; charset=binary", pngBytes, abs.Image{Data: pngBytes, MIMEType: "image/png"}},
		{"exactly the size limit", "image/jpeg", atLimit, abs.Image{Data: atLimit, MIMEType: "image/jpeg"}},
		{"declared as one type, is another", "image/jpeg", pngBytes, abs.Image{Data: pngBytes, MIMEType: "image/png"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := serve(t, respond(tt.contentType, tt.body))

			got, err := loopbackFetcher().Fetch(t.Context(), srv.URL+"/cover")

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestImageFetcher_Refusals checks every way a candidate can misbehave, as
// the Problem text the covers service shows for it.
func TestImageFetcher_Refusals(t *testing.T) {
	tooBig := append(bytes.Clone(jpegBytes), make([]byte, 3<<20)...)
	oneOver := append(bytes.Clone(jpegBytes), make([]byte, abs.MaxImageBytes-len(jpegBytes)+1)...)
	tests := []struct {
		name        string
		handler     http.Handler
		wantProblem string
	}{
		{"html page", respond("text/html; charset=utf-8", []byte("<html>no cover here</html>")), "not an image"},
		{"svg", respond("image/svg+xml", []byte("<svg xmlns='http://www.w3.org/2000/svg'/>")), "not an image"},
		{"no content type", respond("", pngBytes), "not an image"},
		{"image type without an image", respond("image/jpeg", []byte("<html>no cover here</html>")), "not an image"},
		{"empty image", respond("image/jpeg", nil), "not an image"},
		{"3 MiB", respond("image/jpeg", tooBig), "over 2 MiB"},
		{"one byte over the limit", respond("image/jpeg", oneOver), "over 2 MiB"},
		{"not found", http.NotFoundHandler(), "HTTP 404"},
		{"server error", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}), "HTTP 500"},
		{"redirect to ftp", http.RedirectHandler("ftp://example.com/cover.jpg", http.StatusFound), "not an http or https URL"},
		{"redirect to file", http.RedirectHandler("file:///etc/passwd", http.StatusFound), "not an http or https URL"},
		{"redirect to a user name and password", http.RedirectHandler("http://user:pass@example.com/cover.jpg", http.StatusFound), "not an http or https URL"},
		{"endless redirects", http.RedirectHandler("/again", http.StatusFound), "too many redirects"},
		{"four redirects", redirectsThenImage(4), "too many redirects"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := serve(t, tt.handler)

			got, err := loopbackFetcher().Fetch(t.Context(), srv.URL+"/hop/0")

			require.Error(t, err)
			assert.Equal(t, tt.wantProblem, problemOf(err))
			assert.Equal(t, abs.Image{}, got)
		})
	}
}

func TestImageFetcher_FollowsThreeRedirects(t *testing.T) {
	srv := serve(t, redirectsThenImage(3))

	got, err := loopbackFetcher().Fetch(t.Context(), srv.URL+"/hop/0")

	require.NoError(t, err)
	assert.Equal(t, abs.Image{Data: jpegBytes, MIMEType: "image/jpeg"}, got)
}

func TestImageFetcher_SlowServerTimesOut(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}))

	_, err := newImageFetcher(50*time.Millisecond, http.DefaultTransport).Fetch(t.Context(), srv.URL+"/cover")

	require.Error(t, err)
	assert.Equal(t, "timed out", problemOf(err))
}

func TestImageFetcher_ServerStallingMidBodyTimesOut(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(jpegBytes)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}))

	_, err := newImageFetcher(100*time.Millisecond, http.DefaultTransport).Fetch(t.Context(), srv.URL+"/cover")

	require.Error(t, err)
	assert.Equal(t, "timed out", problemOf(err))
}

func TestImageFetcher_SendsNoCredentials(t *testing.T) {
	var mu sync.Mutex
	var seen []http.Header
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		mu.Unlock()
		redirectsThenImage(1)(w, r)
	}))

	_, err := loopbackFetcher().Fetch(t.Context(), srv.URL+"/hop/0")

	require.NoError(t, err)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seen, 2, "the redirect is followed")
	for _, h := range seen {
		assert.Empty(t, h.Values("Authorization"))
		assert.Empty(t, h.Values("Cookie"))
	}
}

func TestImageFetcher_RefusesANonWebURLWithoutAnyRequest(t *testing.T) {
	for _, u := range []string{
		"ftp://example.com/c.jpg", "file:///etc/passwd", "", "http:///c.jpg", "//example.com/c.jpg", "javascript:alert(1)",
		"http://user:pass@example.com/c.jpg", "https://trusted.example@evil.example/c.jpg", "https://example.com/c\u2028.jpg",
	} {
		t.Run(u, func(t *testing.T) {
			_, err := NewImageFetcher().Fetch(t.Context(), u)

			require.ErrorIs(t, err, ErrNotWebURL)
		})
	}
}

// TestImageFetcher_NeverSendsUserInfo checks that a user name and password in
// a URL, which Go would turn into an Authorization header, never leave: not in
// the URL asked for, and not in a redirect.
func TestImageFetcher_NeverSendsUserInfo(t *testing.T) {
	var mu sync.Mutex
	var paths, authorizations []string
	var srv *httptest.Server
	srv = serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		authorizations = append(authorizations, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.URL.Path == "/start" {
			http.Redirect(w, r, strings.Replace(srv.URL, "http://", "http://user:pass@", 1)+"/cover", http.StatusFound)
			return
		}
		respond("image/jpeg", jpegBytes)(w, r)
	}))
	withUserInfo := strings.Replace(srv.URL, "http://", "http://user:pass@", 1)

	tests := []struct {
		name, url string
		wantPaths []string
	}{
		{"in the URL", withUserInfo + "/cover", nil},
		{"in a redirect", srv.URL + "/start", []string{"/start"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mu.Lock()
			paths, authorizations = nil, nil
			mu.Unlock()

			_, err := loopbackFetcher().Fetch(t.Context(), tt.url)

			require.Error(t, err)
			assert.Equal(t, "not an http or https URL", problemOf(err))
			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, tt.wantPaths, paths, "no request goes to the URL with the password")
			for _, a := range authorizations {
				assert.Empty(t, a)
			}
		})
	}
}

// hitCounter serves a JPEG and counts the requests that reach it.
func hitCounter(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		respond("image/jpeg", jpegBytes)(w, r)
	}))
	return srv, &hits
}

func TestImageFetcher_RefusesTheLocalNetwork(t *testing.T) {
	srv, hits := hitCounter(t)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	for _, u := range []string{
		srv.URL + "/cover.jpg",
		"http://localhost:" + port + "/cover.jpg",
		"http://LOCALHOST.:" + port + "/cover.jpg",
		"http://covers.localhost:" + port + "/cover.jpg",
		"http://[::1]:" + port + "/cover.jpg",
		"http://[::ffff:127.0.0.1]:" + port + "/cover.jpg",
		"http://0.0.0.0:" + port + "/cover.jpg",
		"http://10.0.0.1/cover.jpg",
		"http://172.16.0.1/cover.jpg",
		"http://192.168.0.1/cover.jpg",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.100/cover.jpg",
		"http://[fd00::1]/cover.jpg",
		"http://[fe80::1]/cover.jpg",
		"http://224.0.0.1/cover.jpg",
		// IPv4 addresses in the other forms resolvers and proxies accept.
		"http://127.1:" + port + "/cover.jpg",
		"http://2130706433:" + port + "/cover.jpg",
		"http://0x7f000001:" + port + "/cover.jpg",
		"http://0177.0.0.1:" + port + "/cover.jpg",
		"http://012.0.0.1/cover.jpg",
		"http://127.0.0.1.:" + port + "/cover.jpg",
		"http://10.0.0.1./cover.jpg",
		// Full-width letters and ideographic full stops, which net/http maps.
		"http://\uff4c\uff4f\uff43\uff41\uff4c\uff48\uff4f\uff53\uff54:" + port + "/cover.jpg",
		"http://127\u30020\u30020\u30021:" + port + "/cover.jpg",
	} {
		t.Run(u, func(t *testing.T) {
			got, err := NewImageFetcher().Fetch(t.Context(), u)

			require.ErrorIs(t, err, errLocalNetwork)
			assert.Equal(t, "points into a local network", problemOf(err))
			assert.Equal(t, abs.Image{}, got)
		})
	}
	assert.Zero(t, hits.Load(), "no request reached the server")
}

// A name that resolves to a local address is refused when connecting, after
// the lookup, which no check of the name alone can catch.
func TestWebTransport_ChecksTheAddressANameResolvesTo(t *testing.T) {
	srv, hits := hitCounter(t)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	transport := newWebTransport(isLocalNetwork, noProxy, lookupHost)

	conn, err := transport.DialContext(t.Context(), "tcp", "localhost:"+port)

	require.ErrorIs(t, err, errLocalNetwork)
	assert.Nil(t, conn)
	assert.Zero(t, hits.Load())
}

// allowOnly127 refuses the local network except 127.0.0.1, so a test server
// there can send a client on to other addresses.
func allowOnly127(a netip.Addr) bool {
	return a.Unmap() != netip.MustParseAddr("127.0.0.1") && isLocalNetwork(a)
}

func noProxy(*http.Request) (*url.URL, error) { return nil, nil }

func TestImageFetcher_RefusesARedirectIntoTheLocalNetwork(t *testing.T) {
	for _, to := range []string{"http://10.0.0.1/cover.jpg", "http://192.168.1.1/cover.jpg", "http://localhost/cover.jpg", "http://[::1]/cover.jpg"} {
		t.Run(to, func(t *testing.T) {
			srv := serve(t, http.RedirectHandler(to, http.StatusFound))
			fetcher := newImageFetcher(fetchTimeout, newWebTransport(allowOnly127, noProxy, lookupHost))

			_, err := fetcher.Fetch(t.Context(), srv.URL+"/cover.jpg")

			require.ErrorIs(t, err, errLocalNetwork)
		})
	}
}

func TestImageFetcher_FetchesFromAnAllowedAddress(t *testing.T) {
	srv, hits := hitCounter(t)
	fetcher := newImageFetcher(fetchTimeout, newWebTransport(allowOnly127, noProxy, lookupHost))

	got, err := fetcher.Fetch(t.Context(), srv.URL+"/cover.jpg")

	require.NoError(t, err)
	assert.Equal(t, abs.Image{Data: jpegBytes, MIMEType: "image/jpeg"}, got)
	assert.Equal(t, int32(1), hits.Load())
}

// The proxy the environment names is the user's own, so it may be on this
// machine or a private address, but what is sent through it is checked.
func TestImageFetcher_GoesThroughTheUsersProxy(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	proxy := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.String())
		mu.Unlock()
		respond("image/jpeg", jpegBytes)(w, r)
	}))
	proxyURL, err := url.Parse(proxy.URL)
	require.NoError(t, err)
	// The proxy, not this machine, resolves what it is sent, so a name is
	// looked up here first. One that doesn't resolve here goes on, as it may
	// resolve at the proxy.
	lookup := func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "covers.invalid":
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		case "router.example":
			return []netip.Addr{netip.MustParseAddr("203.0.113.7"), netip.MustParseAddr("192.168.1.1")}, nil
		}
		addr, err := netip.ParseAddr(host)
		return []netip.Addr{addr}, err
	}
	fetcher := newImageFetcher(fetchTimeout, newWebTransport(isLocalNetwork, http.ProxyURL(proxyURL), lookup))

	got, err := fetcher.Fetch(t.Context(), "http://covers.invalid/cover.jpg")

	require.NoError(t, err)
	assert.Equal(t, abs.Image{Data: jpegBytes, MIMEType: "image/jpeg"}, got)

	for _, u := range []string{
		"http://192.168.1.1/cover.jpg", "http://localhost/cover.jpg", "http://[::1]/cover.jpg", "http://router.example/cover.jpg",
		"http://127.1/cover.jpg", "http://2130706433/cover.jpg", "http://0x7f000001/cover.jpg", "http://012.0.0.1/cover.jpg",
		"http://10.0.0.1./cover.jpg", "https://\uff4c\uff4f\uff43\uff41\uff4c\uff48\uff4f\uff53\uff54:8443/cover.jpg",
		"https://127\u30020\u30020\u30021:13378/cover.jpg",
	} {
		_, err := fetcher.Fetch(t.Context(), u)
		require.ErrorIs(t, err, errLocalNetwork, u)
	}
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"http://covers.invalid/cover.jpg"}, asked, "only the web address went to the proxy")
}

// Like http.ProxyFromEnvironment, a proxy is usually not used for this
// machine. A link to the proxy's own address is then a direct connection to
// it, which must be refused like any other local address, even though the
// proxy's address is allowed for what goes through it.
func TestImageFetcher_RefusesALinkToTheProxyItself(t *testing.T) {
	var hits atomic.Int32
	proxy := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		respond("image/jpeg", jpegBytes)(w, r)
	}))
	proxyURL, err := url.Parse(proxy.URL)
	require.NoError(t, err)
	notForThisMachine := func(r *http.Request) (*url.URL, error) {
		if addr, err := netip.ParseAddr(r.URL.Hostname()); err == nil && addr.IsLoopback() {
			return nil, nil
		}
		return proxyURL, nil
	}
	fetcher := newImageFetcher(fetchTimeout, newWebTransport(isLocalNetwork, notForThisMachine, noSuchHost))
	_, err = fetcher.Fetch(t.Context(), "http://covers.invalid/cover.jpg")
	require.NoError(t, err)
	require.Equal(t, int32(1), hits.Load(), "the web address went to the proxy")

	_, err = fetcher.Fetch(t.Context(), proxy.URL+"/cover.jpg")

	require.ErrorIs(t, err, errLocalNetwork)
	assert.Equal(t, int32(1), hits.Load(), "nothing more reached the proxy")
}

func TestIsLocalNetwork(t *testing.T) {
	for _, s := range []string{
		"127.0.0.1", "127.8.9.10", "::1", "::ffff:127.0.0.1", "10.1.2.3", "172.31.255.255", "192.168.178.1",
		"169.254.169.254", "fe80::1", "fc00::1", "fd12:3456::1", "0.0.0.0", "0.1.2.3", "::", "100.64.0.1",
		"100.127.255.254", "224.0.0.251", "ff02::1", "ff01::1", "64:ff9b::7f00:1", "64:ff9b::c0a8:101",
	} {
		assert.True(t, isLocalNetwork(netip.MustParseAddr(s)), s)
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "100.63.255.255", "100.128.0.0", "172.32.0.1", "2606:4700::1111", "::ffff:8.8.8.8", "64:ff9b::808:808"} {
		assert.False(t, isLocalNetwork(netip.MustParseAddr(s)), s)
	}
}

// noSuchHost is a lookup that resolves nothing, as for a name only a proxy can
// resolve.
func noSuchHost(_ context.Context, host string) ([]netip.Addr, error) {
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// A proxy may also be reachable without it, for a name NO_PROXY lists. A link
// to the proxy's address would then be a connection that isn't checked, so it
// is refused, whatever case its name is written in.
func TestWebTransport_RefusesALinkToAProxysName(t *testing.T) {
	proxyURL, err := url.Parse("http://proxy.test:3128")
	require.NoError(t, err)
	noProxyForCorp := func(r *http.Request) (*url.URL, error) {
		if strings.HasSuffix(r.URL.Hostname(), ".test") {
			return nil, nil
		}
		return proxyURL, nil
	}
	transport := newWebTransport(isLocalNetwork, noProxyForCorp, noSuchHost)
	request := func(u string) *http.Request {
		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u, http.NoBody)
		require.NoError(t, err)
		return r
	}

	// Refused from the start: search_covers fetches its candidates at once, so
	// a link to the proxy may come before any request has gone through it.
	_, err = transport.Proxy(request("http://proxy.test:3128/cover.jpg"))
	require.ErrorIs(t, err, errLocalNetwork)

	p, err := transport.Proxy(request("http://covers.invalid/cover.jpg"))
	require.NoError(t, err)
	require.Equal(t, proxyURL, p)

	_, err = transport.Proxy(request("http://PROXY.test:3128/cover.jpg"))
	require.ErrorIs(t, err, errLocalNetwork)
	p, err = transport.Proxy(request("http://proxy.test:8080/cover.jpg"))
	require.NoError(t, err, "another port of that host is not the proxy")
	assert.Nil(t, p)

	// A proxy whose name is written with a trailing dot is the same host.
	dotted, err := url.Parse("http://proxy.test.:3128")
	require.NoError(t, err)
	transport = newWebTransport(isLocalNetwork, func(r *http.Request) (*url.URL, error) {
		if strings.HasPrefix(r.URL.Hostname(), "proxy.test") {
			return nil, nil
		}
		return dotted, nil
	}, noSuchHost)
	_, err = transport.Proxy(request("http://proxy.test:3128/cover.jpg"))
	require.ErrorIs(t, err, errLocalNetwork)
}

// The lookup before a proxy is bounded, as only the proxy may be able to
// resolve the name, and there is none for a SOCKS proxy, to which net/http
// sends the name for it to look up.
func TestWebTransport_LooksUpBeforeAProxyOnlyBriefly(t *testing.T) {
	for _, tt := range []struct {
		proxy      string
		wantLookup bool
	}{
		{"http://proxy.test:3128", true},
		{"socks5://proxy.test:1080", false},
		{"socks5h://proxy.test:9050", false},
	} {
		t.Run(tt.proxy, func(t *testing.T) {
			proxyURL, err := url.Parse(tt.proxy)
			require.NoError(t, err)
			var looked []string
			lookup := func(ctx context.Context, host string) ([]netip.Addr, error) {
				looked = append(looked, host)
				deadline, ok := ctx.Deadline()
				assert.True(t, ok, "the lookup has a deadline")
				assert.LessOrEqual(t, time.Until(deadline), lookupTimeout)
				return noSuchHost(ctx, host)
			}
			transport := newWebTransport(isLocalNetwork, http.ProxyURL(proxyURL), lookup)
			r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://Covers.Example./cover.jpg", http.NoBody)
			require.NoError(t, err)

			p, err := transport.Proxy(r)

			require.NoError(t, err)
			assert.Equal(t, proxyURL, p)
			if tt.wantLookup {
				assert.Equal(t, []string{"covers.example"}, looked)
			} else {
				assert.Empty(t, looked)
			}
		})
	}
}

// ifaddr is an interface address as net.InterfaceAddrs gives it: the host's
// own address, an IPv4 one in 16 bytes, with the network's mask.
func ifaddr(t *testing.T, cidr string) *net.IPNet {
	t.Helper()
	ip, n, err := net.ParseCIDR(cidr)
	require.NoError(t, err)
	n.IP = ip
	return n
}

func TestAttachedNetworks(t *testing.T) {
	// An IPv4 address with a 16-byte mask, as some systems give it.
	v4in16 := &net.IPNet{IP: net.ParseIP("192.0.2.10"), Mask: net.CIDRMask(120, 128)}

	got := attachedNetworks([]net.Addr{
		ifaddr(t, "2001:db8:1:2::5/64"), ifaddr(t, "203.0.113.5/24"), v4in16, ifaddr(t, "25.1.2.3/8"),
		ifaddr(t, "2001:db8::7/32"), ifaddr(t, "2001:db8:9::1/128"), &net.IPAddr{IP: net.ParseIP("198.51.100.1")},
	})

	assert.Equal(t, []netip.Prefix{
		netip.MustParsePrefix("2001:db8:1:2::5/128"), netip.MustParsePrefix("2001:db8:1:2::/64"),
		netip.MustParsePrefix("203.0.113.5/32"), netip.MustParsePrefix("192.0.2.10/32"), netip.MustParsePrefix("25.1.2.3/32"),
		netip.MustParsePrefix("2001:db8::7/128"), netip.MustParsePrefix("2001:db8:9::1/128"),
	}, got, "each address itself, and an IPv6 network from /48 to /128; no IPv4 network, and no address without a mask")
}

func TestOnNetworks(t *testing.T) {
	addrs := []net.Addr{ifaddr(t, "2001:db8:1:2::5/64"), ifaddr(t, "203.0.113.5/24"), ifaddr(t, "198.18.0.1/16")}

	for _, s := range []string{"2001:db8:1:2::5", "2001:db8:1:2::99", "203.0.113.5", "::ffff:203.0.113.5", "198.18.0.1"} {
		assert.True(t, onNetworks(netip.MustParseAddr(s), addrs), s)
	}
	// A neighbour in a public IPv4 network, or any address a fake-IP proxy's
	// tunnel answers for, is someone else's.
	for _, s := range []string{"203.0.113.6", "198.18.3.4", "2001:db8:1:3::1", "8.8.8.8"} {
		assert.False(t, onNetworks(netip.MustParseAddr(s), addrs), s)
	}
}

// Every address of this machine is its own network, whichever kind it is,
// such as a global IPv6 address.
func TestIsOwnNetwork_ThisMachinesAddresses(t *testing.T) {
	addrs, err := net.InterfaceAddrs()
	require.NoError(t, err)
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(n.IP)
		require.True(t, ok)
		assert.True(t, isOwnNetwork(ip), ip.String())
	}
	assert.False(t, isOwnNetwork(netip.MustParseAddr("8.8.8.8")))
}

func TestCanonicalHost(t *testing.T) {
	for in, want := range map[string]string{
		"Covers.Example.":     "covers.example",
		"b\u00fccher.example": "xn--bcher-kva.example",
		"B\u00fccher.Example": "xn--bcher-kva.example",
		"::1":                 "::1",
		"fe80::1%en0":         "fe80::1%en0",
	} {
		got, ok := canonicalHost(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got, in)
	}
	// net/http would dial one name and send an http proxy another.
	for _, in := range []string{
		"\uff4c\uff4f\uff43\uff41\uff4c\uff48\uff4f\uff53\uff54", "127\u30020\u30020\u30021",
		"\u00c9x.evil.test", "localhost\u3002evil.test", "\uff11\uff12\uff17.\uff11",
	} {
		_, ok := canonicalHost(in)
		assert.False(t, ok, in)
	}
}

func TestIsLocalHost_OtherFormsOfAnAddress(t *testing.T) {
	for _, h := range []string{
		"127.1", "2130706433", "0x7f000001", "0177.0.0.1", "012.0.0.1", "1.2.3", "0x", "evil.0x10",
		"localhost.localdomain", "ip6-localhost", "ip6-loopback",
	} {
		assert.True(t, isLocalHost(h, isLocalNetwork), h)
	}
	for _, h := range []string{"covers.example", "8.8.8.8", "img.0xabc.example", "123.example", "example.x1"} {
		assert.False(t, isLocalHost(h, isLocalNetwork), h)
	}
}

func TestHostPort(t *testing.T) {
	for in, want := range map[string]string{
		"http://proxy.corp":        "proxy.corp:80",
		"http://proxy.corp:3128":   "proxy.corp:3128",
		"https://proxy.corp":       "proxy.corp:443",
		"socks5://127.0.0.1":       "127.0.0.1:1080",
		"socks5h://[::1]:9050":     "[::1]:9050",
		"http://user:pw@10.0.0.5/": "10.0.0.5:80",
	} {
		u, err := url.Parse(in)
		require.NoError(t, err)
		assert.Equal(t, want, hostPort(u.Hostname(), u), in)
	}
}
