// Package webui serves a session to a phone: the fleet with its agent status,
// the box, and one pane's live terminal. It is a view of the socket contract,
// so it adds no verb to the daemon. Its only state is the token it keeps in
// the session directory, so a restart does not rotate the URL.
//
// The surface is deliberately small. A phone is on the tailnet, not on the
// machine, so the token is the whole access model: a tailnet is shared with
// other people, and a port is reachable by everything on it.
package webui

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dm/internal/paths"
	"dm/internal/plan"
)

//go:embed static
var staticFS embed.FS

// tokenCookie keeps the token across the requests the page makes for itself.
// The first visit carries it in the query; every later fetch and the event
// stream ride the cookie, so the token appears once in the address bar.
const tokenCookie = "dm_web_token"

// Config is what dm web hands to Run.
type Config struct {
	// Addr is the listen address, host:port. Loopback unless the operator asks
	// for more.
	Addr string
	// Session and Root name the session to serve and the state tree it lives
	// in, so a test can serve a temp tree.
	Session string
	Root    string
	// SessionsDir is the pi sessions tree /api/session may read. Empty means
	// ~/.pi/agent/sessions. Nothing outside it is ever opened.
	SessionsDir string
	// SinSessionsDir is sin's session tree the same endpoint may read. Empty
	// means <state home>/sin/sessions. A pane reports its own file, so both
	// trees are the roots and neither is guessed from the pane.
	SinSessionsDir string
	// Token is the access token. Run generates one when it is empty, so a
	// forgotten token is never an open port.
	Token string
	// ReadOnly refuses the write endpoints: keys and messages.
	ReadOnly bool
	// PlanRun is the subprocess the plan viewer's scan uses for worktrunk and
	// hunk. Nil runs them for real; a test passes a runner that answers
	// nothing, so a test never depends on a tool being installed.
	PlanRun plan.CommandRunner
}

// Run serves cfg until the listener fails. It prints the URL that carries the
// token, because a token nobody can see is a token nobody uses.
func Run(cfg Config) error {
	srv, err := Listen(cfg)
	if err != nil {
		return err
	}
	srv.announce()
	return srv.Serve()
}

// Server is a bound web listener: the address and the URL are known before the
// first request, so a caller that is not a terminal can announce them, and the
// daemon can hand the URL to a client. Listen binds, Serve serves and Close
// stops.
type Server struct {
	cfg Config
	ln  net.Listener
	// reused says the token came from the session file, not from this run.
	reused bool
	http   *http.Server
}

// Listen resolves the token and binds the address. It prints nothing: the
// caller decides what the operator sees, and a daemon binding at startup has
// no terminal to print to. A failed bind returns no server.
func Listen(cfg Config) (*Server, error) {
	tok, reused, err := webToken(cfg.Root, cfg.Session, cfg.Token)
	if err != nil {
		return nil, err
	}
	cfg.Token = tok
	// The surface is built before the bind, so an asset this build does not
	// carry is an error the caller sees rather than a listener nobody closes.
	handler, err := NewHandler(cfg)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return nil, err
	}
	return &Server{
		cfg:    cfg,
		ln:     ln,
		reused: reused,
		http: &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		},
	}, nil
}

// URL is the link the listener answers on, token included. It names the real
// address a wildcard bind landed on, so a caller never has to guess the port.
func (s *Server) URL() string {
	return urlFor(s.ln.Addr().String(), s.cfg.Token)
}

// Addr is the bound address, so a caller can compare it with what it asked
// for: `127.0.0.1:0` answers the port the kernel picked.
func (s *Server) Addr() net.Addr {
	return s.ln.Addr()
}

// Serve answers requests until the listener fails. A Close in another
// goroutine makes it return http.ErrServerClosed.
func (s *Server) Serve() error {
	return s.http.Serve(s.ln)
}

// Close stops the listener and every connection. It is safe on a server whose
// Serve never ran.
func (s *Server) Close() error {
	return s.http.Close()
}

