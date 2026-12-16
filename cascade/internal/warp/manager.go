// Package warp manages the Cloudflare WARP client (warp-cli / warp-svc).
//
// WARP routes all outgoing traffic through Cloudflare's network so that
// external observers see a Cloudflare IP instead of the server's real IP.
//
// Prerequisites (must be installed manually on each VPS before use):
//
//	curl -fsSL https://pkg.cloudflareclient.com/pubkey.gpg | gpg --dearmor -o /usr/share/keyrings/cloudflare-warp-archive-keyring.gpg
//	echo "deb [arch=amd64 signed-by=/usr/share/keyrings/cloudflare-warp-archive-keyring.gpg] https://pkg.cloudflareclient.com/ $(lsb_release -cs) main" | tee /etc/apt/sources.list.d/cloudflare-client.list
//	apt-get update && apt-get install -y cloudflare-warp
//	warp-cli --accept-tos registration new
//
// After installation the daemon (warp-svc) starts automatically.
// Connect/disconnect is then handled via warp-cli connect / disconnect.
package warp

import (
	"os/exec"
	"strings"
	"time"
)

// Status represents the current state of the WARP client.
type Status struct {
	Installed   bool   `json:"installed"`   // warp-cli binary found in PATH
	Daemon      bool   `json:"daemon"`      // warp-svc is running
	Registered  bool   `json:"registered"`  // device is registered with Cloudflare
	Connected   bool   `json:"connected"`   // tunnel is up (traffic flows through WARP)
	StatusText  string `json:"statusText"`  // raw status line from warp-cli status
}

// Get returns the current WARP status without changing anything.
// Always returns a valid Status; errors are reflected via Installed/Connected fields.
func Get() Status {
	// 1. Is warp-cli installed?
	cliPath, err := exec.LookPath("warp-cli")
	if err != nil {
		return Status{Installed: false}
	}
	_ = cliPath

	// 2. Run warp-cli status (5-second timeout).
	// --accept-tos is required to skip the interactive ToS prompt — without it
	// warp-cli blocks waiting for stdin input, which hangs the HTTP handler.
	out, err := runWithTimeout("warp-cli", []string{"--accept-tos", "status"}, 5*time.Second)
	if err != nil {
		// Daemon not running or registration missing — not connected.
		return Status{
			Installed:  true,
			Daemon:     false,
			Registered: false,
			Connected:  false,
			StatusText: strings.TrimSpace(err.Error()),
		}
	}

	text := strings.TrimSpace(out)
	lower := strings.ToLower(text)

	daemon := true // if warp-cli status returns at all, daemon is reachable
	registered := !strings.Contains(lower, "unable to reach") &&
		!strings.Contains(lower, "not registered") &&
		!strings.Contains(lower, "registration missing")
	connected := strings.Contains(lower, "connected") &&
		!strings.Contains(lower, "disconnected")

	return Status{
		Installed:  true,
		Daemon:     daemon,
		Registered: registered,
		Connected:  connected,
		StatusText: text,
	}
}

// Connect enables the WARP tunnel (warp-cli connect).
// Returns an error if warp-cli is not installed or the command fails.
func Connect() error {
	_, err := runWithTimeout("warp-cli", []string{"--accept-tos", "connect"}, 15*time.Second)
	return err
}

// Disconnect disables the WARP tunnel (warp-cli disconnect).
// Returns an error if warp-cli is not installed or the command fails.
func Disconnect() error {
	_, err := runWithTimeout("warp-cli", []string{"--accept-tos", "disconnect"}, 15*time.Second)
	return err
}

// Register registers this device with Cloudflare WARP (warp-cli --accept-tos registration new).
// Only needed once after installation.
func Register() error {
	_, err := runWithTimeout("warp-cli", []string{"--accept-tos", "registration", "new"}, 30*time.Second)
	return err
}

// ── helpers ───────────────────────────────────────────────────────────────────

// runWithTimeout runs a command and returns its combined stdout+stderr output.
// Returns an error if the command fails or the timeout is exceeded.
func runWithTimeout(name string, args []string, timeout time.Duration) (string, error) {
	cmd := exec.Command(name, args...)

	type result struct {
		out string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		b, err := cmd.CombinedOutput()
		ch <- result{string(b), err}
	}()

	select {
	case r := <-ch:
		if r.err != nil {
			// Attach command output to the error message so callers get useful context.
			detail := strings.TrimSpace(r.out)
			if detail == "" {
				return "", r.err
			}
			return "", &execError{msg: detail}
		}
		return r.out, nil
	case <-time.After(timeout):
		if cmd.Process != nil {
			cmd.Process.Kill() //nolint:errcheck
		}
		return "", &execError{msg: name + ": timed out after " + timeout.String()}
	}
}

type execError struct{ msg string }

func (e *execError) Error() string { return e.msg }
