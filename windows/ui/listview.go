/* SPDX-License-Identifier: MIT
 *
 * Copyright (C) 2019-2022 WireGuard LLC. All Rights Reserved.
 */

package ui

import (
	"sort"
	"sync/atomic"
	"time"

	"github.com/lxn/win"

	"github.com/amnezia-vpn/amneziawg-windows-client/l18n"
	"github.com/amnezia-vpn/amneziawg-windows-client/manager"
	"github.com/amnezia-vpn/amneziawg-windows/v3/conf"

	"github.com/lxn/walk"
)

// ListModel is a struct to store the currently known tunnels to the GUI, suitable as a model for a walk.TableView.
type ListModel struct {
	walk.TableModelBase
	walk.SorterBase

	tunnels           []manager.Tunnel
	lastObservedState map[manager.Tunnel]manager.TunnelState
	speeds            map[string]string
}

var cachedListViewIconsForWidthAndState = make(map[widthAndState]*walk.Bitmap)

func (t *ListModel) RowCount() int {
	return len(t.tunnels)
}

func (t *ListModel) Value(row, col int) any {
	if row < 0 || row >= len(t.tunnels) {
		return ""
	}
	switch col {
	case 0:
		return t.tunnels[row].Name
	case 1:
		if info, ok := cachedCountry(t.tunnels[row].Name); ok {
			return info.Name
		}
		return ""
	case 2:
		if t.stateOf(row) == manager.TunnelStarted {
			return l18n.Sprintf("Подключен")
		}
		return ""
	case 3:
		return t.speeds[t.tunnels[row].Name]
	case 4:
		return detailsLinkText()
	}
	return ""
}

// stateOf возвращает последнее известное состояние туннеля, при необходимости запрашивая его у службы.
func (t *ListModel) stateOf(row int) manager.TunnelState {
	tunnel := t.tunnels[row]
	if state, ok := t.lastObservedState[tunnel]; ok {
		return state
	}
	state, err := tunnel.State()
	if err != nil {
		return manager.TunnelUnknown
	}
	t.lastObservedState[tunnel] = state
	return state
}

func (t *ListModel) Sort(col int, order walk.SortOrder) error {
	sort.SliceStable(t.tunnels, func(i, j int) bool {
		return conf.TunnelNameIsLess(t.tunnels[i].Name, t.tunnels[j].Name)
	})

	return t.SorterBase.Sort(col, order)
}

type ListView struct {
	*walk.TableView

	model *ListModel

	tunnelChangedCB        *manager.TunnelChangeCallback
	tunnelsChangedCB       *manager.TunnelsChangeCallback
	tunnelsUpdateSuspended int32

	onDetails func(tunnel *manager.Tunnel)
	onCountry func()

	done     chan struct{}
	sampling bool
}

func NewListView(parent walk.Container) (*ListView, error) {
	var disposables walk.Disposables
	defer disposables.Treat()

	tv, err := walk.NewTableView(parent)
	if err != nil {
		return nil, err
	}
	disposables.Add(tv)

	tv.SetDoubleBuffering(true)

	model := new(ListModel)
	model.lastObservedState = make(map[manager.Tunnel]manager.TunnelState)
	model.speeds = make(map[string]string)
	tv.SetModel(model)
	tv.SetLastColumnStretched(true)
	tv.SetHeaderHidden(true)
	tv.SetIgnoreNowhere(true)
	tv.SetScrollbarOrientation(walk.Vertical)
	tv.SetGridlines(false)
	tv.Columns().Add(walk.NewTableViewColumn())
	tv.Columns().Add(walk.NewTableViewColumn())
	statusColumn := walk.NewTableViewColumn()
	statusColumn.SetAlignment(walk.AlignFar)
	tv.Columns().Add(statusColumn)
	speedColumn := walk.NewTableViewColumn()
	speedColumn.SetAlignment(walk.AlignFar)
	tv.Columns().Add(speedColumn)
	detailsColumn := walk.NewTableViewColumn()
	detailsColumn.SetAlignment(walk.AlignFar)
	tv.Columns().Add(detailsColumn)
	applyDarkListColors(tv)

	tunnelsView := &ListView{
		TableView: tv,
		model:     model,
	}
	tv.SetCellStyler(tunnelsView)
	tv.SizeChanged().Attach(tunnelsView.fitColumns)
	tv.MouseDown().Attach(tunnelsView.onMouseDown)

	disposables.Spare()

	tunnelsView.done = make(chan struct{})
	go tunnelsView.trackSpeeds(tunnelsView.done)

	tunnelsView.tunnelChangedCB = manager.IPCClientRegisterTunnelChange(tunnelsView.onTunnelChange)
	tunnelsView.tunnelsChangedCB = manager.IPCClientRegisterTunnelsChange(tunnelsView.onTunnelsChange)

	return tunnelsView, nil
}

