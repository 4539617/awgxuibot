/* SPDX-License-Identifier: MIT
 *
 * CascadeWG: иконка «+» для кнопки добавления туннеля (в пару к красному крестику удаления).
 */

package ui

import (
	"image"
	"image/color"
	"image/draw"

	"github.com/lxn/walk"
)

func plusIcon(dpi int) (walk.Image, error) {
	size := 16 * dpi / 96
	if size < 16 {
		size = 16
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	green := color.NRGBA{R: 46, G: 184, B: 92, A: 255}

	thickness := size * 3 / 16
	if thickness < 3 {
		thickness = 3
	}
	margin := size / 8
	mid := (size - thickness) / 2
	draw.Draw(img, image.Rect(margin, mid, size-margin, mid+thickness), &image.Uniform{green}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(mid, margin, mid+thickness, size-margin), &image.Uniform{green}, image.Point{}, draw.Src)

	return walk.NewBitmapFromImageForDPI(img, dpi)
}
