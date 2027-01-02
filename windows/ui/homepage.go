/* SPDX-License-Identifier: MIT
 *
 * CascadeWG: вкладка «Главная» — большая кнопка подключения, имя сервера, состояние и скорость.
 * Если серверов нет, по центру показывается кнопка «+ Добавить» (Серверы из бота).
 */

package ui

import (
	"github.com/lxn/walk"

	"github.com/amnezia-vpn/amneziawg-windows-client/l18n"
	"github.com/amnezia-vpn/amneziawg-windows-client/manager"
)

type HomePage struct {
	*walk.TabPage

	tunnels        *TunnelsPage
	panel          *connectPanel
	emptyContainer *walk.Composite
}

func NewHomePage(tunnels *TunnelsPage) (*HomePage, error) {
	var err error
	var disposables walk.Disposables
	defer disposables.Treat()

	hp := &HomePage{tunnels: tunnels}
	if hp.TabPage, err = walk.NewTabPage(); err != nil {
		return nil, err
	}
	disposables.Add(hp)

	hp.SetTitle(l18n.Sprintf("Главная"))
	hp.SetBackground(darkBrush())
	hp.SetLayout(walk.NewVBoxLayout())

	if hp.panel, err = newConnectPanel(hp, tunnels.toggleTunnel, func(tunnel *manager.Tunnel) { tunnels.listView.selectTunnel(tunnel.Name) }); err != nil {
		return nil, err
	}

	if hp.emptyContainer, err = walk.NewComposite(hp); err != nil {
		return nil, err
	}
	hp.emptyContainer.SetVisible(false)
	vlayout := walk.NewVBoxLayout()
	vlayout.SetMargins(walk.Margins{})
	hp.emptyContainer.SetLayout(vlayout)

	walk.NewVSpacer(hp.emptyContainer)
	buttonRow, err := walk.NewComposite(hp.emptyContainer)
	if err != nil {
		return nil, err
	}
	hlayout := walk.NewHBoxLayout()
	hlayout.SetMargins(walk.Margins{})
	buttonRow.SetLayout(hlayout)
	walk.NewHSpacer(buttonRow)
	addButton, err := walk.NewPushButton(buttonRow)
	if err != nil {
		return nil, err
	}
	walk.NewHSpacer(buttonRow)
	walk.NewVSpacer(hp.emptyContainer)
	addButton.SetText("+ " + l18n.Sprintf("Добавить"))
	addButton.SetMinMaxSize(walk.Size{220, 48}, walk.Size{220, 48})
	if font, err := walk.NewFont("Segoe UI Semibold", 12, 0); err == nil {
		addButton.SetFont(font)
	}
	setDarkControlTheme(addButton.Handle())
	addButton.SetVisible(IsAdmin)
	addButton.Clicked().Attach(tunnels.onBotServers)

	disposables.Spare()

	tunnels.listView.ItemCountChanged().Attach(hp.update)
	tunnels.listView.CurrentIndexChanged().Attach(hp.refresh)
	tunnels.listView.model.RowsInserted().Attach(func(from, to int) { hp.refresh() })
	tunnels.listView.model.RowsRemoved().Attach(func(from, to int) { hp.refresh() })
	tunnels.listView.model.RowsReset().Attach(hp.refresh)
	hp.update()
	hp.refresh()

	return hp, nil
}

// refresh синхронизирует выпадающий список серверов и запоминает выбранный в списке сервер.
// Пока какой-то сервер подключён, панель показывает его, а не выбранный.
func (hp *HomePage) refresh() {
	hp.panel.SetTunnels(hp.tunnels.listView.model.tunnels)
	hp.panel.SetPreferred(hp.tunnels.listView.CurrentTunnel())
}

// update показывает либо панель подключения, либо кнопку «+ Добавить», когда серверов нет.
func (hp *HomePage) update() {
	empty := hp.tunnels.listView.model.RowCount() == 0
	if hp.emptyContainer.Visible() == empty {
		return
	}
	hp.SetSuspended(true)
	hp.emptyContainer.SetVisible(empty)
	hp.panel.SetVisible(!empty)
	hp.SetSuspended(false)
}
