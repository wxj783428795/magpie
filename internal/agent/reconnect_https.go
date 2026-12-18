package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/gateway"
)

// Disconnect can remove the address altogether. Remember only the
// loopback origin that disappeared, never a key or path. Restore it on
// the same port and only in the unedited files Disconnect left behind.
type httpsChoice struct {
	Origin string   `json:"origin"`
	Left   []string `json:"left,omitempty"`
	paths  []string // only during Disconnect
}

func (a *Agent) endpointFiles() []string {
	if len(a.gatewayFiles) != 0 {
		return a.gatewayFiles
	}
	return []string{a.Path}
}

func (a *Agent) disconnectHTTPS() *httpsChoice {
	e := localEndpointNow("")
	if a.WSL != "" || e.port == "" {
		return nil
	}
	c := &httpsChoice{}
	if a.gatewayAPI != nil {
		base, route := e.split(a.gatewayAPI())
		if localRoute(route) != "/v1" {
			return nil
		}
		c.Origin = base
	} else {
		for _, path := range a.endpointFiles() {
			if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || magpieFile(path) {
				continue
			}
			was, err := edit.Read(path)
			if err != nil || !bytes.Contains(was, []byte("https://")) {
				continue
			}
			for _, u := range urlRE.FindAll(was, -1) {
				base, route := e.split(string(u))
				if base == "" {
					continue
				}
				switch localRoute(route) {
				case "", "/v1", "/v1/chat/completions", gateway.CodexPath, "/agent/" + a.ID + "/v1":
					if c.Origin != "" && c.Origin != base {
						return nil
					}
					c.Origin = base
					if !slices.Contains(c.paths, path) {
						c.paths = append(c.paths, path)
					}
				}
			}
		}
	}
	if c.Origin == "" {
		return nil
	}
	return c
}

func leftConfig(path string, data []byte) string {
	h := sha256.New()
	h.Write([]byte(path))
	h.Write([]byte{0})
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

func (c *httpsChoice) removed() *httpsChoice {
	if c == nil || len(c.paths) == 0 {
		return c
	}
	for _, p := range c.paths {
		left, err := edit.Read(p)
		if err == nil && !bytes.Contains(left, []byte(c.Origin)) && !bytes.Contains(left, []byte(gateway.URL())) {
			c.Left = append(c.Left, leftConfig(p, left))
		}
	}
	if len(c.Left) == 0 {
		return nil
	}
	return c
}

func (c *httpsChoice) restore(a *Agent, connect func() (Connection, error)) (conn Connection, err error) {
	e := localEndpointNow("")
	origin, route := e.split(c.Origin)
	if a.WSL != "" || origin == "" || route != "" {
		return connect()
	}
	targets := map[string]bool{}
	if a.gatewayAPI == nil {
		for _, p := range a.endpointFiles() {
			if info, err := os.Stat(p); (err == nil && !info.Mode().IsRegular()) || magpieFile(p) {
				continue
			}
			if b, err := edit.Read(p); err == nil && slices.Contains(c.Left, leftConfig(p, b)) {
				if target, err := edit.Target(p); err == nil && !magpieFile(target) {
					targets[target] = true
				}
			}
		}
		if len(targets) == 0 {
			return connect()
		}
	}
	previous := a.fromHTTPS
	a.fromHTTPS = origin
	defer func() { a.fromHTTPS = previous }()
	if a.gatewayAPI != nil {
		return connect()
	}
	restore := func(path string, data []byte) []byte {
		if !targets[path] {
			return data
		}
		return urlRE.ReplaceAllFunc(data, func(b []byte) []byte {
			if tail, ok := strings.CutPrefix(string(b), e.gateway); ok && (tail == "" || strings.HasPrefix(tail, "/")) {
				return []byte(origin + tail)
			}
			return b
		})
	}
	err = edit.Filtered(restore, func() error {
		var err error
		conn, err = connect()
		return err
	})
	return conn, err
}
