/* SPDX-License-Identifier: MIT
 *
 * CascadeWG: большая круглая кнопка «Подключить / Остановить» со статусом сервера.
 * Показывает активное (подключённое) соединение; если подключённых нет — выбранный сервер.
 */

package ui

import (
	"time"

	"github.com/lxn/walk"
	"github.com/lxn/win"

	"github.com/amnezia-vpn/amneziawg-windows-client/l18n"
	"github.com/amnezia-vpn/amneziawg-windows-client/manager"
)

const connectButtonSize = 220

type connectPanel struct {
	*walk.Composite

	speedLabel  *walk.Label
	button      *walk.CustomWidget
	nameBox     *walk.ComboBox
	statusImage *walk.ImageView
	statusLabel *walk.Label
	flagImage   *walk.ImageView
	countryName *walk.Label

	onClick  func(tunnel *manager.Tunnel)
	onSelect func(tunnel *manager.Tunnel)

	tunnels     []manager.Tunnel
	states      map[string]manager.TunnelState
	preferred   string
	updating    bool
	tunnel      *manager.Tunnel
	state       manager.TunnelState
	globalState manager.TunnelState
	changedCB   *manager.TunnelChangeCallback
	done        chan struct{}
}

func newConnectPanel(parent walk.Container, onClick, onSelect func(tunnel *manager.Tunnel)) (*connectPanel, error) {
	var err error
	var disposables walk.Disposables
	defer disposables.Treat()

	cp := &connectPanel{
		onClick:     onClick,
		onSelect:    onSelect,
		states:      make(map[string]manager.TunnelState),
		state:       manager.TunnelUnknown,
		globalState: manager.TunnelUnknown,
	}

	if cp.Composite, err = walk.NewComposite(parent); err != nil {
		return nil, err
	}
	disposables.Add(cp.Composite)
	vlayout := walk.NewVBoxLayout()
	vlayout.SetMargins(walk.Margins{})
	vlayout.SetSpacing(10)
	cp.SetLayout(vlayout)

	walk.NewVSpacer(cp)

	if cp.speedLabel, err = walk.NewLabel(cp); err != nil {
		return nil, err
	}
	cp.speedLabel.SetTextAlignment(walk.AlignCenter)
	cp.speedLabel.SetTextColor(colorText)
	if font, err := walk.NewFont("Segoe UI Semibold", 12, 0); err == nil {
		cp.speedLabel.SetFont(font)
	}

	buttonRow, err := walk.NewComposite(cp)
	if err != nil {
		return nil, err
	}
	hlayout := walk.NewHBoxLayout()
	hlayout.SetMargins(walk.Margins{})
	buttonRow.SetLayout(hlayout)
	walk.NewHSpacer(buttonRow)
	if cp.button, err = walk.NewCustomWidgetPixels(buttonRow, 0, cp.paint); err != nil {
		return nil, err
	}
	cp.button.SetPaintMode(walk.PaintBuffered)
	cp.button.SetInvalidatesOnResize(true)
	cp.button.SetMinMaxSize(walk.Size{connectButtonSize, connectButtonSize}, walk.Size{connectButtonSize, connectButtonSize})
	cp.button.SetCursor(walk.CursorHand())
	cp.button.MouseDown().Attach(func(x, y int, button walk.MouseButton) {
		if button == walk.LeftButton && cp.enabled() && cp.onClick != nil {
			cp.onClick(cp.tunnel)
		}
	})
	walk.NewHSpacer(buttonRow)

	nameRow, err := walk.NewComposite(cp)
	if err != nil {
		return nil, err
	}
	hlayout = walk.NewHBoxLayout()
	hlayout.SetMargins(walk.Margins{})
	nameRow.SetLayout(hlayout)
	walk.NewHSpacer(nameRow)
	if cp.nameBox, err = walk.NewDropDownBox(nameRow); err != nil {
		return nil, err
	}
	cp.nameBox.SetMinMaxSize(walk.Size{260, 0}, walk.Size{260, 0})
	if font, err := walk.NewFont("Segoe UI Semibold", 13, 0); err == nil {
		cp.nameBox.SetFont(font)
	}
	setDarkComboTheme(cp.nameBox.Handle())
	cp.nameBox.CurrentIndexChanged().Attach(cp.onDropDownChanged)
	walk.NewHSpacer(nameRow)

	statusRow, err := walk.NewComposite(cp)
	if err != nil {
		return nil, err
	}
	hlayout = walk.NewHBoxLayout()
	hlayout.SetMargins(walk.Margins{})
	hlayout.SetSpacing(6)
	statusRow.SetLayout(hlayout)
	walk.NewHSpacer(statusRow)
	if cp.statusImage, err = walk.NewImageView(statusRow); err != nil {
		return nil, err
	}
	cp.statusImage.SetMode(walk.ImageViewModeIdeal)
	if cp.statusLabel, err = walk.NewLabel(statusRow); err != nil {
		return nil, err
	}
	cp.statusLabel.SetTextColor(colorDim)
	walk.NewHSpacer(statusRow)

	countryRow, err := walk.NewComposite(cp)
	if err != nil {
		return nil, err
	}
	hlayout = walk.NewHBoxLayout()
	hlayout.SetMargins(walk.Margins{})
	hlayout.SetSpacing(6)
	countryRow.SetLayout(hlayout)
	walk.NewHSpacer(countryRow)
	if cp.flagImage, err = walk.NewImageView(countryRow); err != nil {
		return nil, err
	}
	cp.flagImage.SetMode(walk.ImageViewModeIdeal)
	if cp.countryName, err = walk.NewLabel(countryRow); err != nil {
		return nil, err
	}
	cp.countryName.SetTextColor(colorDim)
	walk.NewHSpacer(countryRow)

	walk.NewVSpacer(cp)

	cp.changedCB = manager.IPCClientRegisterTunnelChange(cp.onTunnelChanged)
	if globalState, err := manager.IPCClientGlobalState(); err == nil {
		cp.globalState = globalState
	}
	cp.refresh()

	cp.done = make(chan struct{})
	go cp.trackSpeed()

	disposables.Spare()

	return cp, nil
}

