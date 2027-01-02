/* SPDX-License-Identifier: MIT
 *
 * CascadeWG: автопереключение между серверами бота. Пока включён один из туннелей из бота,
 * раз в несколько секунд проверяем, ходит ли трафик через VPN. Если связи нет несколько проверок
 * подряд — выключаем текущий туннель и включаем следующий (по кругу, в порядке config.yaml).
 * Если прошли по всем серверам и связи нет нигде — обновляем список серверов из бота.
 */

package botsync

import (
	"net/http"
	"sync"
	"time"

	"github.com/amnezia-vpn/amneziawg-windows-client/manager"
)

const (
	probeInterval   = 5 * time.Second  // период проверки
	graceAfterStart = 12 * time.Second // после включения туннеля даём время на handshake
	failsToSwitch   = 3                // столько проверок подряд без связи → переключаемся
	probeTimeout    = 3500 * time.Millisecond
	refreshCooldown = 5 * time.Minute // обновлять список не чаще
)

var probeURLs = []string{
	"http://connectivitycheck.gstatic.com/generate_204",
	"http://cp.cloudflare.com/generate_204",
}

var (
	startOnce     sync.Once
	lastRefreshMu sync.Mutex
	lastRefresh   time.Time
)

// StartFailover запускает фоновые задачи: обновление списка при запуске и автопереключение.
// notify вызывается из фонового потока (например, для баллон-уведомления в трее).
func StartFailover(notify func(msg string)) {
	startOnce.Do(func() {
		go func() {
			time.Sleep(3 * time.Second) // дождаться готовности IPC с менеджером
			refreshQuietly()
		}()
		go loop(notify)
	})
}

// refreshQuietly — обновить список серверов (если выполнен вход), не чаще раза в refreshCooldown.
func refreshQuietly() bool {
	if !IsLoggedIn() {
		return false
	}
	lastRefreshMu.Lock()
	if time.Since(lastRefresh) < refreshCooldown {
		lastRefreshMu.Unlock()
		return false
	}
	lastRefresh = time.Now()
	lastRefreshMu.Unlock()
	_, err := Refresh()
	return err == nil
}

func probe() bool {
	client := &http.Client{
		Timeout: probeTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	for _, u := range probeURLs {
		resp, err := client.Get(u)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 400 {
			return true
		}
	}
	return false
}

func loop(notify func(msg string)) {
	var (
		current       string
		upSince       time.Time
		fails         int
		switchesInRow int
	)
	for {
		time.Sleep(probeInterval)
		entries := Entries()
		if len(entries) < 2 {
			current = ""
			continue
		}
		var active *Entry
		for i := range entries {
			t := manager.Tunnel{Name: entries[i].Name}
			if state, err := t.State(); err == nil && state == manager.TunnelStarted {
				active = &entries[i]
				break
			}
		}
		if active == nil { // пользователь выключил VPN
			current = ""
			continue
		}
		now := time.Now()
		if active.Name != current {
			current, upSince, fails = active.Name, now, 0
		}
		if probe() {
			fails, switchesInRow = 0, 0
			continue
		}
		if now.Sub(upSince) < graceAfterStart {
			continue
		}
		fails++
		if fails < failsToSwitch {
			continue
		}
		fails = 0
		switchesInRow++
		switchToNext(entries, *active, switchesInRow >= len(entries), notify)
		if switchesInRow >= len(entries) {
			switchesInRow = 0
		}
		current = ""
	}
}

func switchToNext(entries []Entry, active Entry, tryRefresh bool, notify func(msg string)) {
	activeTunnel := manager.Tunnel{Name: active.Name}

	// Прошли по всем серверам и связи нет нигде — вероятно, список/ключи устарели.
	// Обновляем список: запрос должен идти мимо VPN, поэтому сначала выключаем туннель.
	if tryRefresh {
		activeTunnel.Stop()
		activeTunnel.WaitForStop()
		if refreshQuietly() {
			for _, e := range Entries() {
				t := manager.Tunnel{Name: e.Name}
				if _, err := t.State(); err == nil {
					t.Start()
					notify("Список серверов обновлён")
					return
				}
			}
			return
		}
	}

	from := 0
	for i := range entries {
		if entries[i].Name == active.Name {
			from = i
		}
	}
	for step := 1; step < len(entries); step++ {
		next := entries[(from+step)%len(entries)]
		nt := manager.Tunnel{Name: next.Name}
		if _, err := nt.State(); err != nil {
			continue // туннеля нет
		}
		activeTunnel.Stop()
		activeTunnel.WaitForStop()
		time.Sleep(500 * time.Millisecond)
		if err := nt.Start(); err == nil {
			notify("Нет связи: " + active.Label + " → " + next.Label)
		}
		return
	}
}
