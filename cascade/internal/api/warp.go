// warp.go — HTTP handlers for Cloudflare WARP management.
//
// Routes (all require auth):
//
//	GET  /api/warp         ← current WARP status
//	POST /api/warp/connect    ← enable WARP tunnel
//	POST /api/warp/disconnect ← disable WARP tunnel
//	POST /api/warp/register   ← register device with Cloudflare (one-time setup)
package api

import (
	"github.com/gofiber/fiber/v2"

	"github.com/JohnnyVBut/cascade/internal/warp"
)

// RegisterWarp registers all /api/warp/* routes under the given auth-protected router.
func RegisterWarp(api fiber.Router) {
	g := api.Group("/warp")
	g.Get("", warpStatus)
	g.Post("/connect", warpConnect)
	g.Post("/disconnect", warpDisconnect)
	g.Post("/register", warpRegister)
}

// GET /api/warp
// Returns current WARP installation and connection status.
// Response: { installed, daemon, registered, connected, statusText }
func warpStatus(c *fiber.Ctx) error {
	return c.JSON(warp.Get())
}

// POST /api/warp/connect
// Enables the WARP tunnel (warp-cli connect).
// Returns the updated status after the command.
func warpConnect(c *fiber.Ctx) error {
	if err := warp.Connect(); err != nil {
		return fiber.NewError(fiber.StatusBadGateway, err.Error())
	}
	return c.JSON(warp.Get())
}

// POST /api/warp/disconnect
// Disables the WARP tunnel (warp-cli disconnect).
// Returns the updated status after the command.
func warpDisconnect(c *fiber.Ctx) error {
	if err := warp.Disconnect(); err != nil {
		return fiber.NewError(fiber.StatusBadGateway, err.Error())
	}
	return c.JSON(warp.Get())
}

// POST /api/warp/register
// Registers this device with Cloudflare (warp-cli --accept-tos registration new).
// Only required once after cloudflare-warp package installation.
// Returns the updated status after registration.
func warpRegister(c *fiber.Ctx) error {
	if err := warp.Register(); err != nil {
		return fiber.NewError(fiber.StatusBadGateway, err.Error())
	}
	return c.JSON(warp.Get())
}
