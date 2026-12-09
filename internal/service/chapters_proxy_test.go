package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
)

const proxyTestToken = "proxy-test-token"

// upstream is a fake Audiobookshelf serving one audio file at
// /api/items/item-1/file/101, with Range, and recording the last request.
type upstream struct {
	*httptest.Server
	last atomic.Pointer[http.Request]
}

func newUpstream(t *testing.T, handler http.HandlerFunc) *upstream {
	t.Helper()
	u := &upstream{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.last.Store(r)
		handler(w, r)
	}))
	t.Cleanup(u.Close)
	return u
}

// serveAudio serves "0123456789" as an MP3, as Audiobookshelf's sendFile
// does, to a request with the token.
func serveAudio(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+proxyTestToken {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if r.URL.Path != "/api/items/item-1/file/101" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("X-Powered-By", "Express")
	http.ServeContent(w, r, "", time.Time{}, strings.NewReader("0123456789"))
}

// startTestProxy starts a proxy for the one file, through the real client,
// for the length of the test.
func startTestProxy(t *testing.T, serverURL, token string) *audioProxy {
	t.Helper()
	p, err := startAudioProxy(t.Context(), abs.NewClient(serverURL, token), []string{"/api/items/item-1/file/101"})
	require.NoError(t, err)
	t.Cleanup(p.close)
	return p
}

// proxyAnswer is what a request to the proxy got back, with its body read.
type proxyAnswer struct {
	StatusCode int
	Header     http.Header
	Body       string
}

// proxyGet sends one request to the proxy and reads the whole answer.
func proxyGet(t *testing.T, method, url, byteRange string) proxyAnswer {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, http.NoBody)
	require.NoError(t, err)
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return proxyAnswer{StatusCode: resp.StatusCode, Header: resp.Header, Body: string(body)}
}

func TestAudioProxy_ListensOnLoopbackAtASecretPath(t *testing.T) {
	up := newUpstream(t, serveAudio)
	p := startTestProxy(t, up.URL, proxyTestToken)

	assert.Regexp(t, `^http://127\.0\.0\.1:\d+/[0-9a-f]{32}/1$`, p.url(1))
	other := startTestProxy(t, up.URL, proxyTestToken)
	assert.NotEqual(t, strings.Split(p.url(1), "/")[3], strings.Split(other.url(1), "/")[3], "a fresh secret each time")
	assert.NotContains(t, p.url(1), proxyTestToken)
}

func TestAudioProxy_ForwardsRangeAndAddsTheToken(t *testing.T) {
	up := newUpstream(t, serveAudio)
	p := startTestProxy(t, up.URL, proxyTestToken)

	resp := proxyGet(t, http.MethodGet, p.url(1), "bytes=2-5")

	assert.Equal(t, http.StatusPartialContent, resp.StatusCode)
	assert.Equal(t, "2345", resp.Body)
	assert.Equal(t, "audio/mpeg", resp.Header.Get("Content-Type"))
	assert.Equal(t, "4", resp.Header.Get("Content-Length"))
	assert.Equal(t, "bytes 2-5/10", resp.Header.Get("Content-Range"))
	assert.Equal(t, "bytes", resp.Header.Get("Accept-Ranges"))
	assert.Empty(t, resp.Header.Get("X-Powered-By"), "only the four headers come back")
	req := up.last.Load()
	require.NotNil(t, req)
	assert.Equal(t, "Bearer "+proxyTestToken, req.Header.Get("Authorization"))
	assert.Equal(t, "bytes=2-5", req.Header.Get("Range"))
	assert.Equal(t, "/api/items/item-1/file/101", req.URL.Path)
	require.NoError(t, p.failure())
}

