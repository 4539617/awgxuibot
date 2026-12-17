// manager.go — lifecycle management for the WARP WireGuard interface.
//
// Creates/removes "warp0" using wg-quick and manages ip rule/route so only
// traffic marked with fwmark 0xCAFE is routed through Cloudflare.
// SSH and AWG listen ports are never affected — the host routing table is
// unchanged; only packets carrying the fwmark use the WARP table.
package warp

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/JohnnyVBut/cascade/internal/db"
	"github.com/JohnnyVBut/cascade/internal/util"
)

const (
	warpConfPath     = "/etc/amnezia/amneziawg/warp0.conf" // awg-quick reads from here
	warpFwMarkHex    = "0xCAFE" // fwmark value used to steer traffic into warp table
	warpRoutingTable = "51820"
)

// Status is returned by GetStatus and serialised to JSON for the API.
type Status struct {
	Configured bool   `json:"configured"` // credentials exist in DB
	Running    bool   `json:"running"`    // warp0 interface is up
	Endpoint   string `json:"endpoint"`   // Cloudflare endpoint in use
	ClientIP   string `json:"clientIP"`   // assigned tunnel IP
	PublicKey  string `json:"publicKey"`  // our WG public key
}

// GetStatus returns the current WARP state without changing anything.
func GetStatus() Status {
	creds, err := loadCreds()
	if err != nil || creds == nil {
		return Status{}
	}
	running := ifaceUp(warpIfaceName)
	return Status{
		Configured: true,
		Running:    running,
		Endpoint:   creds.Endpoint,
		ClientIP:   creds.ClientIP4,
		PublicKey:  creds.PublicKey,
	}
}

// Setup registers with the WARP API and stores credentials.
// Does NOT bring the interface up — call Enable() after.
func Setup() (*Status, error) {
	creds, err := Register()
	if err != nil {
		return nil, fmt.Errorf("warp setup: %w", err)
	}
	if err := saveCreds(creds); err != nil {
		return nil, fmt.Errorf("warp setup: save creds: %w", err)
	}
	log.Printf("warp: registered device %s endpoint %s", creds.DeviceID, creds.Endpoint)
	s := GetStatus()
	return &s, nil
}

// Enable writes the wg-quick config and brings warp0 up.
func Enable() (*Status, error) {
	creds, err := loadCreds()
	if err != nil || creds == nil {
		return nil, fmt.Errorf("warp enable: not configured — call setup first")
	}

	// Write wg-quick config.
	conf := buildConf(creds)
	dir := filepath.Dir(warpConfPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("warp enable: mkdir: %w", err)
	}
	if err := os.WriteFile(warpConfPath, []byte(conf), 0600); err != nil {
		return nil, fmt.Errorf("warp enable: write conf: %w", err)
	}

	// Bring up — if already up, cycle down first.
	// Use awg-quick (AmneziaWG) which reads from /etc/amnezia/amneziawg/.
	// PostUp in the conf handles ip rule/route — no manual addRoutingRules() needed.
	if ifaceUp(warpIfaceName) {
		util.ExecSilent("awg-quick down warp0 2>/dev/null || true") //nolint:errcheck
	}
	if _, err := util.ExecDefault("awg-quick up warp0"); err != nil {
		return nil, fmt.Errorf("warp enable: awg-quick up: %w", err)
	}

	log.Printf("warp: enabled — traffic marked %s will exit via Cloudflare", warpFwMarkHex)
	s := GetStatus()
	return &s, nil
}

// Disable brings warp0 down and removes ip rules/routes.
func Disable() (*Status, error) {
	// Remove ip rules first (idempotent).
	removeRoutingRules()

	if ifaceUp(warpIfaceName) {
		if _, err := util.ExecDefault("awg-quick down warp0"); err != nil {
			return nil, fmt.Errorf("warp disable: awg-quick down: %w", err)
		}
	}

	// Remove conf file.
	os.Remove(warpConfPath) //nolint:errcheck

	log.Printf("warp: disabled")
	s := GetStatus()
	return &s, nil
}