func (cp *connectPanel) Dispose() {
	if cp.done != nil {
		close(cp.done)
		cp.done = nil
	}
	if cp.changedCB != nil {
		cp.changedCB.Unregister()
		cp.changedCB = nil
	}
	cp.Composite.Dispose()
}

func (cp *connectPanel) enabled() bool {
	return cp.tunnel != nil &&
		(cp.state == manager.TunnelStarted || cp.state == manager.TunnelStopped) &&
		(cp.globalState == manager.TunnelStarted || cp.globalState == manager.TunnelStopped)
}

func (cp *connectPanel) buttonText() string {
	switch cp.state {
	case manager.TunnelStarted:
		return l18n.Sprintf("Остановить")
	case manager.TunnelStopped:
		return l18n.Sprintf("Подключить")
	case manager.TunnelStarting, manager.TunnelStopping:
		return textForState(cp.state, true)
	}
	return ""
}

func isActiveState(state manager.TunnelState) bool {
	return state == manager.TunnelStarted || state == manager.TunnelStarting || state == manager.TunnelStopping
}

func (cp *connectPanel) activeTunnel() *manager.Tunnel {
	for i := range cp.tunnels {
		if isActiveState(cp.states[cp.tunnels[i].Name]) {
			return &cp.tunnels[i]
		}
	}
	return nil
}

func (cp *connectPanel) onTunnelChanged(tunnel *manager.Tunnel, state, globalState manager.TunnelState, err error) {
	cp.Synchronize(func() {
		cp.globalState = globalState
		if tunnel != nil {
			cp.states[tunnel.Name] = state
		}
		cp.recompute()
	})
}

