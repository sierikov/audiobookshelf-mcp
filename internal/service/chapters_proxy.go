package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sierikov/audiobookshelf-mcp/internal/abs"
)

// forwardedHeaders are the headers of Audiobookshelf's answer that the proxy
// passes on to ffmpeg.
var forwardedHeaders = []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"}

// proxyReadHeaderTimeout bounds how long the proxy waits for a request's
// headers.
const proxyReadHeaderTimeout = 10 * time.Second

// audioProxy hands a book's audio files to ffmpeg without giving it the
// Audiobookshelf token, which a command line would show to every process on
// the machine. It listens on the loopback address alone, one per call, and
// serves file n of its list at /<secret>/<n>, numbered from 1, where secret
// is a fresh random 128-bit hex string. A GET or a HEAD there is sent on to
// Audiobookshelf with the token and the Range header; the status, the
// headers in [forwardedHeaders] and the body come back. Any other path is a
// 404 and any other method a 405. No redirect is followed.
type audioProxy struct {
	api    ChaptersAPI
	files  []string // the files' contentURLs
	secret []byte   // the hex secret, the first segment of every path
	base   string   // "http://127.0.0.1:<port>/<secret>/"
	srv    *http.Server
	stop   context.CancelFunc

	mu  sync.Mutex
	err error // the first failure reading from Audiobookshelf
}

// startAudioProxy starts a proxy for the files at contentURLs. It serves
// until close is called or ctx ends, and then ends the requests it is still
// sending to Audiobookshelf.
func startAudioProxy(ctx context.Context, api ChaptersAPI, contentURLs []string) (*audioProxy, error) {
	secret := make([]byte, 16)
	_, _ = rand.Read(secret) // never fails: crypto/rand.Read crashes the program instead
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(ctx)
	hexSecret := hex.EncodeToString(secret)
	p := &audioProxy{
		api:    api,
		files:  contentURLs,
		secret: []byte(hexSecret),
		base:   "http://" + ln.Addr().String() + "/" + hexSecret + "/",
		stop:   stop,
	}
	p.srv = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: proxyReadHeaderTimeout,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	context.AfterFunc(ctx, func() { _ = p.srv.Close() })
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// url returns the address ffmpeg reads file n from, counted from 1.
func (p *audioProxy) url(n int) string {
	return p.base + strconv.Itoa(n)
}

// close stops the proxy: it stops listening, drops its connections and ends
// the requests to Audiobookshelf still running.
func (p *audioProxy) close() {
	p.stop()
	_ = p.srv.Close()
}

// failure returns the first error reading from Audiobookshelf, if any.
func (p *audioProxy) failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// fail records err, a failure reading from Audiobookshelf, unless ctx, the
// request's, has ended: then ffmpeg went away or the call ended, and the
// error is only the consequence.
func (p *audioProxy) fail(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err == nil {
		p.err = err
	}
}

// ServeHTTP implements [http.Handler].
func (p *audioProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n, ok := p.fileNumber(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	resp, err := p.api.OpenAudio(r.Context(), r.Method, p.files[n-1], r.Header.Get("Range"))
	if err != nil {
		p.fail(r.Context(), err)
		w.WriteHeader(failureStatus(err))
		return
	}
	defer func() { _ = resp.Body.Close() }()
	for _, name := range forwardedHeaders {
		if values := resp.Header.Values(name); len(values) > 0 {
			w.Header()[name] = values
		}
	}
	w.WriteHeader(resp.StatusCode)
	body := &readErr{r: resp.Body}
	_, _ = io.Copy(w, body)
	if body.err != nil {
		p.fail(r.Context(), body.err)
	}
}

// fileNumber returns the file number in path, a path the proxy serves. The
// secret is compared in constant time, so the time of a refusal says nothing
// of how much of it a guess got right.
func (p *audioProxy) fileNumber(path string) (int, bool) {
	secret, rest, ok := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if !ok || subtle.ConstantTimeCompare([]byte(secret), p.secret) != 1 {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	if err != nil || strconv.Itoa(n) != rest || n < 1 || n > len(p.files) {
		return 0, false
	}
	return n, true
}

// failureStatus is the status the proxy answers with when it could not read
// a file: Audiobookshelf's own for an error status, and 502 Bad Gateway for
// a redirect, which is not followed, or a failed request.
func failureStatus(err error) int {
	if se, ok := errors.AsType[*abs.StatusError](err); ok {
		return se.StatusCode
	}
	return http.StatusBadGateway
}

// readErr is a reader that keeps the error, other than io.EOF, of the
// reader it reads, to tell a failed read of Audiobookshelf's answer from a
// failed write to ffmpeg.
type readErr struct {
	r   io.Reader
	err error
}

func (r *readErr) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}
