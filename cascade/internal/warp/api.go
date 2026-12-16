// Package warp implements Cloudflare WARP via the WARP registration API.
//
// Instead of running warp-cli (which requires a system daemon and breaks SSH),
// we call the Cloudflare WARP REST API directly — the same approach used by
// wgcf and 3x-ui — to obtain WireGuard credentials, then manage a plain
// WireGuard interface (warp0) with ip rule/route for selective routing.
//
// API flow (matches wgcf / 3x-ui implementation):
//
//  1. POST /v0a2158/reg          → register a new device, get device id + token
//  2. POST /v0a2158/reg/:id/keys → upload our WG public key, get WARP endpoint + server pubkey
//  3. Store credentials in SQLite (migration v45)
//  4. Create wg interface "warp0" with wg-quick
//  5. Add ip rule: fwmark 0x1e → table 51820 → default via warp0
//
// References:
//   https://github.com/ViRb3/wgcf
//   https://github.com/MHSanaei/3x-ui (xray/app/proxyman/warp.go)
package warp

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"golang.org/x/crypto/curve25519"
)

const (
	warpAPIBase  = "https://api.cloudflareclient.com/v0a2158"
	warpAPIKey   = "6RVVuyl-HC1BSBjj3Rjr5bLhWVMsTjOG4bGHNF4fBzA=" // public CF client key
	warpFwMark   = 51820  // iptables fwmark value
	warpTable    = 51820  // ip rule table number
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

// Register calls the Cloudflare WARP API, registers a new device and
// returns WireGuard credentials ready to use in a wg-quick config.
func Register() (*Credentials, error) {
	// 1. Generate a fresh WireGuard key pair.
	priv, pub, err := generateKeyPair()
	if err != nil {
		return nil, fmt.Errorf("warp: keygen: %w", err)
	}

	client := &http.Client{Timeout: 30 * time.Second}

	// 2. Register device.
	regBody := map[string]any{
		"key":    pub,
		"tos":    time.Now().UTC().Format(time.RFC3339),
		"type":   "Android",
		"locale": "en_US",
	}
	regResp, err := warpPost(client, "/reg", "", regBody)
	if err != nil {
		return nil, fmt.Errorf("warp: register: %w", err)
	}

	deviceID, _ := regResp["id"].(string)
	token, _ := regResp["token"].(string)
	if deviceID == "" || token == "" {
		return nil, fmt.Errorf("warp: register: missing id or token in response")
	}

	// 3. Upload our public key and get server WireGuard config.
	keyBody := map[string]any{"key": pub}
	keyResp, err := warpPost(client, "/reg/"+deviceID+"/keys", token, keyBody)
	if err != nil {
		return nil, fmt.Errorf("warp: upload key: %w", err)
	}

	// Parse server config from response.
	// Response shape: { config: { peers: [{public_key, endpoint:{host,v4,v6}}], interface: {addresses:{v4,v6}} } }
	cfg, _ := keyResp["config"].(map[string]any)
	if cfg == nil {
		// Some API versions return config at top level.
		cfg = keyResp
	}

	serverPub, endpoint, ip4, ip6 := parseServerConfig(cfg)
	if serverPub == "" || endpoint == "" {
		return nil, fmt.Errorf("warp: upload key: could not parse server config: %v", keyResp)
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

	req, err := http.NewRequest("POST", warpAPIBase+path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "okhttp/3.12.1")
	req.Header.Set("CF-Client-Version", "a-6.3-2158")
	// Use the shared CF API key when no device token available yet.
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	} else {
		req.Header.Set("X-Auth-Key", warpAPIKey)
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
// config object returned by the WARP key-upload endpoint.
func parseServerConfig(cfg map[string]any) (serverPub, endpoint, ip4, ip6 string) {
	// Peers array.
	if peers, ok := cfg["peers"].([]any); ok && len(peers) > 0 {
		if peer, ok := peers[0].(map[string]any); ok {
			serverPub, _ = peer["public_key"].(string)
			if ep, ok := peer["endpoint"].(map[string]any); ok {
				// Prefer IPv4 host.
				if v4, ok := ep["v4"].(string); ok && v4 != "" {
					endpoint = v4
				} else if host, ok := ep["host"].(string); ok {
					endpoint = host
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
	if ip4 != "" && len(ip4) > 0 {
		found := false
		for _, c := range ip4 {
			if c == '/' {
				found = true
				break
			}
		}
		if !found {
			ip4 += "/32"
		}
	}
	return
}