// SetTunnels обновляет список серверов для выпадающего списка.
func (cp *connectPanel) SetTunnels(tunnels []manager.Tunnel) {
	same := len(tunnels) == len(cp.tunnels)
	for i := 0; same && i < len(tunnels); i++ {
		same = tunnels[i].Name == cp.tunnels[i].Name
	}
	if same {
		return
	}
	cp.tunnels = append([]manager.Tunnel(nil), tunnels...)

	names := make([]string, len(cp.tunnels))
	known := make(map[string]bool, len(cp.tunnels))
	var unknown []manager.Tunnel
	for i, tunnel := range cp.tunnels {
		names[i] = tunnel.Name
		known[tunnel.Name] = true
		if _, ok := cp.states[tunnel.Name]; !ok {
			unknown = append(unknown, tunnel)
		}
	}
	for name := range cp.states {
		if !known[name] {
			delete(cp.states, name)
		}
	}
	cp.updating = true
	cp.nameBox.SetModel(names)
	cp.updating = false
	cp.recompute()

	if len(unknown) == 0 {
		return
	}
	go func() {
		states := make(map[string]manager.TunnelState, len(unknown))
		for i := range unknown {
			state, _ := unknown[i].State()
			states[unknown[i].Name] = state
		}
		globalState, err := manager.IPCClientGlobalState()
		cp.Synchronize(func() {
			for name, state := range states {
				if _, ok := cp.states[name]; !ok {
					cp.states[name] = state
				}
			}
			if err == nil {
				cp.globalState = globalState
			}
			cp.recompute()
		})
	}()
}

// SetPreferred запоминает выбранный сервер; он показывается, пока нет подключённого.
func (cp *connectPanel) SetPreferred(tunnel *manager.Tunnel) {
	if tunnel != nil {
		cp.preferred = tunnel.Name
	}
	cp.recompute()
}

// recompute выбирает, какой сервер показывать: активный, иначе выбранный, иначе первый.
func (cp *connectPanel) recompute() {
	shown := cp.activeTunnel()
	if shown == nil {
		for i := range cp.tunnels {
			if cp.tunnels[i].Name == cp.preferred {
				shown = &cp.tunnels[i]
				break
			}
		}
	}
	if shown == nil && len(cp.tunnels) > 0 {
		shown = &cp.tunnels[0]
	}
	cp.tunnel = shown
	cp.state = manager.TunnelUnknown
	index := -1
	if shown != nil {
		if state, ok := cp.states[shown.Name]; ok {
			cp.state = state
		}
		for i := range cp.tunnels {
			if cp.tunnels[i].Name == shown.Name {
				index = i
				break
			}
		}
	}
	if cp.nameBox.CurrentIndex() != index {
		cp.updating = true
		cp.nameBox.SetCurrentIndex(index)
		cp.updating = false
	}
	cp.refresh()
}

// onDropDownChanged переключает на выбранный в выпадающем списке сервер.
func (cp *connectPanel) onDropDownChanged() {
	index := cp.nameBox.CurrentIndex()
	if cp.updating || index < 0 || index >= len(cp.tunnels) {
		return
	}
	chosen := cp.tunnels[index]
	if cp.tunnel != nil && cp.tunnel.Name == chosen.Name {
		return
	}
	active := cp.activeTunnel()
	if active != nil && cp.globalState != manager.TunnelStarted && cp.globalState != manager.TunnelStopped {
		cp.recompute() // идёт смена состояния — переключаться нельзя
		return
	}
	cp.preferred = chosen.Name
	if cp.onSelect != nil {
		cp.onSelect(&chosen)
	}
	if active != nil {
		// Подключён другой сервер: останавливаем его и подключаем выбранный.
		oldTunnel := *active
		go func() {
			err := oldTunnel.Stop()
			if err == nil {
				err = oldTunnel.WaitForStop()
			}
			if err == nil {
				err = chosen.Start()
			}
			if err != nil {
				cp.Synchronize(func() {
					showErrorCustom(cp.Form(), l18n.Sprintf("Failed to activate tunnel"), err.Error())
				})
			}
		}()
	}
	cp.recompute()
}

func (cp *connectPanel) refresh() {
	if cp.state != manager.TunnelStarted {
		cp.speedLabel.SetText("")
	}
	if icon, err := iconForState(cp.state, 14); err == nil && cp.state != manager.TunnelUnknown {
		cp.statusImage.SetImage(icon)
	} else {
		cp.statusImage.SetImage(nil)
	}
	if cp.state == manager.TunnelUnknown {
		cp.statusLabel.SetText("")
	} else {
		cp.statusLabel.SetText(textForState(cp.state, false))
	}
	cp.button.Invalidate()
	cp.refreshCountry()
}

