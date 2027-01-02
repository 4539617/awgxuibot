/* SPDX-License-Identifier: MIT
 *
 * CascadeWG: диалог «Серверы из бота» — вход по ссылке из Telegram-бота или обновление списка серверов.
 */

package ui

import (
	"strings"

	"github.com/lxn/walk"

	"github.com/amnezia-vpn/amneziawg-windows-client/botsync"
	"github.com/amnezia-vpn/amneziawg-windows-client/l18n"
	"github.com/amnezia-vpn/amneziawg-windows-client/manager"
)

// onBotServers спрашивает ссылку входа (или пустую строку для обновления) и синхронизирует серверы.
func (tp *TunnelsPage) onBotServers() {
	link, ok := runBotDialog(tp.Form())
	if !ok {
		return
	}
	go func() {
		syncedMsgBox := func(title, message string, flags walk.MsgBoxStyle) {
			tp.Synchronize(func() {
				walk.MsgBox(tp.Form(), title, message, flags)
			})
		}

		var (
			res botsync.Result
			err error
		)
		if link == "" {
			res, err = botsync.Refresh()
		} else {
			res, err = botsync.Activate(link)
		}
		if err != nil {
			syncedMsgBox(l18n.Sprintf("Error"), l18n.Sprintf("Не удалось получить серверы из бота: %v", err), walk.MsgBoxIconWarning)
			return
		}

		// Если VPN ещё не включён — включаем первый сервер из списка бота;
		// дальше при потере связи приложение само перейдёт на следующий.
		global, _ := manager.IPCClientGlobalState()
		if global == manager.TunnelStopped {
			for _, e := range res.Entries {
				t := manager.Tunnel{Name: e.Name}
				if _, err := t.State(); err == nil {
					t.Start()
					break
				}
			}
		}

		flags := walk.MsgBoxIconInformation
		if res.Failed > 0 {
			flags = walk.MsgBoxIconWarning
		}
		syncedMsgBox("CascadeWG", l18n.Sprintf("Серверов получено: %d, недоступно: %d", res.Synced, res.Failed), flags)
	}()
}

func runBotDialog(owner walk.Form) (link string, ok bool) {
	dlg, err := walk.NewDialog(owner)
	if err != nil {
		showError(err, owner)
		return
	}
	defer dlg.Dispose()

	vbl := walk.NewVBoxLayout()
	vbl.SetMargins(walk.Margins{12, 12, 12, 12})
	vbl.SetSpacing(8)
	dlg.SetLayout(vbl)
	dlg.SetTitle(l18n.Sprintf("Серверы из бота"))
	dlg.SetMinMaxSize(walk.Size{500, 0}, walk.Size{0, 0})
	if owner != nil {
		dlg.SetIcon(owner.Icon())
	}

	msg := l18n.Sprintf("Вставьте строку входа из бота (кнопка «Код входа в приложение»).")
	if botsync.IsLoggedIn() {
		msg = l18n.Sprintf("Вход уже выполнен. Оставьте поле пустым, чтобы обновить список серверов, или вставьте новую строку входа.")
	}
	label, err := walk.NewTextLabel(dlg)
	if err != nil {
		showError(err, owner)
		return
	}
	label.SetText(msg)

	edit, err := walk.NewLineEdit(dlg)
	if err != nil {
		showError(err, owner)
		return
	}
	edit.SetCueBanner("http://host:8088/a/КОД")

	buttons, err := walk.NewComposite(dlg)
	if err != nil {
		showError(err, owner)
		return
	}
	hbl := walk.NewHBoxLayout()
	hbl.SetMargins(walk.Margins{})
	buttons.SetLayout(hbl)
	walk.NewHSpacer(buttons)

	connect, err := walk.NewPushButton(buttons)
	if err != nil {
		showError(err, owner)
		return
	}
	connect.SetText(l18n.Sprintf("&Подключить"))
	connect.Clicked().Attach(func() {
		text := strings.TrimSpace(edit.Text())
		if text != "" && !botsync.IsBotLink(text) {
			showWarningCustom(dlg, l18n.Sprintf("Неверная строка"), l18n.Sprintf("Ожидается http(s)://хост:порт/a/КОД"))
			return
		}
		if text == "" && !botsync.IsLoggedIn() {
			showWarningCustom(dlg, l18n.Sprintf("Неверная строка"), l18n.Sprintf("Вставьте строку входа из бота."))
			return
		}
		link = text
		dlg.Accept()
	})

	cancel, err := walk.NewPushButton(buttons)
	if err != nil {
		showError(err, owner)
		return
	}
	cancel.SetText(l18n.Sprintf("Cancel"))
	cancel.Clicked().Attach(dlg.Cancel)

	dlg.SetDefaultButton(connect)
	dlg.SetCancelButton(cancel)
	edit.SetFocus()

	ok = dlg.Run() == walk.DlgCmdOK
	return
}