func TestAudioProxy_HeadAndWholeFile(t *testing.T) {
	up := newUpstream(t, serveAudio)
	p := startTestProxy(t, up.URL, proxyTestToken)

	head := proxyGet(t, http.MethodHead, p.url(1), "")
	get := proxyGet(t, http.MethodGet, p.url(1), "")

	assert.Equal(t, http.StatusOK, head.StatusCode)
	assert.Equal(t, "10", head.Header.Get("Content-Length"))
	assert.Equal(t, "0123456789", get.Body)
}

func TestAudioProxy_RefusesOtherPathsAndMethods(t *testing.T) {
	up := newUpstream(t, serveAudio)
	p := startTestProxy(t, up.URL, proxyTestToken)
	base := strings.TrimSuffix(p.url(1), "1")
	root := strings.TrimSuffix(base, "/"+string(p.secret)+"/")

	for _, path := range []string{root + "/", root + "/1", root + "/00000000000000000000000000000000/1",
		root + "/" + string(p.secret[:31]) + "/1", root + "/" + string(p.secret) + "0/1", root + "//" + string(p.secret) + "/1",
		base, base + "0", base + "2", base + "01", base + "+1", base + "x", base + "1/x", base + "1/../1"} {
		resp := proxyGet(t, http.MethodGet, path, "")
		assert.Equal(t, http.StatusNotFound, resp.StatusCode, path)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
		resp := proxyGet(t, method, p.url(1), "")
		assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode, method)
	}
	assert.Equal(t, "GET, HEAD", proxyGet(t, http.MethodPut, p.url(1), "").Header.Get("Allow"))
	assert.Nil(t, up.last.Load(), "no refused request reached Audiobookshelf")
}

func TestAudioProxy_FollowsNoRedirect(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		serveAudio(w, r)
	}))
	t.Cleanup(target.Close)
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/api/items/item-1/file/101", http.StatusFound)
	})
	p := startTestProxy(t, up.URL, proxyTestToken)

	resp := proxyGet(t, http.MethodGet, p.url(1), "bytes=0-")

	assert.Equal(t, http.StatusBadGateway, resp.StatusCode)
	assert.Empty(t, resp.Header.Get("Location"))
	assert.Zero(t, targetHits.Load(), "the redirect's target gets no request, and so no token")
	_, isRedirect := errors.AsType[*abs.RedirectError](p.failure())
	assert.True(t, isRedirect, "got %v", p.failure())
}

func TestAudioProxy_PassesOnAnErrorStatusAndRecordsIt(t *testing.T) {
	up := newUpstream(t, serveAudio)
	p := startTestProxy(t, up.URL, "wrong-token")

	resp := proxyGet(t, http.MethodGet, p.url(1), "bytes=0-")

	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Equal(t, http.StatusUnauthorized, APIStatus(p.failure()))
}

func TestAudioProxy_ClosesItsListener(t *testing.T) {
	up := newUpstream(t, serveAudio)
	p, err := startAudioProxy(t.Context(), abs.NewClient(up.URL, proxyTestToken), []string{"/api/items/item-1/file/101"})
	require.NoError(t, err)
	proxyGet(t, http.MethodHead, p.url(1), "")

	p.close()

	assert.False(t, listening(t, p), "nothing listens any more")
}

// listening reports whether the proxy still answers a request.
func listening(t *testing.T, p *audioProxy) bool {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodHead, p.url(1), http.NoBody)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}

func TestAudioProxy_EndingTheContextClosesIt(t *testing.T) {
	up := newUpstream(t, serveAudio)
	ctx, cancel := context.WithCancel(t.Context())
	p, err := startAudioProxy(ctx, abs.NewClient(up.URL, proxyTestToken), []string{"/api/items/item-1/file/101"})
	require.NoError(t, err)
	t.Cleanup(p.close)
	require.True(t, listening(t, p))

	cancel()

	assert.Eventually(t, func() bool { return !listening(t, p) }, 5*time.Second, 10*time.Millisecond)
	assert.NoError(t, p.failure(), "a request cut short by the end of the call is not a failure")
}
