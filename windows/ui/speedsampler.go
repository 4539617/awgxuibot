/* SPDX-License-Identifier: MIT
 *
 * CascadeWG: подсчёт скорости получено/отправлено по приращению счётчиков туннеля.
 */

package ui

import (
	"fmt"
	"time"

	"github.com/amnezia-vpn/amneziawg-windows-client/manager"
)

type speedSample struct {
	rx, tx uint64
	at     time.Time
}

type speedSampler struct {
	last map[string]speedSample
}

func newSpeedSampler() *speedSampler {
	return &speedSampler{last: make(map[string]speedSample)}
}

// measure возвращает скорость (байт/с) получения и отправки. Первый замер после
// подключения даёт нули, настоящие значения появляются со второго.
func (s *speedSampler) measure(tunnel *manager.Tunnel) (down, up float64, ok bool) {
	config, err := tunnel.RuntimeConfig()
	if err != nil {
		delete(s.last, tunnel.Name)
		return 0, 0, false
	}
	var rx, tx uint64
	for _, peer := range config.Peers {
		rx += uint64(peer.RxBytes)
		tx += uint64(peer.TxBytes)
	}
	now := time.Now()
	prev, had := s.last[tunnel.Name]
	s.last[tunnel.Name] = speedSample{rx: rx, tx: tx, at: now}
	if had && rx >= prev.rx && tx >= prev.tx {
		if seconds := now.Sub(prev.at).Seconds(); seconds > 0 {
			down = float64(rx-prev.rx) / seconds
			up = float64(tx-prev.tx) / seconds
		}
	}
	return down, up, true
}

// retain забывает замеры всех туннелей, которых нет в names.
func (s *speedSampler) retain(names map[string]bool) {
	for name := range s.last {
		if !names[name] {
			delete(s.last, name)
		}
	}
}

func (s *speedSampler) reset() {
	s.last = make(map[string]speedSample)
}

func formatRate(bytesPerSecond float64) string {
	switch {
	case bytesPerSecond >= 1024*1024:
		return fmt.Sprintf("%.1f MB/s", bytesPerSecond/(1024*1024))
	case bytesPerSecond >= 1024:
		return fmt.Sprintf("%.1f KB/s", bytesPerSecond/1024)
	}
	return fmt.Sprintf("%.0f B/s", bytesPerSecond)
}

// formatSpeed: «↓ получено     ↑ отправлено».
func formatSpeed(down, up float64) string {
	return "↓ " + formatRate(down) + "     ↑ " + formatRate(up)
}