func (tv *ListView) Dispose() {
	if tv.done != nil {
		close(tv.done)
		tv.done = nil
	}
	if tv.tunnelChangedCB != nil {
		tv.tunnelChangedCB.Unregister()
		tv.tunnelChangedCB = nil
	}
	if tv.tunnelsChangedCB != nil {
		tv.tunnelsChangedCB.Unregister()
		tv.tunnelsChangedCB = nil
	}
	tv.TableView.Dispose()
}

func (tv *ListView) CurrentTunnel() *manager.Tunnel {
	idx := tv.CurrentIndex()
	if idx == -1 {
		return nil
	}

	return &tv.model.tunnels[idx]
}

var dummyBitmap *walk.Bitmap

func (tv *ListView) StyleCell(style *walk.CellStyle) {
	row := style.Row()
	if row < 0 || row >= len(tv.model.tunnels) {
		return
	}
	style.BackgroundColor = colorBackground
	style.TextColor = colorText
	if row == tv.CurrentIndex() {
		style.BackgroundColor = colorSelection
	}
	if style.Col() == 1 {
		style.TextColor = colorDim
		if info, ok := cachedCountry(tv.model.tunnels[row].Name); ok {
			dpi := tv.DPI()
			if bmp := flagBitmap(info.Code, tv.IntFrom96DPI(16), dpi); bmp != nil {
				style.Image = bmp
			}
		}
		return
	}
	if style.Col() == 2 {
		style.TextColor = colorConnected
		return
	}
	if style.Col() == 3 {
		style.TextColor = colorDim
		return
	}
	if style.Col() == 4 {
		style.TextColor = colorLink
		if font := detailsLinkFont(); font != nil {
			style.Font = font
		}
		return
	}
	tunnel := &tv.model.tunnels[row]

	var state manager.TunnelState
	var ok bool
	state, ok = tv.model.lastObservedState[tv.model.tunnels[row]]
	if !ok {
		var err error
		state, err = tunnel.State()
		if err != nil {
			return
		}
		tv.model.lastObservedState[tv.model.tunnels[row]] = state
	}

	icon, err := iconForState(state, 14)
	if err != nil {
		return
	}
	margin := tv.IntFrom96DPI(1)
	bitmapWidth := tv.IntFrom96DPI(16)

	if win.IsAppThemed() {
		cacheKey := widthAndState{bitmapWidth, state}
		if cacheValue, ok := cachedListViewIconsForWidthAndState[cacheKey]; ok {
			style.Image = cacheValue
			return
		}
		bitmap, err := walk.NewBitmapWithTransparentPixelsForDPI(walk.Size{bitmapWidth, bitmapWidth}, tv.DPI())
		if err != nil {
			return
		}
		canvas, err := walk.NewCanvasFromImage(bitmap)
		if err != nil {
			return
		}
		bounds := walk.Rectangle{X: margin, Y: margin, Height: bitmapWidth - 2*margin, Width: bitmapWidth - 2*margin}
		err = canvas.DrawImageStretchedPixels(icon, bounds)
		canvas.Dispose()
		if err != nil {
			return
		}
		cachedListViewIconsForWidthAndState[cacheKey] = bitmap
		style.Image = bitmap
	} else {
		if dummyBitmap == nil {
			dummyBitmap, _ = walk.NewBitmapForDPI(tv.SizeFrom96DPI(walk.Size{}), 96)
		}
		style.Image = dummyBitmap
		canvas := style.Canvas()
		if canvas == nil {
			return
		}
		bounds := style.BoundsPixels()
		bounds.Width = bitmapWidth - 2*margin
		bounds.X = (bounds.Height - bounds.Width) / 2
		bounds.Height = bounds.Width
		bounds.Y += bounds.X
		canvas.DrawImageStretchedPixels(icon, bounds)
	}
}

