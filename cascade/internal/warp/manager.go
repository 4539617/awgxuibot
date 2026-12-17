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
	warpFwMarkHex    = "0xCAFE"                            // fwmark value used to steer traffic into warp table
	warpRoutingTable = "51820"
)

// iptablesBin returns "iptables-legacy" if available, otherwise "iptables".
// On Ubuntu 24+ the default iptables uses nftables backend which may not see
// legacy rules set by the kernel/WireGuard; iptables-legacy uses the x_tables
// kernel module that MARK target requires.
func iptablesBin() string {
	out, err := util.ExecSilentFast("which iptables-legacy 2>/dev/null")
	if err == nil && strings.TrimSpace(out) != "" {
		return "iptables-legacy"
	}
	return "iptables"
}

// Status is returned by GetStatus and serialised to JSON for the API.
type Status struct {
	Configured bool   `json:"configured"` // credentials exist in DB
	Running    bool   `json:"running"`    // warp0 interface is up
	Routing    bool   `json:"routing"`    // iptables FORWARD MARK active for client traffic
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
		Routing:    routingEnabled(),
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

// Remove disables WARP, removes routing rules and deletes stored credentials.
func Remove() error {
	_, _ = DisableRouting()
	_, _ = Disable()
	return deleteCreds()
}

// EnableRouting installs rules so that traffic forwarded from AWG/WireGuard
// tunnel interfaces exits through warp0 → Cloudflare.
//
// Routing chain:
//  1. sysctl net.ipv4.conf.all.src_valid_mark=1  — kernel respects fwmark on
//     forwarded packets when looking up the route table
//  2. iptables mangle FORWARD MARK 0xCAFE        — mark packets from each iface
//  3. ip rule 100 fwmark 0xcafe → table 51820    — already set by wg-quick PostUp
//  4. iptables nat POSTROUTING MASQUERADE on warp0 — NAT so CF sees tunnel IP
func EnableRouting() (*Status, error) {
	if !ifaceUp(warpIfaceName) {
		return nil, fmt.Errorf("warp routing: tunnel is not running — enable WARP first")
	}

	ifaces := activeTunnelIfaces()
	if len(ifaces) == 0 {
		return nil, fmt.Errorf("warp routing: no active AWG/WireGuard interfaces found")
	}

	ipt := iptablesBin()

	// 1. MARK in PREROUTING (not FORWARD) so the kernel sees the mark
	//    when making the forwarding route decision. FORWARD runs after
	//    the routing decision — marks set there are too late for ip rule lookup.
	for _, iface := range ifaces {
		cmd := fmt.Sprintf(
			"%s -t mangle -C PREROUTING -i %s -j MARK --set-mark %s 2>/dev/null || "+
				"%s -t mangle -A PREROUTING -i %s -j MARK --set-mark %s",
			ipt, iface, warpFwMarkHex, ipt, iface, warpFwMarkHex)
		if _, err := util.ExecDefault(cmd); err != nil {
			return nil, fmt.Errorf("warp routing: iptables PREROUTING %s: %w", iface, err)
		}
		log.Printf("warp: routing mark (PREROUTING) enabled for interface %s", iface)
	}

	// 2. MASQUERADE on warp0 so Cloudflare sees our tunnel IP (172.16.0.2),
	//    not the original client IP which CF would reject.
	masqCmd := fmt.Sprintf(
		"%s -t nat -C POSTROUTING -o %s -j MASQUERADE 2>/dev/null || "+
			"%s -t nat -A POSTROUTING -o %s -j MASQUERADE",
		ipt, warpIfaceName, ipt, warpIfaceName)
	if _, err := util.ExecDefault(masqCmd); err != nil {
		return nil, fmt.Errorf("warp routing: iptables MASQUERADE: %w", err)
	}
	log.Printf("warp: MASQUERADE enabled on %s", warpIfaceName)

	if err := saveFlag("routing", "1"); err != nil {
		log.Printf("warp: warning: could not persist routing flag: %v", err)
	}

	s := GetStatus()
	return &s, nil
}

// DisableRouting removes all iptables rules and sysctl set by EnableRouting.
func DisableRouting() (*Status, error) {
	ipt := iptablesBin()

	ifaces := activeTunnelIfaces()
	ifaces = append(ifaces, markedIfacesFromIptables()...)
	ifaces = dedup(ifaces)

	// Remove MARK rules from both PREROUTING and FORWARD (clean up old rules too).
	for _, iface := range ifaces {
		util.ExecSilent(fmt.Sprintf( //nolint:errcheck
			"%s -t mangle -D PREROUTING -i %s -j MARK --set-mark %s 2>/dev/null || true",
			ipt, iface, warpFwMarkHex))
		util.ExecSilent(fmt.Sprintf( //nolint:errcheck
			"%s -t mangle -D FORWARD -i %s -j MARK --set-mark %s 2>/dev/null || true",
			ipt, iface, warpFwMarkHex))
		log.Printf("warp: routing mark disabled for interface %s", iface)
	}

	// Remove MASQUERADE rule.
	masqCmd := fmt.Sprintf(
		"%s -t nat -D POSTROUTING -o %s -j MASQUERADE 2>/dev/null || true",
		ipt, warpIfaceName)
	util.ExecSilent(masqCmd) //nolint:errcheck

	// Restore src_valid_mark to default.
	util.ExecSilent("sysctl -w net.ipv4.conf.all.src_valid_mark=0") //nolint:errcheck

	if err := saveFlag("routing", "0"); err != nil {
		log.Printf("warp: warning: could not persist routing flag: %v", err)
	}

	s := GetStatus()
	return &s, nil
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

func removeRoutingRules() {
	util.ExecSilent(fmt.Sprintf( //nolint:errcheck
		"ip route del default dev warp0 table %s 2>/dev/null || true", warpRoutingTable))
	util.ExecSilent(fmt.Sprintf( //nolint:errcheck
		"ip rule del fwmark %s table %s 2>/dev/null || true", warpFwMarkHex, warpRoutingTable))
}

// activeTunnelIfaces returns names of AWG/WireGuard interfaces currently UP on the host.
// Reads interface IDs from SQLite and checks each with `ip link show`.
func activeTunnelIfaces() []string {
	rows, err := db.DB().Query(`SELECT id FROM interfaces ORDER BY created_at`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var result []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			continue
		}
		if ifaceUp(id) {
			result = append(result, id)
		}
	}
	return result
}

// markedIfacesFromIptables parses `iptables -t mangle -S FORWARD` to find
// interfaces that already have a MARK rule (so we can remove them even if
// they are no longer in DB or currently down).
func markedIfacesFromIptables() []string {
	// Check both PREROUTING (current) and FORWARD (legacy) chains.
	ipt := iptablesBin()
	out, _ := util.ExecSilentFast(ipt + " -t mangle -S PREROUTING 2>/dev/null")
	out2, _ := util.ExecSilentFast(ipt + " -t mangle -S FORWARD 2>/dev/null")
	out += "\n" + out2
	var result []string
	for _, line := range strings.Split(out, "\n") {
		// -A FORWARD -i awg0 -j MARK --set-xmark 0xcafe/0xffffffff
		if !strings.Contains(line, "-j MARK") || !strings.Contains(line, warpFwMarkHex) {
			continue
		}
		parts := strings.Fields(line)
		for i, p := range parts {
			if p == "-i" && i+1 < len(parts) {
				result = append(result, parts[i+1])
			}
		}
	}
	return result
}

// routingEnabled returns true if the routing flag is stored as "1" in DB.
func routingEnabled() bool {
	var val string
	err := db.DB().QueryRow(`SELECT value FROM warp_config WHERE key = 'routing'`).Scan(&val)
	return err == nil && val == "1"
}

// saveFlag stores a simple key/value in warp_config.
func saveFlag(key, value string) error {
	_, err := db.DB().Exec(
		`INSERT INTO warp_config(key, value) VALUES(?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value,
	)
	return err
}

// dedup removes duplicate strings from a slice.
func dedup(ss []string) []string {
	seen := make(map[string]struct{}, len(ss))
	out := ss[:0]
	for _, s := range ss {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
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
