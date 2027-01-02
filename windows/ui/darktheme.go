/* SPDX-License-Identifier: MIT
 *
 * CascadeWG: тёмная тема окон.
 */

package ui

import (
	"syscall"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

var (
	colorBackground = walk.RGB(10, 10, 12)
	colorSelection  = walk.RGB(38, 38, 44)
	colorText       = walk.RGB(236, 236, 240)
	colorDim        = walk.RGB(140, 140, 152)
	colorAccent     = walk.RGB(251, 178, 106)
	colorLink       = walk.RGB(251, 178, 106)
	colorConnected  = walk.RGB(40, 230, 90)
)

var (
	dwmapi                = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmSetWindowAttr  = dwmapi.NewProc("DwmSetWindowAttribute")
	uxtheme               = windows.NewLazySystemDLL("uxtheme.dll")
	procSetWindowTheme    = uxtheme.NewProc("SetWindowTheme")
	darkBackgroundBrush   walk.Brush
	darkBackgroundBrushOK bool
)

// darkBrush возвращает общую чёрную кисть фона.
func darkBrush() walk.Brush {
	if !darkBackgroundBrushOK {
		if b, err := walk.NewSolidColorBrush(colorBackground); err == nil {
			darkBackgroundBrush = b
		}
		darkBackgroundBrushOK = true
	}
	return darkBackgroundBrush
}

// setDarkTitleBar включает тёмный заголовок окна (Windows 10 1809+ / 11).
func setDarkTitleBar(hwnd win.HWND) {
	value := int32(1)
	for _, attribute := range []uintptr{20, 19} { // DWMWA_USE_IMMERSIVE_DARK_MODE
		procDwmSetWindowAttr.Call(uintptr(hwnd), attribute, uintptr(unsafe.Pointer(&value)), unsafe.Sizeof(value))
	}
}

// setDarkControlTheme включает тёмную тему системного контрола (полосы прокрутки и т.п.).
func setDarkControlTheme(hwnd win.HWND) {
	procSetWindowTheme.Call(uintptr(hwnd), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("DarkMode_Explorer"))), 0)
}

// colorRef переводит walk.Color в COLORREF для сообщений Win32.
func colorRef(c walk.Color) uintptr {
	return uintptr(c)
}

var (
	darkTabs        = map[win.HWND]*walk.TabWidget{}
	darkTabOldProcs = map[win.HWND]uintptr{}
	darkTabCallback = syscall.NewCallback(darkTabProc)
)

const (
	tcmFirst          = 0x1300
	tcmGetItemRect    = tcmFirst + 10
	tcmGetCurSel      = tcmFirst + 11
	tcmAdjustRect     = tcmFirst + 40
	darkTabUnderlineH = 3
)

// darkenTabControl перерисовывает полосу вкладок в тёмной теме (системный контрол рисует светлую рамку).
func darkenTabControl(tabs *walk.TabWidget) {
	// Внутри TabWidget лежит настоящий SysTabControl32 — подменяем его окно.
	var hwnd win.HWND
	for child := win.GetWindow(tabs.Handle(), win.GW_CHILD); child != 0; child = win.GetWindow(child, win.GW_HWNDNEXT) {
		var class [32]uint16
		win.GetClassName(child, &class[0], len(class))
		if windows.UTF16ToString(class[:]) == "SysTabControl32" {
			hwnd = child
			break
		}
	}
	if hwnd == 0 {
		hwnd = tabs.Handle()
	}
	darkTabs[hwnd] = tabs
	darkTabOldProcs[hwnd] = win.SetWindowLongPtr(hwnd, win.GWLP_WNDPROC, darkTabCallback)
}

func darkTabProc(hwnd win.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	old := darkTabOldProcs[hwnd]
	switch msg {
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_PAINT:
		paintDarkTabs(hwnd)
		return 0
	case win.WM_NCDESTROY:
		delete(darkTabs, hwnd)
		delete(darkTabOldProcs, hwnd)
	}
	return win.CallWindowProc(old, hwnd, msg, wParam, lParam)
}