func (tv *ListView) onTunnelChange(tunnel *manager.Tunnel, state, globalState manager.TunnelState, err error) {
	tv.Synchronize(func() {
		idx := -1
		for i := range tv.model.tunnels {
			if tv.model.tunnels[i].Name == tunnel.Name {
				idx = i
				break
			}
		}

		if idx != -1 {
			tv.model.lastObservedState[tv.model.tunnels[idx]] = state
			if state != manager.TunnelStarted {
				delete(tv.model.speeds, tunnel.Name)
			}
			tv.model.PublishRowChanged(idx)
			return
		}
	})
}

func (tv *ListView) onTunnelsChange() {
	if atomic.LoadInt32(&tv.tunnelsUpdateSuspended) == 0 {
		tv.Load(true)
	}
}

func (tv *ListView) SetSuspendTunnelsUpdate(suspend bool) {
	if suspend {
		atomic.AddInt32(&tv.tunnelsUpdateSuspended, 1)
	} else {
		atomic.AddInt32(&tv.tunnelsUpdateSuspended, -1)
	}
	tv.Load(true)
}

func (tv *ListView) Load(asyncUI bool) {
	tunnels, err := manager.IPCClientTunnels()
	if err != nil {
		return
	}
	doUI := func() {
		newTunnels := make(map[manager.Tunnel]bool, len(tunnels))
		oldTunnels := make(map[manager.Tunnel]bool, len(tv.model.tunnels))
		for _, tunnel := range tunnels {
			newTunnels[tunnel] = true
		}
		for i := len(tv.model.tunnels); i > 0; {
			i--
			tunnel := tv.model.tunnels[i]
			oldTunnels[tunnel] = true
			if !newTunnels[tunnel] {
				tv.model.tunnels = append(tv.model.tunnels[:i], tv.model.tunnels[i+1:]...)
				tv.model.PublishRowsRemoved(i, i) // TODO: Do we have to call that everytime or can we pass a range?
				delete(tv.model.lastObservedState, tunnel)
				delete(tv.model.speeds, tunnel.Name)
			}
		}
		didAdd := false
		firstTunnelName := ""
		for tunnel := range newTunnels {
			if !oldTunnels[tunnel] {
				if len(firstTunnelName) == 0 || !conf.TunnelNameIsLess(firstTunnelName, tunnel.Name) {
					firstTunnelName = tunnel.Name
				}
				tv.model.tunnels = append(tv.model.tunnels, tunnel)
				didAdd = true
			}
		}
		if didAdd {
			for _, tunnel := range tv.model.tunnels {
				tv.resolveCountry(tunnel)
			}
			tv.model.PublishRowsReset()
			tv.model.Sort(tv.model.SortedColumn(), tv.model.SortOrder())
			if len(tv.SelectedIndexes()) == 0 {
				tv.selectTunnel(firstTunnelName)
			}
		}
	}
	if asyncUI {
		tv.Synchronize(doUI)
	} else {
		doUI()
	}
}

func (tv *ListView) selectTunnel(tunnelName string) {
	for i, tunnel := range tv.model.tunnels {
		if tunnel.Name == tunnelName {
			tv.SetCurrentIndex(i)
			break
		}
	}
}

func (tv *ListView) SelectFirstActiveTunnel() {
	tunnels := make([]manager.Tunnel, len(tv.model.tunnels))
	copy(tunnels, tv.model.tunnels)
	go func() {
		for _, tunnel := range tunnels {
			state, err := tunnel.State()
			if err != nil {
				continue
			}
			if state == manager.TunnelStarting || state == manager.TunnelStarted {
				tv.Synchronize(func() {
					tv.selectTunnel(tunnel.Name)
				})
				return
			}
		}
	}()
}


const (
	countryColumnWidth = 150 // в 1/96"
	statusColumnWidth  = 90  // в 1/96"
	speedColumnWidth   = 190 // в 1/96"
	detailsColumnWidth = 90  // в 1/96"
)

func detailsLinkText() string {
	return l18n.Sprintf("Подробнее")
}

var detailsFont *walk.Font

func detailsLinkFont() *walk.Font {
	if detailsFont == nil {
		detailsFont, _ = walk.NewFont("Segoe UI", 9, walk.FontUnderline)
	}
	return detailsFont
}

