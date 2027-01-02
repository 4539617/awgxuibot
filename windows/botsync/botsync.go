/* SPDX-License-Identifier: MIT
 *
 * CascadeWG: загрузка списка серверов из Telegram-бота (см. python/app_api.py).
 * По одноразовой ссылке вида http(s)://host:8088/a/КОД получаем токен, затем со всех серверов
 * бота берём по одному конфигу и создаём из них туннели. Список можно обновлять тем же токеном.
 */

package botsync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/amnezia-vpn/amneziawg-windows-client/manager"
	"github.com/amnezia-vpn/amneziawg-windows/v3/conf"
)

// Entry — сервер из бота: id в config.yaml бота, имя туннеля, подпись.
type Entry struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Label string `json:"label"`
}

// Result — итог синхронизации.
type Result struct {
	Synced  int
	Failed  int
	Entries []Entry
}

type stored struct {
	Base    string  `json:"base_url"`
	Token   string  `json:"token"`
	Servers []Entry `json:"servers"`
}

type serverJSON struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Config string `json:"config"`
	Error  string `json:"error"`
}

var (
	linkRe = regexp.MustCompile(`^(https?://\S+?)/a/([A-Za-z0-9]+)/?$`)
	mu     sync.Mutex // сериализует загрузку/применение
)

func storePath() string {
	dir := os.Getenv("LOCALAPPDATA")
	if dir == "" {
		dir, _ = os.UserConfigDir()
	}
	return filepath.Join(dir, "CascadeWG", "botsync.json")
}

func load() (s stored) {
	b, err := os.ReadFile(storePath())
	if err == nil {
		json.Unmarshal(b, &s)
	}
	return
}

func save(s stored) error {
	p := storePath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o600)
}

// IsLoggedIn — выполнен ли вход по коду из бота.
func IsLoggedIn() bool {
	return load().Token != ""
}

// IsBotLink — похожа ли строка на ссылку входа из бота.
func IsBotLink(text string) bool {
	return linkRe.MatchString(strings.TrimSpace(text))
}

// Entries — серверы бота в порядке config.yaml (в этом порядке работает автопереключение).
func Entries() []Entry {
	return load().Servers
}

var httpClient = &http.Client{Timeout: 70 * time.Second} // бот создаёт ключи на всех серверах

func request(method, url, token string, body any) (map[string]json.RawMessage, error) {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var out map[string]json.RawMessage
	json.Unmarshal(data, &out)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg := fmt.Sprintf("HTTP %d", resp.StatusCode)
		var e string
		if raw, ok := out["error"]; ok && json.Unmarshal(raw, &e) == nil && e != "" {
			msg = e
		}
		return nil, errors.New(msg)
	}
	return out, nil
}

// Activate — вход по строке из бота вида http(s)://host:8088/a/ABCD2345.
func Activate(link string) (Result, error) {
	m := linkRe.FindStringSubmatch(strings.TrimSpace(link))
	if m == nil {
		return Result{}, errors.New("Неверная строка. Ожидается http(s)://хост:порт/a/КОД")
	}
	mu.Lock()
	defer mu.Unlock()
	out, err := request("POST", m[1]+"/app/v1/activate", "", map[string]string{"code": m[2]})
	if err != nil {
		return Result{}, err
	}
	var token string
	if err := json.Unmarshal(out["token"], &token); err != nil || token == "" {
		return Result{}, errors.New("сервер не вернул токен")
	}
	servers, err := parseServers(out)
	if err != nil {
		return Result{}, err
	}
	s := load()
	s.Base, s.Token = m[1], token
	if err := save(s); err != nil {
		return Result{}, err
	}
	return apply(servers)
}

// Refresh — обновить список серверов и ключи (новые добавятся, удалённые уберутся).
func Refresh() (Result, error) {
	mu.Lock()
	defer mu.Unlock()
	s := load()
	if s.Base == "" || s.Token == "" {
		return Result{}, errors.New("Сначала войдите по ссылке из бота")
	}
	out, err := request("GET", s.Base+"/app/v1/servers", s.Token, nil)
	if err != nil {
		return Result{}, err
	}
	servers, err := parseServers(out)
	if err != nil {
		return Result{}, err
	}
	return apply(servers)
}