func paintDarkTabs(hwnd win.HWND) {
	var ps win.PAINTSTRUCT
	hdc := win.BeginPaint(hwnd, &ps)
	defer win.EndPaint(hwnd, &ps)

	var client win.RECT
	win.GetClientRect(hwnd, &client)

	// Содержимое страниц не трогаем — закрашиваем только область вне display rect.
	display := client
	win.SendMessage(hwnd, tcmAdjustRect, 0, uintptr(unsafe.Pointer(&display)))
	win.ExcludeClipRect(hdc, display.Left, display.Top, display.Right, display.Bottom)

	bg := createSolidBrush(colorBackground)
	defer win.DeleteObject(win.HGDIOBJ(bg))
	fillRect(hdc, &client, bg)

	tabs := darkTabs[hwnd]
	if tabs == nil {
		return
	}
	if font := win.SendMessage(hwnd, win.WM_GETFONT, 0, 0); font != 0 {
		defer win.SelectObject(hdc, win.SelectObject(hdc, win.HGDIOBJ(font)))
	}
	win.SetBkMode(hdc, win.TRANSPARENT)

	current := int(int32(win.SendMessage(hwnd, tcmGetCurSel, 0, 0)))
	accent := createSolidBrush(colorAccent)
	defer win.DeleteObject(win.HGDIOBJ(accent))

	for i := 0; i < tabs.Pages().Len(); i++ {
		var rect win.RECT
		if win.SendMessage(hwnd, tcmGetItemRect, uintptr(i), uintptr(unsafe.Pointer(&rect))) == 0 {
			continue
		}
		text := tabs.Pages().At(i).Title()
		if i == current {
			win.SetTextColor(hdc, win.COLORREF(colorText))
		} else {
			win.SetTextColor(hdc, win.COLORREF(colorDim))
		}
		textRect := rect
		utf16Text, _ := syscall.UTF16FromString(text)
		win.DrawTextEx(hdc, &utf16Text[0], int32(len(utf16Text)-1), &textRect, win.DT_CENTER|win.DT_VCENTER|win.DT_SINGLELINE, nil)
		if i == current {
			underline := win.RECT{Left: rect.Left + 4, Top: rect.Bottom - darkTabUnderlineH, Right: rect.Right - 4, Bottom: rect.Bottom}
			fillRect(hdc, &underline, accent)
		}
	}
}

var (
	procCreateSolidBrush = windows.NewLazySystemDLL("gdi32.dll").NewProc("CreateSolidBrush")
	procFillRect         = windows.NewLazySystemDLL("user32.dll").NewProc("FillRect")
)

func createSolidBrush(c walk.Color) win.HBRUSH {
	ret, _, _ := procCreateSolidBrush.Call(uintptr(c))
	return win.HBRUSH(ret)
}

func fillRect(hdc win.HDC, rect *win.RECT, brush win.HBRUSH) {
	procFillRect.Call(uintptr(hdc), uintptr(unsafe.Pointer(rect)), uintptr(brush))
}

var (
	darkToolbars        = map[win.HWND]win.HWND{} // контейнер -> панель инструментов
	darkToolbarOldProcs = map[win.HWND]uintptr{}
	darkToolbarCallback = syscall.NewCallback(darkToolbarProc)
)

type nmHdr struct {
	HwndFrom uintptr
	IDFrom   uintptr
	Code     uint32
}

type nmTBCustomDraw struct {
	Hdr                nmHdr
	DrawStage          uint32
	Hdc                uintptr
	Rc                 win.RECT
	ItemSpec           uintptr
	ItemState          uint32
	ItemlParam         uintptr
	HbrMonoDither      uintptr
	HbrLines           uintptr
	HpenLines          uintptr
	ClrText            uint32
	ClrMark            uint32
	ClrTextHighlight   uint32
	ClrBtnHighlight    uint32
	ClrBtnShadow       uint32
	NStringBkMode      int32
	NHLStringBkMode    int32
	IListGap           int32
}

// darkenToolBar красит текст кнопок панели инструментов светлым (панель шлёт NM_CUSTOMDRAW родителю).
func darkenToolBar(container win.HWND, toolbar win.HWND) {
	darkToolbars[container] = toolbar
	darkToolbarOldProcs[container] = win.SetWindowLongPtr(container, win.GWLP_WNDPROC, darkToolbarCallback)
}

func darkToolbarProc(hwnd win.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	old := darkToolbarOldProcs[hwnd]
	switch msg {
	case win.WM_NOTIFY:
		nm := (*nmTBCustomDraw)(unsafe.Pointer(lParam))
		if nm.Hdr.HwndFrom == uintptr(darkToolbars[hwnd]) && nm.Hdr.Code == 0xFFFFFFF4 { // NM_CUSTOMDRAW
			switch nm.DrawStage {
			case 0x1: // CDDS_PREPAINT
				return 0x20 // CDRF_NOTIFYITEMDRAW
			case 0x10001: // CDDS_ITEMPREPAINT
				nm.ClrText = uint32(colorText)
				nm.ClrTextHighlight = uint32(colorText)
				return 0x00800000 // TBCDRF_USECDCOLORS
			}
		}
	case win.WM_NCDESTROY:
		delete(darkToolbars, hwnd)
		delete(darkToolbarOldProcs, hwnd)
	}
	return win.CallWindowProc(old, hwnd, msg, wParam, lParam)
}

// setDarkComboTheme включает тёмный вид выпадающего списка.
func setDarkComboTheme(hwnd win.HWND) {
	procSetWindowTheme.Call(uintptr(hwnd), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("DarkMode_CFD"))), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("Combobox"))))
}
