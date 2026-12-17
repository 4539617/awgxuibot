// warp.go — HTTP handlers for Cloudflare WARP management.
//
// Routes (all require auth):
//
//	GET  /api/warp          ← current status (configured, running, endpoint, clientIP)
//	POST /api/warp/setup    ← register with Cloudflare WARP API, store WG credentials
//	POST /api/warp/enable   ← bring warp0 interface up, install ip rules
//	POST /api/warp/disable  ← bring warp0 interface down, remove ip rules
//	POST /api/warp/remove   ← disable + delete stored credentials
package api

import (
	"github.com/gofiber/fiber/v2"

	"github.com/JohnnyVBut/cascade/internal/warp"
)

// RegisterWarp registers all /api/warp/* routes under the given auth-protected router.
func RegisterWarp(api fiber.Router) {
	g := api.Group("/warp")
	g.Get("",                    warpStatus)
	g.Post("/setup",             warpSetup)
	g.Post("/enable",            warpEnable)
	g.Post("/disable",           warpDisable)
	g.Post("/remove",            warpRemove)
	g.Post("/routing/enable",    warpRoutingEnable)
	g.Post("/routing/disable",   warpRoutingDisable)
}

// GET /api/warp
// Returns current WARP state.
// Response: { configured, running, endpoint, clientIP, publicKey }
func warpStatus(c *fiber.Ctx) error {
	return c.JSON(warp.GetStatus())
}

// POST /api/warp/setup
// Calls the Cloudflare WARP registration API, generates a WireGuard key pair,
// stores credentials in the database. Does NOT start the interface.
// Response: updated status.
func warpSetup(c *fiber.Ctx) error {
	s, err := warp.Setup()
	if err != nil {
		return fiber.NewError(fiber.StatusBadGateway, err.Error())
	}
	return c.JSON(s)
}

// POST /api/warp/enable
// Writes wg-quick config and brings warp0 up with selective ip rule/route.
// Response: updated status.
func warpEnable(c *fiber.Ctx) error {
	s, err := warp.Enable()
	if err != nil {
		return fiber.NewError(fiber.StatusInternalServerError, err.Error())
	}
	return c.JSON(s)
}

// POST /api/warp/disable
// Brings warp0 down and removes ip rules.
// Response: updated status.
func warpDisable(c *fiber.Ctx) error {
	s, err := warp.Disable()
	if err != nil {
		return fiber.NewError(fiber.StatusInternalServerError, err.Error())
	}
	return c.JSON(s)
}

// POST /api/warp/remove
// Disables WARP and deletes stored credentials.
// A subsequent /setup call will register a fresh device.
func warpRemove(c *fiber.Ctx) error {
	if err := warp.Remove(); err != nil {
		return fiber.NewError(fiber.StatusInternalServerError, err.Error())
	}
	return c.JSON(warp.GetStatus())
}

// POST /api/warp/routing/enable
// Installs iptables FORWARD MARK rules for all active AWG/WG tunnel interfaces
// so that client traffic is routed through warp0 → Cloudflare.
func warpRoutingEnable(c *fiber.Ctx) error {
	s, err := warp.EnableRouting()
	if err != nil {
		return fiber.NewError(fiber.StatusBadRequest, err.Error())
	}
	return c.JSON(s)
}

// POST /api/warp/routing/disable
// Removes all iptables FORWARD MARK rules added by EnableRouting.
func warpRoutingDisable(c *fiber.Ctx) error {
	s, err := warp.DisableRouting()
	if err != nil {
		return fiber.NewError(fiber.StatusInternalServerError, err.Error())
	}
	return c.JSON(s)
}
