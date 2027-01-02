/* SPDX-License-Identifier: MIT
 *
 * CascadeWG: окно «Подробнее» с полными параметрами сервера (то, что раньше было в правой панели).
 */

package ui

import (
	"github.com/lxn/walk"

	"github.com/amnezia-vpn/amneziawg-windows-client/l18n"
	"github.com/amnezia-vpn/amneziawg-windows-client/manager"
)

func runDetailsDialog(owner walk.Form, tunnel *manager.Tunnel, onEdit func()) {
	if tunnel == nil {
		return
	}
	// Редактирование пересоздаёт туннель, поэтому окно «Подробнее» закрываем до его запуска.
	if showDetailsDialog(owner, tunnel, IsAdmin && onEdit != nil) {
		onEdit()
	}
}

func showDetailsDialog(owner walk.Form, tunnel *manager.Tunnel, canEdit bool) (editRequested bool) {
	dlg, err := walk.NewDialog(owner)
	if err != nil {
		showError(err, owner)
		return false
	}
	defer dlg.Dispose()

	vbl := walk.NewVBoxLayout()
	vbl.SetMargins(walk.Margins{8, 8, 8, 8})
	vbl.SetSpacing(8)
	dlg.SetLayout(vbl)
	dlg.SetTitle(l18n.Sprintf("Подробнее") + ": " + tunnel.Name)
	dlg.SetSize(walk.Size{560, 560})
	dlg.SetMinMaxSize(walk.Size{480, 400}, walk.Size{0, 0})
	if owner != nil {
		dlg.SetIcon(owner.Icon())
	}

	cv, err := NewConfView(dlg)
	if err != nil {
		showError(err, owner)
		return false
	}
	defer cv.Dispose()
	cv.SetTunnel(tunnel)

	for _, text := range []string{
		l18n.Sprintf("Ensure that you obtained the configuration file from a trusted source."),
		l18n.Sprintf("Official Amnezia services are available only at amnezia.org."),
	} {
		info, err := walk.NewLabel(dlg)
		if err != nil {
			showError(err, owner)
			return false
		}
		info.SetText(text)
	}

	buttons, err := walk.NewComposite(dlg)
	if err != nil {
		showError(err, owner)
		return false
	}
	hbl := walk.NewHBoxLayout()
	hbl.SetMargins(walk.Margins{})
	buttons.SetLayout(hbl)
	walk.NewHSpacer(buttons)

	if canEdit {
		editButton, err := walk.NewPushButton(buttons)
		if err != nil {
			showError(err, owner)
			return false
		}
		editButton.SetText(l18n.Sprintf("&Edit"))
		editButton.Clicked().Attach(func() {
			editRequested = true
			dlg.Accept()
		})
	}

	closeButton, err := walk.NewPushButton(buttons)
	if err != nil {
		showError(err, owner)
		return false
	}
	closeButton.SetText(l18n.Sprintf("Закрыть"))
	closeButton.Clicked().Attach(dlg.Cancel)
	dlg.SetDefaultButton(closeButton)
	dlg.SetCancelButton(closeButton)

	dlg.Run()
	return editRequested
}