// announce prints what the operator needs to open the page: the URL that
// carries the token, whether the token survived a restart, and how far the
// listener reaches.
func (s *Server) announce() {
	announce(s.cfg.Session, s.ln.Addr(), s.cfg.Token, s.reused)
}

// announce prints what the operator needs to open the page: the URL that
// carries the token, whether the token survived a restart, and how far the
// listener reaches.
func announce(session string, addr net.Addr, token string, reused bool) {
	url := urlFor(addr.String(), token)
	fmt.Printf("dm web: session %s\n  %s\n", session, url)
	if reused {
		fmt.Printf("  token reused from the session file: this URL survives a restart\n")
	}
	if loopback(addr) {
		fmt.Printf("  loopback only: pass --addr with the address a phone can reach\n")
		return
	}
	fmt.Printf("  reachable from your tailnet; the token is the only guard\n")
	printQR(url)
}

// webToken returns the token this run serves and whether it came from the
// session file. An explicit token wins and is kept for the next start.
//
// The file is what lets a phone survive a restart: the URL it already has in
// its history keeps working. The file is a convenience, not the access rule,
// so a session directory that refuses it still serves. A page nobody can open
// is worse than a token that changes.
func webToken(root, session, explicit string) (tok string, reused bool, err error) {
	path := webTokenPath(root, session)
	if explicit != "" {
		if werr := writeTokenFile(path, explicit); werr != nil {
			warnToken(werr, "this URL changes on the next start of dm web")
		}
		return explicit, false, nil
	}
	if tok, rerr := readTokenFile(path); rerr == nil {
		return tok, true, nil
	} else if !errors.Is(rerr, fs.ErrNotExist) {
		warnToken(rerr, "generating a token for this run")
	}
	tok, err = newToken()
	if err != nil {
		return "", false, err
	}
	if werr := writeTokenFile(path, tok); werr != nil {
		warnToken(werr, "this URL changes on the next start of dm web")
	}
	return tok, false, nil
}

// webTokenPath is where a session keeps its token between starts.
func webTokenPath(root, session string) string {
	return filepath.Join(paths.SessionDirAt(root, session), "web.token")
}

// readTokenFile returns the token a previous run kept. A blank file is not a
// token, so it reads as unusable instead of as an open port.
func readTokenFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	return tok, nil
}

