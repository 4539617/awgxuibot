/* SPDX-License-Identifier: MIT
 *
 * CascadeWG: страна сервера (по IP в endpoint туннеля) и её флаг.
 */

package ui

import (
	"embed"
	"encoding/json"
	"image"
	"image/png"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/lxn/walk"

	"github.com/amnezia-vpn/amneziawg-windows-client/manager"
)

//go:embed flags/*.png
var flagFiles embed.FS

type countryInfo struct {
	Code string // ISO 3166-1 alpha-2, в нижнем регистре
	Name string
}

var (
	countryMu      sync.Mutex
	countryByTun   = make(map[string]countryInfo)
	countryPending = make(map[string]bool)
	countryClient  = &http.Client{Timeout: 5 * time.Second}
)

// cachedCountry возвращает уже определённую страну туннеля.
func cachedCountry(tunnelName string) (countryInfo, bool) {
	countryMu.Lock()
	defer countryMu.Unlock()
	info, ok := countryByTun[tunnelName]
	return info, ok
}

// resolveCountry определяет страну туннеля в фоне и вызывает done в потоке UI после успеха.
// Если страна уже известна или определение уже идёт, ничего не делает.
func resolveCountry(owner interface{ Synchronize(func()) }, tunnel manager.Tunnel, done func()) {
	countryMu.Lock()
	if _, ok := countryByTun[tunnel.Name]; ok || countryPending[tunnel.Name] {
		countryMu.Unlock()
		return
	}
	countryPending[tunnel.Name] = true
	countryMu.Unlock()

	go func() {
		info, ok := lookupTunnelCountry(&tunnel)
		countryMu.Lock()
		delete(countryPending, tunnel.Name)
		if ok {
			countryByTun[tunnel.Name] = info
		}
		countryMu.Unlock()
		if ok {
			owner.Synchronize(done)
		}
	}()
}

func lookupTunnelCountry(tunnel *manager.Tunnel) (countryInfo, bool) {
	config, err := tunnel.StoredConfig()
	if err != nil || len(config.Peers) == 0 {
		return countryInfo{}, false
	}
	host := config.Peers[0].Endpoint.Host
	ip := net.ParseIP(host)
	if ip == nil {
		ips, err := net.LookupIP(host)
		if err != nil || len(ips) == 0 {
			return countryInfo{}, false
		}
		ip = ips[0]
	}
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsUnspecified() {
		return countryInfo{}, false
	}
	return fetchCountry(ip.String())
}

func fetchCountry(ip string) (countryInfo, bool) {
	var a struct {
		Status      string `json:"status"`
		Country     string `json:"country"`
		CountryCode string `json:"countryCode"`
	}
	if getJSON("http://ip-api.com/json/"+ip+"?lang=ru&fields=status,country,countryCode", &a) &&
		a.Status == "success" && len(a.CountryCode) == 2 {
		return countryInfo{Code: strings.ToLower(a.CountryCode), Name: a.Country}, true
	}
	var b struct {
		Country string `json:"country"`
	}
	if getJSON("https://ipinfo.io/"+ip+"/json", &b) && len(b.Country) == 2 {
		return countryInfo{Code: strings.ToLower(b.Country), Name: strings.ToUpper(b.Country)}, true
	}
	return countryInfo{}, false
}

func getJSON(url string, v any) bool {
	resp, err := countryClient.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(v) == nil
}

var flagImages = make(map[string]image.Image)

func flagImage(code string) image.Image {
	if img, ok := flagImages[code]; ok {
		return img
	}
	var img image.Image
	if f, err := flagFiles.Open("flags/" + code + ".png"); err == nil {
		img, _ = png.Decode(f)
		f.Close()
	}
	flagImages[code] = img
	return img
}

type flagKey struct {
	code string
	size int
}

var flagBitmaps = make(map[flagKey]*walk.Bitmap)

// flagBitmap возвращает квадратный битмап size×size с флагом страны по центру (для ячейки списка).
func flagBitmap(code string, size, dpi int) *walk.Bitmap {
	key := flagKey{code, size}
	if bmp, ok := flagBitmaps[key]; ok {
		return bmp
	}
	flagBitmaps[key] = nil
	img := flagImage(code)
	if img == nil {
		return nil
	}
	src, err := walk.NewBitmapFromImageForDPI(img, 96)
	if err != nil {
		return nil
	}
	defer src.Dispose()
	bmp, err := walk.NewBitmapWithTransparentPixelsForDPI(walk.Size{Width: size, Height: size}, dpi)
	if err != nil {
		return nil
	}
	canvas, err := walk.NewCanvasFromImage(bmp)
	if err != nil {
		bmp.Dispose()
		return nil
	}
	h := size * 3 / 4
	err = canvas.DrawImageStretchedPixels(src, walk.Rectangle{X: 0, Y: (size - h) / 2, Width: size, Height: h})
	canvas.Dispose()
	if err != nil {
		bmp.Dispose()
		return nil
	}
	flagBitmaps[key] = bmp
	return bmp
}
