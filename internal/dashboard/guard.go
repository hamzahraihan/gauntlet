package dashboard

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// tokenCookie remembers a session token that was presented in the URL, so
// pages and their links keep working without the token in every link.
const tokenCookie = "gauntlet_dashboard"

// loopbackHosts is the default Host allowlist: the names that reach a
// loopback listener.
var loopbackHosts = []string{"127.0.0.1", "localhost", "::1"}

// guard wraps next with the dashboard's access checks: the Host header must
// be allowed (so DNS rebinding cannot reach it), a browser request must not
// be cross-site, and every request must present the session token.
func guard(next http.Handler, opts Options) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hosts := opts.Hosts
		if len(hosts) == 0 {
			hosts = loopbackHosts
		}
		if !hostAllowed(r.Host, hosts) {
			http.Error(w, "dashboard: host not allowed", http.StatusForbidden)
			return
		}
		if !sameSite(r, hosts) {
			http.Error(w, "dashboard: cross-site request rejected", http.StatusForbidden)
			return
		}
		queryToken := r.URL.Query().Get("token")
		token := queryToken
		if token == "" {
			if c, err := r.Cookie(tokenCookie); err == nil {
				token = c.Value
			}
		}
		// An empty configured token rejects everything: fail closed when a
		// caller forgets to set one.
		if opts.Token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(opts.Token)) != 1 {
			http.Error(w, "dashboard: missing or invalid session token", http.StatusUnauthorized)
			return
		}
		if queryToken != "" {
			http.SetCookie(w, &http.Cookie{
				Name:     tokenCookie,
				Value:    token,
				Path:     "/",
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
			})
		}
		next.ServeHTTP(w, r)
	})
}

// hostAllowed reports whether host (a Host or Origin authority, with or
// without a port) is in allow. "*" allows any host.
func hostAllowed(host string, allow []string) bool {
	name := hostName(host)
	for _, a := range allow {
		if a == "*" || strings.EqualFold(hostName(a), name) {
			return true
		}
	}
	return false
}

// hostName strips the port and brackets from a Host or Origin authority.
func hostName(hostport string) string {
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(hostport, "[]")
}

// sameSite rejects browser requests that another site originated, using the
// headers browsers send: Sec-Fetch-Site and, for non-GET requests, Origin.
func sameSite(r *http.Request, hosts []string) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "none", "same-origin":
	default:
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return hostAllowed(u.Host, hosts)
}
