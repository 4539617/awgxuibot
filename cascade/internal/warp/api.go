// Package warp implements Cloudflare WARP via the WARP registration API.
//
// Instead of running warp-cli (which requires a system daemon and breaks SSH),
// we call the Cloudflare WARP REST API directly — the same approach used by
// wgcf (v2) — to obtain WireGuard credentials, then manage a plain WireGuard
// interface (warp0) with ip rule/route for selective routing.
//
// API flow (matches wgcf v2 / API version 5641):
//
//  1. POST /v0a5641/reg  — sends public key + metadata in one shot,
//                          returns device id, token AND full WG config
//                          (peers[].public_key, peers[].endpoint, interface.addresses)
//  2. Store credentials in SQLite (migration v45)
//  3. Create wg interface "warp0" with wg-quick
//  4. Add ip rule: fwmark 0xCAFE → table 51820 → default via warp0
//
// References:
//   https://github.com/ViRb3/wgcf (v2 branch, openapi/model_*.go)
package warp

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/curve25519"
)

const (
	warpAPIBase   = "https://api.cloudflareclient.com"
	warpAPIVer    = "v0a5641"
	warpFwMark    = 51820
	warpTable     = 51820
	warpIfaceName = "warp0"
)

// Credentials holds the WireGuard credentials obtained from the WARP API.
type Credentials struct {
	DeviceID   string `json:"deviceId"`
	Token      string `json:"token"`      // Bearer token for future API calls
	PrivateKey string `json:"privateKey"` // our WG private key (base64)
	PublicKey  string `json:"publicKey"`  // our WG public key (base64)
	// Server-side
	ServerPublicKey string `json:"serverPublicKey"`
	Endpoint        string `json:"endpoint"`  // e.g. "162.159.192.1:2408"
	ClientIP4       string `json:"clientIP4"` // assigned tunnel IPv4, e.g. "172.16.0.2/32"
	ClientIP6       string `json:"clientIP6"` // assigned tunnel IPv6
}

// Register calls the Cloudflare WARP API (v0a5641), registers a new device
// and returns WireGuard credentials ready to use in a wg-quick config.
//
// Since API version 5641 the public key is included in the initial /reg request
// and the response already contains the full WireGuard config — there is no
// separate /reg/:id/keys endpoint any more.
func Register() (*Credentials, error) {
	priv, pub, err := generateKeyPair()
	if err != nil {
		return nil, fmt.Errorf("warp: keygen: %w", err)
	}

	client := &http.Client{Timeout: 30 * time.Second}

	// Single registration request — key + metadata in one shot.
	regBody := map[string]any{
		"key":         pub,
		"key_type":    "curve25519",
		"tunnel_type": "wireguard",
		"tos":         time.Now().UTC().Format(time.RFC3339),
		"model":       "Pixel 9",
		"os_version":  "16.0.0",
		"locale":      "en_US",
	}
	regResp, err := warpPost(client, "/reg", "", regBody)
	if err != nil {
		return nil, fmt.Errorf("warp: register: %w", err)
	}

	deviceID, _ := regResp["id"].(string)
	token, _ := regResp["token"].(string)
	if deviceID == "" || token == "" {
		return nil, fmt.Errorf("warp: register: missing id or token in response: %v", regResp)
	}

	// Config is returned directly in the registration response.
	cfg, _ := regResp["config"].(map[string]any)
	if cfg == nil {
		return nil, fmt.Errorf("warp: register: no config in response: %v", regResp)
	}

	serverPub, endpoint, ip4, ip6 := parseServerConfig(cfg)
	if serverPub == "" || endpoint == "" {
		return nil, fmt.Errorf("warp: register: could not parse server config: %v", cfg)
	}

	return &Credentials{
		DeviceID:        deviceID,
		Token:           token,
		PrivateKey:      priv,
		PublicKey:       pub,
		ServerPublicKey: serverPub,
		Endpoint:        endpoint,
		ClientIP4:       ip4,
		ClientIP6:       ip6,
	}, nil
}

// ── helpers ───────────────────────────────────────────────────────────────────

// generateKeyPair generates a Curve25519 key pair for WireGuard.
// Returns (privateKeyBase64, publicKeyBase64, error).
func generateKeyPair() (priv, pub string, err error) {
	var privBytes [32]byte
	if _, err = rand.Read(privBytes[:]); err != nil {
		return
	}
	// WireGuard key clamping.
	privBytes[0] &= 248
	privBytes[31] &= 127
	privBytes[31] |= 64

	var pubBytes [32]byte
	curve25519.ScalarBaseMult(&pubBytes, &privBytes)

	priv = base64.StdEncoding.EncodeToString(privBytes[:])
	pub = base64.StdEncoding.EncodeToString(pubBytes[:])
	return
}

// warpPost makes a POST request to the WARP API.
func warpPost(client *http.Client, path, token string, body any) (map[string]any, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	url := warpAPIBase + "/" + warpAPIVer + path
	req, err := http.NewRequest("POST", url, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("User-Agent", "1.1.1.1/6.38.9-5641 (Android 16.0.0)")
	req.Header.Set("CF-Client-Version", "a-6.38.9-5641")
	req.Header.Set("Connection", "Keep-Alive")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(raw))
	}

	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	return result, nil
}

// parseServerConfig extracts server pubkey, endpoint and client IPs from the
// config object inside the registration response.
//
// Response shape (API v5641):
//
//	config: {
//	  peers: [ { public_key: "...", endpoint: { v4: "IP:port", v6: "...", host: "..." } } ]
//	  interface: { addresses: { v4: "172.16.0.2", v6: "..." } }
//	}
func parseServerConfig(cfg map[string]any) (serverPub, endpoint, ip4, ip6 string) {
	// Peers array.
	if peers, ok := cfg["peers"].([]any); ok && len(peers) > 0 {
		if peer, ok := peers[0].(map[string]any); ok {
			serverPub, _ = peer["public_key"].(string)
			if ep, ok := peer["endpoint"].(map[string]any); ok {
				// Prefer v4, fall back to host, then v6.
				if v4, ok := ep["v4"].(string); ok && v4 != "" {
					endpoint = v4
				} else if host, ok := ep["host"].(string); ok && host != "" {
					endpoint = host
				} else if v6, ok := ep["v6"].(string); ok {
					endpoint = v6
				}
				// CF API v5641 returns IP without port in v4 field.
				// Ensure port 2408 (standard WARP port) is present.
				if endpoint != "" && !strings.Contains(endpoint, ":") {
					endpoint = endpoint + ":2408"
				} else if strings.HasSuffix(endpoint, ":0") {
					endpoint = strings.TrimSuffix(endpoint, ":0") + ":2408"
				}
			}
		}
	}
	// Client addresses.
	if iface, ok := cfg["interface"].(map[string]any); ok {
		if addrs, ok := iface["addresses"].(map[string]any); ok {
			ip4, _ = addrs["v4"].(string)
			ip6, _ = addrs["v6"].(string)
		}
	}
	// Append /32 if missing.
	if ip4 != "" && !strings.Contains(ip4, "/") {
		ip4 += "/32"
	}
	return
}