// refreshCountry показывает страну и флаг показанного сервера, запуская определение при необходимости.
func (cp *connectPanel) refreshCountry() {
	cp.flagImage.SetImage(nil)
	cp.countryName.SetText("")
	if cp.tunnel == nil {
		return
	}
	info, ok := cachedCountry(cp.tunnel.Name)
	if !ok {
		resolveCountry(cp, *cp.tunnel, cp.refreshCountry)
		return
	}
	if bmp := flagBitmap(info.Code, cp.IntFrom96DPI(24), cp.DPI()); bmp != nil {
		cp.flagImage.SetImage(bmp)
	}
	cp.countryName.SetText(info.Name)
}

func (cp *connectPanel) paint(canvas *walk.Canvas, _ walk.Rectangle) error {
	client := cp.button.ClientBoundsPixels()

	bg, err := walk.NewSolidColorBrush(colorBackground)
	if err != nil {
		return err
	}
	defer bg.Dispose()
	if err := canvas.FillRectanglePixels(bg, client); err != nil {
		return err
	}

	ring := walk.RGB(255, 255, 255)
	textColor := colorText
	switch cp.state {
	case manager.TunnelStarted:
		ring = colorConnected
	case manager.TunnelStarting, manager.TunnelStopping:
		ring = colorDim
	}
	if !cp.enabled() {
		textColor = colorDim
	}

	dpiScale := func(v int) int { return cp.button.IntFrom96DPI(v) }
	size := client.Width
	if client.Height < size {
		size = client.Height
	}
	margin := dpiScale(18)
	cx := client.X + client.Width/2
	cy := client.Y + client.Height/2

	drawRing := func(inset, width int, color walk.Color) error {
		r := size/2 - inset
		brush, err := walk.NewSolidColorBrush(color)
		if err != nil {
			return err
		}
		defer brush.Dispose()
		pen, err := walk.NewGeometricPen(walk.PenSolid, width, brush)
		if err != nil {
			return err
		}
		defer pen.Dispose()
		return canvas.DrawEllipsePixels(pen, walk.Rectangle{X: cx - r, Y: cy - r, Width: 2 * r, Height: 2 * r})
	}
	mix := func(c walk.Color, k float64) walk.Color {
		return walk.RGB(
			byte(float64(c.R())*k+float64(colorBackground.R())*(1-k)),
			byte(float64(c.G())*k+float64(colorBackground.G())*(1-k)),
			byte(float64(c.B())*k+float64(colorBackground.B())*(1-k)),
		)
	}
	// Мягкое свечение вокруг кольца.
	for i := 5; i >= 1; i-- {
		if err := drawRing(margin-dpiScale(i*2), dpiScale(3), mix(ring, 0.5/float64(i+1))); err != nil {
			return err
		}
	}
	if err := drawRing(margin, dpiScale(4), ring); err != nil {
		return err
	}

	font, err := walk.NewFont("Segoe UI Semibold", 15, 0)
	if err != nil {
		return err
	}
	defer font.Dispose()
	return canvas.DrawTextPixels(cp.buttonText(), font, textColor, client, walk.TextCenter|walk.TextVCenter|walk.TextSingleLine)
}


// trackSpeed раз в секунду считает скорость по приращению счётчиков получено/отправлено.
func (cp *connectPanel) trackSpeed() {
	done := cp.done
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	sampler := newSpeedSampler()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
		}

		tunnel := cp.tunnel
		if tunnel == nil || cp.state != manager.TunnelStarted ||
			cp.Form() == nil || !cp.Visible() || !cp.Form().Visible() || win.IsIconic(cp.Form().Handle()) {
			sampler.reset()
			continue
		}
		sampler.retain(map[string]bool{tunnel.Name: true})
		down, up, ok := sampler.measure(tunnel)
		if !ok {
			continue
		}

		text := formatSpeed(down, up)
		cp.Synchronize(func() {
			if cp.tunnel != nil && cp.tunnel.Name == tunnel.Name && cp.state == manager.TunnelStarted {
				cp.speedLabel.SetText(text)
			}
		})
	}
}