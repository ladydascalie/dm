package sin

// sin's MCP oauth block: the fields sin reads from one server's `oauth` object
// and the rules a value passes before sin will use it. Nothing here logs in:
// the block is a definition, read and validated with the rest of the file.
//
// The shape follows pi's schema, $defs.McpOAuth, with the modes sin does not
// support dropped. sin publishes no Client ID Metadata Document, so the
// registration is dynamic or pre-registered and "cimd" is refused.
//
// A refusal names the server and the rule and never a value: an oauth block
// carries a client secret.

import (
	"net/url"
	"strconv"
	"strings"
)

// MCPOAuth is one server's oauth block. Every field is as the file wrote it,
// with no default filled in: registrationMode and clientNameValue answer for
// the defaults, so the definition stays the document an operator wrote.
type MCPOAuth struct {
	// ClientID is a pre-registered client id. Empty means dynamic
	// registration at login.
	ClientID string
	// ClientSecret is the pre-registered secret, maybe a ${VAR} or a
	// !command. It is resolved at the connect and never printed.
	ClientSecret string
	// CallbackPort is the loopback callback port, 1 to 65535. Zero is a free
	// port chosen at login.
	CallbackPort int
	// CallbackURL is the redirect URI registered for ClientID: http on a
	// loopback host, with no query and no fragment.
	CallbackURL string
	// Scope is the space separated scopes to ask for. Empty asks for the
	// scope the server advertises.
	Scope string
	// ClientName is the client_name sent with a dynamic registration.
	// Empty sends defaultOAuthClientName.
	ClientName string
	// ClientRegistration is "auto" or "dcr". Empty is "auto".
	ClientRegistration string
	// AuthServerMetadataURL is the authorization server metadata document to
	// read instead of discovering one through the server.
	AuthServerMetadataURL string
}

// defaultOAuthClientName is the client_name sin sends with a dynamic
// registration when the file names none.
const defaultOAuthClientName = "sin"

// defaultOAuthClientRegistration is the registration a block that names none
// selects.
const defaultOAuthClientRegistration = "auto"

// oauthClientRegistrationNames is the set a file may write, for the refusal
// that names it.
const oauthClientRegistrationNames = `"auto" or "dcr"`

// oauthKeys is every key the oauth object accepts, for the refusal that names
// them.
const oauthKeys = "clientId, clientSecret, callbackPort, callbackUrl, scope, clientName, clientRegistration or authServerMetadataUrl"

// registrationMode is the registration the definition selects: "auto" unless
// the file names one.
func (o *MCPOAuth) registrationMode() string {
	if o.ClientRegistration == "" {
		return defaultOAuthClientRegistration
	}
	return o.ClientRegistration
}

// clientNameValue is the client_name to send with a dynamic registration.
func (o *MCPOAuth) clientNameValue() string {
	if o.ClientName == "" {
		return defaultOAuthClientName
	}
	return o.ClientName
}