// fitColumns растягивает колонку имени так, чтобы скорость и «Подробнее» оставались справа.
func (tv *ListView) fitColumns() {
	width := tv.IntTo96DPI(tv.ClientBoundsPixels().Width) - countryColumnWidth - statusColumnWidth - speedColumnWidth - detailsColumnWidth
	if width < 40 {
		width = 40
	}
	tv.Columns().At(0).SetWidth(width)
	tv.Columns().At(1).SetWidth(countryColumnWidth)
	tv.Columns().At(2).SetWidth(statusColumnWidth)
	tv.Columns().At(3).SetWidth(speedColumnWidth)
	tv.Columns().At(4).SetWidth(detailsColumnWidth)
}

// resolveCountry запускает определение страны сервера и обновляет строку, когда она найдена.
func (tv *ListView) resolveCountry(tunnel manager.Tunnel) {
	resolveCountry(tv, tunnel, func() {
		for i := range tv.model.tunnels {
			if tv.model.tunnels[i].Name == tunnel.Name {
				tv.model.PublishRowChanged(i)
				break
			}
		}
		if tv.onCountry != nil {
			tv.onCountry()
		}
	})
}

// trackSpeeds раз в секунду обновляет скорость у подключённых туннелей в списке.
func (tv *ListView) trackSpeeds(done chan struct{}) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	sampler := newSpeedSampler()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
		}

		tv.Synchronize(func() {
			form := tv.Form()
			if tv.sampling || form == nil || !tv.Visible() || !form.Visible() || win.IsIconic(form.Handle()) {
				return
			}
			var started []manager.Tunnel
			for _, tunnel := range tv.model.tunnels {
				if tv.model.lastObservedState[tunnel] == manager.TunnelStarted {
					started = append(started, tunnel)
				}
			}
			tv.sampling = true
			go func() {
				names := make(map[string]bool, len(started))
				speeds := make(map[string]string, len(started))
				for i := range started {
					names[started[i].Name] = true
				}
				sampler.retain(names)
				for i := range started {
					if down, up, ok := sampler.measure(&started[i]); ok {
						speeds[started[i].Name] = formatSpeed(down, up)
					}
				}
				tv.Synchronize(func() {
					tv.sampling = false
					tv.applySpeeds(speeds)
				})
			}()
		})
	}
}

func (tv *ListView) applySpeeds(speeds map[string]string) {
	for i, tunnel := range tv.model.tunnels {
		text := ""
		if tv.model.lastObservedState[tunnel] == manager.TunnelStarted {
			text = speeds[tunnel.Name]
		}
		if tv.model.speeds[tunnel.Name] == text {
			continue
		}
		if text == "" {
			delete(tv.model.speeds, tunnel.Name)
		} else {
			tv.model.speeds[tunnel.Name] = text
		}
		tv.model.PublishRowChanged(i)
	}
}

func (tv *ListView) onMouseDown(x, y int, button walk.MouseButton) {
	if button != walk.LeftButton || tv.onDetails == nil {
		return
	}
	row := tv.IndexAt(x, y)
	if row < 0 || row >= len(tv.model.tunnels) {
		return
	}
	if x < tv.IntFrom96DPI(tv.Columns().At(0).Width()+tv.Columns().At(1).Width()+tv.Columns().At(2).Width()+tv.Columns().At(3).Width()) {
		return
	}
	tv.SetCurrentIndex(row)
	tunnel := tv.model.tunnels[row]
	tv.onDetails(&tunnel)
}

// applyDarkListColors красит фон и текст вложенных системных list view и включает тёмные полосы прокрутки.
func applyDarkListColors(tv *walk.TableView) {
	paint := func(hwnd win.HWND) {
		win.SendMessage(hwnd, win.LVM_SETBKCOLOR, 0, colorRef(colorBackground))
		win.SendMessage(hwnd, win.LVM_SETTEXTBKCOLOR, 0, colorRef(colorBackground))
		win.SendMessage(hwnd, win.LVM_SETTEXTCOLOR, 0, colorRef(colorText))
		setDarkControlTheme(hwnd)
	}
	paint(tv.Handle())
	for child := win.GetWindow(tv.Handle(), win.GW_CHILD); child != 0; child = win.GetWindow(child, win.GW_HWNDNEXT) {
		paint(child)
	}
}
