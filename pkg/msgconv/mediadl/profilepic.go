// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2026 Tulir Asokan
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package mediadl

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	// ProfilePictureMaxSide is the largest side Meta stores for profile pictures.
	ProfilePictureMaxSide = 1080
	// ProfilePictureMinSide is the smallest picture accepted. Instagram wants 320px, Facebook 180px.
	ProfilePictureMinSide = 180
	// maxProfilePictureInput bounds the decoded size of the input to avoid decompression bombs.
	maxProfilePictureInput = 8192
)

var ErrProfilePictureTooSmall = errors.New("profile picture is too small")

// PrepareProfilePicture converts an image into what Meta expects for a profile picture:
// a square JPEG (center crop) no larger than ProfilePictureMaxSide pixels.
func PrepareProfilePicture(data []byte) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("failed to decode profile picture: %w", err)
	} else if cfg.Width > maxProfilePictureInput || cfg.Height > maxProfilePictureInput {
		return nil, fmt.Errorf("profile picture is too large (%dx%d)", cfg.Width, cfg.Height)
	} else if min(cfg.Width, cfg.Height) < ProfilePictureMinSide {
		return nil, fmt.Errorf("%w (%dx%d, at least %dpx needed)", ErrProfilePictureTooSmall, cfg.Width, cfg.Height, ProfilePictureMinSide)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("failed to decode profile picture: %w", err)
	}
	bounds := img.Bounds()
	side := min(bounds.Dx(), bounds.Dy())
	crop := image.Rect(0, 0, side, side).Add(image.Pt(
		bounds.Min.X+(bounds.Dx()-side)/2,
		bounds.Min.Y+(bounds.Dy()-side)/2,
	))
	outSide := min(side, ProfilePictureMaxSide)
	out := image.NewRGBA(image.Rect(0, 0, outSide, outSide))
	// JPEG has no alpha: start from white so transparent areas don't turn black.
	draw.Draw(out, out.Bounds(), image.White, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(out, out.Bounds(), img, crop, draw.Over, nil)
	var buf bytes.Buffer
	if err = jpeg.Encode(&buf, out, &jpeg.Options{Quality: 90}); err != nil {
		return nil, fmt.Errorf("failed to encode profile picture: %w", err)
	}
	return buf.Bytes(), nil
}
