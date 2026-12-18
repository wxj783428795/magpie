package agent

import (
	"bytes"
	"net"
	"net/url"
	"strings"

	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/gateway"
)

// Loopback still takes HTTP with TLS on. Only keep HTTPS where the user
// chose it, and only on this gateway's port (#10460, #10581). Snapshot
// the settings before edit.Filtered runs under another writer's locks.
type localEndpoint struct {
	gateway, port, from string
}

func localEndpointNow(from string) localEndpoint {
	if !gateway.TLSOn() {
		return localEndpoint{}
	}
	g := gateway.URL()
	if !loopbackAuthority(g) {
		return localEndpoint{}
	}
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(g, "http://"))
	return localEndpoint{gateway: g, port: port, from: from}
}

// split separates the HTTPS origin from the exact API route, including
// any query (Antigravity's catalog has one). Only Rewire knows which
// other port was this gateway's. A local proxy's prefix stays in route.
func (e localEndpoint) split(have string) (origin, route string) {
	if e.port == "" || !strings.HasPrefix(have, "https://") || !loopbackAuthority(have) || strings.Contains(have, "#") {
		return "", ""
	}
	u, err := url.Parse(have)
	if err != nil || u.User != nil || u.Port() == "" || u.Port() != e.port && u.Port() != e.from {
		return "", ""
	}
	return "https://" + net.JoinHostPort(u.Hostname(), e.port), strings.TrimPrefix(have, "https://"+u.Host)
}

// keep returns want at the HTTPS origin of have, if both point at the
// same route. Keep the local key magpie is writing now.
func (e localEndpoint) keep(have, want string) string {
	origin, route := e.split(have)
	path, ok := strings.CutPrefix(want, e.gateway)
	if origin == "" || !ok || localRoute(route) != localRoute(path) {
		return want
	}
	return origin + path
}

func localRoute(path string) string {
	if first, rest, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/"); gateway.LocalKeySegment(first) {
		path = "/" + rest
	}
	return strings.TrimSuffix(path, "/")
}

// localHTTPS compares addresses for a check. Check the key in the path
// too, except where the caller already allows a change of key.
func localHTTPS(have, want string) bool {
	if !strings.HasPrefix(have, "https://") || !strings.HasPrefix(want, "http://") {
		return false
	}
	e := localEndpointNow("")
	origin, route := e.split(have)
	return origin != "" && strings.TrimSuffix(want, "/") == e.gateway+strings.TrimSuffix(route, "/")
}

// As in kept.away, only keep an address the write takes away. Count
// whole URLs so another provider, a longer port or an embedded upstream
// doesn't opt the agent in. Leave ambiguous changes alone.
func (e localEndpoint) write(path string, data []byte) []byte {
	if e.port == "" || !bytes.Contains(data, []byte(e.gateway)) || magpieFile(path) {
		return data
	}
	was, err := edit.Read(path)
	if err != nil {
		return data
	}
	return e.preserve(was, data)
}

func (e localEndpoint) preserve(was, data []byte) []byte {
	if e.port == "" || !bytes.Contains(was, []byte("https://")) || !bytes.Contains(data, []byte(e.gateway)) {
		return data
	}
	old := urlRE.FindAll(was, -1)
	next := urlRE.FindAllIndex(data, -1)
	delta := make(map[string]int)
	for _, u := range old {
		delta[string(u)]++
	}
	for _, m := range next {
		delta[string(data[m[0]:m[1]])]--
	}
	// One route can appear in several records. Keep the origin only
	// when every removed address for the route agrees on it.
	type choice struct {
		origin string
		count  int
	}
	origins := make(map[string]choice)
	for u, count := range delta {
		if count <= 0 {
			continue
		}
		if origin, path := e.split(u); origin != "" {
			route := localRoute(path)
			prev := origins[route]
			if prev.count != 0 && prev.origin != origin {
				origin = ""
			}
			origins[route] = choice{origin, count + prev.count}
		}
	}
	var out []byte
	last := 0
	for i, m := range next {
		u := string(data[m[0]:m[1]])
		if delta[u] >= 0 || i < len(old) && string(old[i]) == u {
			continue
		}
		path, ok := strings.CutPrefix(u, e.gateway)
		if !ok {
			continue
		}
		route := localRoute(path)
		c := origins[route]
		if c.origin == "" || c.count < -delta[u] {
			continue
		}
		out = append(out, data[last:m[0]]...)
		out = append(out, c.origin...)
		last = m[0] + len(e.gateway)
		delta[u]++
		c.count--
		origins[route] = c
	}
	if last == 0 {
		return data
	}
	return append(out, data[last:]...)
}

func (a *Agent) keepHTTPS(fn func() error) error {
	if a.WSL == "" {
		if e := localEndpointNow(a.fromPort); e.port != "" {
			return edit.Filtered(e.write, fn)
		}
	}
	return fn()
}

// localV1 is for agents configured through their own API, outside edit.
func (a *Agent) localV1(have string) string { return a.localAPI(have, gatewayV1()) }

func (a *Agent) localAPI(have, want string) string {
	if have == "" && a.fromHTTPS != "" {
		have = a.fromHTTPS + "/v1"
	}
	return localEndpointNow(a.fromPort).keep(have, want)
}