// Remove disables WARP and deletes stored credentials.
func Remove() error {
	_, _ = Disable()
	return deleteCreds()
}

// ── wg-quick config builder ───────────────────────────────────────────────────

func buildConf(c *Credentials) string {
	var sb strings.Builder

	// Use only IPv4 address for simplicity.
	addr := c.ClientIP4
	if addr == "" {
		addr = "172.16.0.2/32"
	}

	// Table = off — we manage routing ourselves via PostUp/PostDown ip rules.
	// awg-quick executes PostUp after bringing the interface up.
	sb.WriteString("[Interface]\n")
	sb.WriteString(fmt.Sprintf("PrivateKey = %s\n", c.PrivateKey))
	sb.WriteString(fmt.Sprintf("Address = %s\n", addr))
	// No DNS line — avoids resolvconf call which is not installed in the container.
	// WARP is used for traffic routing only; the host DNS is unaffected.
	sb.WriteString("Table = off\n")
	sb.WriteString(fmt.Sprintf(
		"PostUp = ip route replace default dev warp0 table %s; ip rule add fwmark %s table %s priority 100 2>/dev/null || true\n",
		warpRoutingTable, warpFwMarkHex, warpRoutingTable))
	sb.WriteString(fmt.Sprintf(
		"PostDown = ip route del default dev warp0 table %s 2>/dev/null || true; ip rule del fwmark %s table %s 2>/dev/null || true\n",
		warpRoutingTable, warpFwMarkHex, warpRoutingTable))
	sb.WriteString("\n")

	sb.WriteString("[Peer]\n")
	sb.WriteString(fmt.Sprintf("PublicKey = %s\n", c.ServerPublicKey))
	sb.WriteString("AllowedIPs = 0.0.0.0/0, ::/0\n")
	sb.WriteString(fmt.Sprintf("Endpoint = %s\n", c.Endpoint))
	sb.WriteString("PersistentKeepalive = 25\n")

	return sb.String()
}

// ── routing helpers ───────────────────────────────────────────────────────────

func addRoutingRules() {
	// Idempotent: check before add.
	util.ExecSilent(fmt.Sprintf( //nolint:errcheck
		"ip route replace default dev warp0 table %s", warpRoutingTable))
	util.ExecSilent(fmt.Sprintf( //nolint:errcheck
		"ip rule add fwmark %s table %s priority 100 2>/dev/null || true", warpFwMarkHex, warpRoutingTable))
}

func removeRoutingRules() {
	util.ExecSilent(fmt.Sprintf( //nolint:errcheck
		"ip route del default dev warp0 table %s 2>/dev/null || true", warpRoutingTable))
	util.ExecSilent(fmt.Sprintf( //nolint:errcheck
		"ip rule del fwmark %s table %s 2>/dev/null || true", warpFwMarkHex, warpRoutingTable))
}

// ── interface probe ───────────────────────────────────────────────────────────

func ifaceUp(name string) bool {
	out, err := util.ExecSilentFast("ip link show " + name + " 2>/dev/null")
	if err != nil {
		return false
	}
	return strings.Contains(out, "UP") || strings.Contains(out, name+":")
}

// ── DB persistence ────────────────────────────────────────────────────────────

func saveCreds(c *Credentials) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = db.DB().Exec(
		`INSERT INTO warp_config(key, value) VALUES('credentials', ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		string(b),
	)
	return err
}

func loadCreds() (*Credentials, error) {
	var raw string
	err := db.DB().QueryRow(
		`SELECT value FROM warp_config WHERE key = 'credentials'`,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Credentials
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func deleteCreds() error {
	_, err := db.DB().Exec(`DELETE FROM warp_config WHERE key = 'credentials'`)
	return err
}