// writeTokenFile keeps tok for the next start. The mode is 0600 at creation
// and after, so the token is never readable by anyone but the operator.
func writeTokenFile(path, tok string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := fmt.Fprintln(f, tok); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// warnToken reports a token file dm web could not use. It is not fatal, so the
// message names what is lost rather than failing the run.
func warnToken(err error, consequence string) {
	fmt.Fprintf(os.Stderr, "dm web: token file: %v\n  %s\n", err, consequence)
}

// newToken returns 16 random bytes as hex.
func newToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("dm web: token: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// urlFor renders the address a phone should open. A wildcard listener has no
// address of its own, so it is shown as the loopback URL every host answers.
func urlFor(addr, token string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr + "/?t=" + token
	}
	if host == "" || host == "::" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/?t=" + token
}

// loopback reports whether addr is a loopback address, so Run only warns about
// exposure when there is exposure.
func loopback(addr net.Addr) bool {
	a, ok := addr.(*net.TCPAddr)
	return ok && a.IP.IsLoopback()
}

// Handler is the whole HTTP surface. Handlers reach the session through the
// socket, so the web server holds no session state of its own.
type Handler struct {
	cfg Config
	// fontVersion names the built fonts by their own bytes. It rides the page's
	// font URLs, so a rebuild changes the URL and no cache can serve the face the
	// page no longer ships.
	fontVersion string
	// state is the push half: the VAPID key pair and the one subscription
	// Store. Both live for the process, so two writes cannot race through two
	// Stores over one file.
	state pushState
	// icons holds the app icons, drawn once per size.
	icons iconCache
}

// NewHandler returns the authenticated surface for cfg. Every asset it serves
// is embedded in the build, so a read that fails is an error the caller reports
// in its own process: a library returns it rather than ending the goroutine.
func NewHandler(cfg Config) (http.Handler, error) {
	h := &Handler{cfg: cfg}
	ver, err := fontVersion()
	if err != nil {
		return nil, err
	}
	h.fontVersion = ver
	files, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, fmt.Errorf("webui: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.index)
	mux.Handle("GET /static/", noStore(http.StripPrefix("/static/", http.FileServerFS(files))))
	// The fonts are the one thing a phone keeps: they change only with a build,
	// and a page that reloads should not pay a megabyte of icons again. The
	// name carries no hash, so the life is a day rather than a year.
	// A font is asked for under a name built from its own bytes, so a rebuild
	// changes the URL and a phone that cached the old file cannot keep drawing
	// stale glyphs: a cached response carries the freshness it was fetched with,
	// and one fetched while this route was cacheable stayed fresh for a day after
	// the header changed. The name is the whole cache story; the old paths stay
	// for a page served before the change.
	for _, name := range fontNames {
		pinned, err := fontFile("static/fonts/"+name, fontCacheImmutable)
		if err != nil {
			return nil, err
		}
		revalidate, err := fontFile("static/fonts/"+name, fontCacheRevalidate)
		if err != nil {
			return nil, err
		}
		mux.Handle("GET /static/fonts/{version}/"+name, pinned)
		mux.Handle("GET /static/fonts/"+name, revalidate)
	}
	mux.HandleFunc("GET /api/fleet", h.fleet)
	mux.HandleFunc("GET /api/text", h.text)
	mux.HandleFunc("GET /api/history", h.history)
	mux.HandleFunc("GET /api/session", h.session)
	mux.HandleFunc("GET /api/thumbs", h.thumbs)
	mux.HandleFunc("GET /api/stream", h.stream)
	mux.HandleFunc("GET /api/commands", h.commands)
	mux.HandleFunc("POST /api/action", h.action)
	mux.HandleFunc("POST /api/msg", h.msg)
	mux.HandleFunc("POST /api/upload", h.upload)
	mux.HandleFunc("POST /api/keys", h.keys)
	mux.HandleFunc("GET /api/push/config", h.pushConfig)
	mux.HandleFunc("POST /api/push/subscribe", h.pushSubscribe)
	mux.HandleFunc("POST /api/push/unsubscribe", h.pushUnsubscribe)
	// The plan viewer reads the same session, so it hangs off the same token:
	// one link pairs the device for both pages.
	h.registerPlan(mux)

	// The public assets sit outside the token: a manifest fetch can omit
	// credentials, and none of them carries session data. Everything else keeps
	// the token.
	sw, err := embedFile("static/sw.js", "application/javascript; charset=utf-8")
	if err != nil {
		return nil, err
	}
	manifest, err := embedFile("static/manifest.webmanifest", "application/manifest+json; charset=utf-8")
	if err != nil {
		return nil, err
	}
	root := http.NewServeMux()
	root.Handle("GET /sw.js", sw)
	root.Handle("GET /manifest.webmanifest", manifest)
	root.Handle("GET /icon-192.png", h.icon(iconSmall))
	root.Handle("GET /icon-512.png", h.icon(iconLarge))
	root.Handle("GET /icon-180.png", h.icon(iconApple))
	root.Handle("/", h.auth(mux))
	return root, nil
}

// fontNames are the faces a page asks for, in the order the page declares them.
var fontNames = []string{"dm-mono-text.woff2", "dm-mono-text-bold.woff2", "dm-mono-symbols.woff2"}

// The two cache stories a font has: a name built from its bytes may be kept for
// good, and the name a build changes is the whole invalidation.
const (
	fontCacheImmutable  = "public, max-age=31536000, immutable"
	fontCacheRevalidate = "no-cache"
)

// fontFile serves one embedded web font under the cache policy its caller names.
// It always carries the ETag, so even the revalidating path answers a 304. A
// face this build does not carry comes back as an error.
func fontFile(name, cacheControl string) (http.Handler, error) {
	b, err := fs.ReadFile(staticFS, name)
	if err != nil {
		return nil, fmt.Errorf("webui: %w", err)
	}
	sum := sha256.Sum256(b)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", cacheControl)
		if strings.Contains(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "font/woff2")
		_, _ = w.Write(b)
	}), nil
}