// oauth reads one server's oauth object. Every key is known here: a key this
// file does not read is refused, as a server key is.
func (d *mcpDoc) oauth() (*MCPOAuth, error) {
	o := &MCPOAuth{}
	err := d.object(func(key string) error {
		var err error
		switch key {
		case "clientId":
			o.ClientID, err = d.str("oauth clientId")
		case "clientSecret":
			o.ClientSecret, err = d.str("oauth clientSecret")
		case "callbackPort":
			o.CallbackPort, err = d.oauthPort()
		case "callbackUrl":
			o.CallbackURL, err = d.str("oauth callbackUrl")
		case "scope":
			o.Scope, err = d.str("oauth scope")
		case "clientName":
			o.ClientName, err = d.str("oauth clientName")
		case "clientRegistration":
			o.ClientRegistration, err = d.str("oauth clientRegistration")
		case "authServerMetadataUrl":
			o.AuthServerMetadataURL, err = d.str("oauth authServerMetadataUrl")
		default:
			return d.refuse("oauth: unknown key %q, want %s", key, oauthKeys)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := d.checkOAuth(o); err != nil {
		return nil, err
	}
	return o, nil
}

// oauthPort reads callbackPort: a whole number from 1 to 65535.
func (d *mcpDoc) oauthPort() (int, error) {
	n, err := d.number("oauth callbackPort")
	if err != nil {
		return 0, err
	}
	v, err := strconv.Atoi(n.String())
	if err != nil || v < 1 || v > 65535 {
		return 0, d.refuse("oauth callbackPort wants a port from 1 to 65535, got %q", n.String())
	}
	return v, nil
}

// checkOAuth holds one oauth block to its rules: a registration sin can do, a
// callback and a metadata URL sin will fetch, and one port the two callbacks
// agree on.
func (d *mcpDoc) checkOAuth(o *MCPOAuth) error {
	switch o.ClientRegistration {
	case "", "auto", "dcr":
	case "cimd":
		return d.refuse("oauth clientRegistration cimd is not supported: sin publishes no Client ID Metadata Document, and a document URL works as a plain clientId")
	default:
		return d.refuse("oauth clientRegistration wants %s, got %q", oauthClientRegistrationNames, o.ClientRegistration)
	}
	if o.ClientName != "" && strings.TrimSpace(o.ClientName) == "" {
		return d.refuse("oauth clientName wants a name: a blank client_name is refused by a registration")
	}
	urlPort := 0
	if o.CallbackURL != "" {
		port, err := d.oauthCallbackURL(o.CallbackURL)
		if err != nil {
			return err
		}
		urlPort = port
	}
	if urlPort != 0 && o.CallbackPort != 0 && urlPort != o.CallbackPort {
		return d.refuse("oauth callbackUrl names port %d and callbackPort is %d: they must match", urlPort, o.CallbackPort)
	}
	if o.AuthServerMetadataURL != "" {
		if err := d.oauthMetadataURL(o.AuthServerMetadataURL); err != nil {
			return err
		}
	}
	return nil
}

// oauthCallbackURL holds a callbackUrl to its rule: http on a loopback host,
// without a query or a fragment. It returns the port the URL names, 0 when it
// names none.
func (d *mcpDoc) oauthCallbackURL(raw string) (int, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return 0, d.refuse("oauth callbackUrl is not a URL: %q", raw)
	}
	host := u.Hostname()
	if !oauthLoopback(host) {
		return 0, d.refuse("oauth callbackUrl host %q is not loopback: the callback server listens on localhost, 127.0.0.1 or [::1]", host)
	}
	if u.Scheme != "http" {
		return 0, d.refuse("oauth callbackUrl wants an http URL on a loopback host, got %q", raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return 0, d.refuse("oauth callbackUrl carries a query or a fragment: a redirect URI is a path only")
	}
	if p := u.Port(); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			return 0, d.refuse("oauth callbackUrl port wants a port from 1 to 65535, got %q", p)
		}
		return port, nil
	}
	return 0, nil
}

// oauthMetadataURL holds the metadata override to its rule: https, except http
// on a loopback host. The document is trusted as configured, so its scheme is
// the one thing the file can get wrong here.
func (d *mcpDoc) oauthMetadataURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return d.refuse("oauth authServerMetadataUrl is not a URL: %q", raw)
	}
	if u.Scheme == "https" || u.Scheme == "http" && oauthLoopback(u.Hostname()) {
		return nil
	}
	return d.refuse("oauth authServerMetadataUrl wants https, except http on localhost, 127.0.0.1 or [::1], got %q", raw)
}

// oauthLoopback reports whether a host names the machine itself: the three
// names a callback server can bind and a plain http URL may use.
func oauthLoopback(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// checkServerOAuth holds the block to the two rules that depend on the rest of
// the definition: OAuth is HTTP only, and one server carries one credential.
// inServer puts the server's name on the refusal.
func (d *mcpDoc) checkServerOAuth(s MCPServer) error {
	if s.Command != "" {
		return d.refuse("oauth is HTTP only: this server has a command, so it speaks stdio")
	}
	for k := range s.Headers {
		if strings.EqualFold(k, "Authorization") {
			return d.refuse("oauth and an Authorization header are one credential from two sources: keep one")
		}
	}
	return nil
}

// oauthCallback is the callback the block names, for the listing: the URL, the
// port, or both when the URL has no port of its own. Empty is a free port
// chosen at login.
func (o *MCPOAuth) oauthCallback() string {
	switch {
	case o.CallbackURL != "" && o.CallbackPort != 0:
		return o.CallbackURL + " (port " + strconv.Itoa(o.CallbackPort) + ")"
	case o.CallbackURL != "":
		return o.CallbackURL
	case o.CallbackPort != 0:
		return "port " + strconv.Itoa(o.CallbackPort)
	}
	return ""
}