func parseServers(out map[string]json.RawMessage) ([]serverJSON, error) {
	var servers []serverJSON
	if err := json.Unmarshal(out["servers"], &servers); err != nil {
		return nil, errors.New("некорректный ответ сервера")
	}
	return servers, nil
}

var nameCleanRe = regexp.MustCompile(`[^A-Za-z0-9_=+.-]`)

func tunnelName(label, id string, taken map[string]bool) string {
	base := ""
	if words := strings.Fields(label); len(words) > 0 {
		base = nameCleanRe.ReplaceAllString(words[0], "")
	}
	if len(base) > 12 {
		base = base[:12]
	}
	if base == "" {
		base = nameCleanRe.ReplaceAllString(id, "")
		if len(base) > 12 {
			base = base[:12]
		}
	}
	if base == "" {
		base = "srv"
	}
	name := base
	for n := 2; taken[strings.ToLower(name)] || !conf.TunnelNameIsValid(name); n++ {
		name = fmt.Sprintf("%s-%d", base, n)
	}
	return name
}

func apply(servers []serverJSON) (Result, error) {
	tunnels, err := manager.IPCClientTunnels()
	if err != nil {
		return Result{}, err
	}
	existing := make(map[string]manager.Tunnel, len(tunnels))
	taken := make(map[string]bool, len(tunnels))
	for _, t := range tunnels {
		existing[strings.ToLower(t.Name)] = t
		taken[strings.ToLower(t.Name)] = true
	}

	st := load()
	old := make(map[string]Entry, len(st.Servers))
	for _, e := range st.Servers {
		old[e.ID] = e
	}

	var res Result
	seen := make(map[string]bool, len(servers))
	for _, s := range servers {
		seen[s.ID] = true
		label := s.Label
		if label == "" {
			label = s.ID
		}
		prev, hadPrev := old[s.ID]
		var name string
		if hadPrev {
			name = prev.Name
		} else {
			name = tunnelName(label, s.ID, taken)
			taken[strings.ToLower(name)] = true
		}
		t, tunnelExists := existing[strings.ToLower(name)]

		if s.Config == "" {
			// сервер недоступен: оставляем прежний туннель, если он есть
			res.Failed++
			if hadPrev && tunnelExists {
				res.Entries = append(res.Entries, Entry{ID: s.ID, Name: name, Label: label})
			}
			continue
		}
		cfg, err := conf.FromWgQuickWithUnknownEncoding(s.Config, name)
		if err != nil {
			res.Failed++
			continue
		}

		if tunnelExists {
			cur, err := t.StoredConfig()
			if err == nil && cur.ToWgQuick() == cfg.ToWgQuick() {
				res.Synced++
				res.Entries = append(res.Entries, Entry{ID: s.ID, Name: name, Label: label})
				continue
			}
			prior, _ := t.State()
			t.Delete()
			t.WaitForStop()
			nt, err := manager.IPCClientNewTunnel(cfg)
			if err != nil {
				res.Failed++
				continue
			}
			if prior == manager.TunnelStarted || prior == manager.TunnelStarting {
				nt.Start()
			}
		} else if _, err := manager.IPCClientNewTunnel(cfg); err != nil {
			res.Failed++
			continue
		}
		res.Synced++
		res.Entries = append(res.Entries, Entry{ID: s.ID, Name: name, Label: label})
	}

	// серверы, которых больше нет в config.yaml бота, — убираем
	for id, e := range old {
		if seen[id] {
			continue
		}
		if t, ok := existing[strings.ToLower(e.Name)]; ok {
			t.Delete()
		}
	}

	st.Servers = res.Entries
	if err := save(st); err != nil {
		return res, err
	}
	return res, nil
}