// fontVersion is a name for the built fonts, taken from their own bytes. The
// page is served with it in the font URLs, so a rebuild changes the URL and no
// cache anywhere can hand back the face the page no longer ships. A face this
// build does not carry comes back as an error.
func fontVersion() (string, error) {
	sum := sha256.New()
	for _, name := range fontNames {
		b, err := fs.ReadFile(staticFS, "static/fonts/"+name)
		if err != nil {
			return "", fmt.Errorf("webui: %w", err)
		}
		sum.Write(b)
	}
	return hex.EncodeToString(sum.Sum(nil))[:12], nil
}

// embedFile serves one embedded file at a fixed path with the type it must
// have. The cache is off, so an update reaches the phone on the next load. A
// missing file is a build error, so it comes back as one.
func embedFile(name, contentType string) (http.Handler, error) {
	b, err := fs.ReadFile(staticFS, name)
	if err != nil {
		return nil, fmt.Errorf("webui: %w", err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(b)
	}), nil
}

// cookieDays is how long a paired device stays paired. It is the longest life
// a browser honours, because the cookie is what a bookmark leans on: a phone
// that has to trade the token again every month is a phone whose bookmark
// breaks, and an installed app has no address bar to paste one into.
const cookieDays = 400

// setCookie pairs this device: a token that arrived in the query is traded for
// a cookie, so a link opened once keeps working and a later request needs no
// token in its address.
func (h *Handler) setCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     tokenCookie,
		Value:    h.cfg.Token,
		Path:     "/",
		MaxAge:   cookieDays * 24 * 60 * 60,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

// index serves the page and remembers a token that arrived in the query.
func (h *Handler) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("t") != "" {
		h.setCookie(w)
	}
	b, err := fs.ReadFile(staticFS, "static/index.html")
	if err != nil {
		http.Error(w, "dm web: no page", http.StatusInternalServerError)
		return
	}
	// The fonts are named by their own bytes, so the page asks for the ones this
	// build carries.
	b = bytes.ReplaceAll(b, []byte("__FONT_VERSION__"), []byte(h.fontVersion))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

// noStore keeps the browser off its cache for the page's own assets. They are
// embedded in the binary, so a new build must reach the phone on the next load;
// a phone holding yesterday's app.js is a bug report with no evidence in it.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// auth is the token check every route passes through. The query carries the
// token on the first visit, the cookie on every one after it, and a bearer
// header serves a script.
func (h *Handler) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.allowed(r) {
			log.Printf("dm web: refused %s %s from %s", r.Method, r.URL.Path, r.RemoteAddr)
			// The page is where a phone lands after the token rotated. Give
			// that one GET the form that recovers. Every other request, and
			// every other method, keeps the plain refusal.
			if r.Method == http.MethodGet && r.URL.Path == "/" {
				recoveryPage(w)
				return
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="dm"`)
			http.Error(w, "dm web: bad or missing token", http.StatusUnauthorized)
			return
		}
		// A token in the query pairs the device on any page, not only the one
		// the QR code opens: the plan pages are links a reader can be handed.
		if r.Method == http.MethodGet && r.URL.Query().Get("t") != "" {
			h.setCookie(w)
		}
		next.ServeHTTP(w, r)
	})
}

// allowed reports whether the request carries the token in any of its three
// forms. The comparison is constant time, so a token cannot be guessed a byte
// at a time.
func (h *Handler) allowed(r *http.Request) bool {
	if tok := r.URL.Query().Get("t"); tok != "" {
		return equal(tok, h.cfg.Token)
	}
	if c, err := r.Cookie(tokenCookie); err == nil && equal(c.Value, h.cfg.Token) {
		return true
	}
	if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return equal(v, h.cfg.Token)
	}
	return false
}

// equal compares two tokens without leaking where they differ.
func equal(got, want string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
