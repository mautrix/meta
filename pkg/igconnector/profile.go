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

package igconnector

import (
	"context"
	"errors"
	"fmt"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
)

var _ bridgev2.ProfileUpdatingNetworkAPI = (*IGClient)(nil)

func (ic *IGClient) UpdateProfile(ctx context.Context, params *bridgev2.ProfileUpdateParams) error {
	if params.Name != nil {
		return bridgev2.RespError(mautrix.MUnrecognized.WithMessage("Changing the Instagram name isn't supported"))
	} else if params.Avatar == nil {
		return nil
	} else if ic.Client == nil {
		return bridgev2.ErrNotLoggedIn
	}
	var newURL string
	if *params.Avatar == "" {
		err := ic.Client.RemoveProfilePicture(ctx)
		if errors.Is(err, instameow.ErrProfilePictureRemoveUnsupported) {
			return bridgev2.RespError(mautrix.MUnrecognized.WithMessage("Removing the Instagram profile picture needs an app login"))
		} else if err != nil {
			return wrapInstagramError(err)
		}
	} else {
		mxc, err := params.Avatar.Parse()
		if err != nil {
			return bridgev2.RespError(mautrix.MInvalidParam.WithMessage("Avatar must be an MXC URI"))
		}
		data, err := ic.Main.Bridge.Bot.DownloadMedia(ctx, mxc.CUString(), nil)
		if err != nil {
			return fmt.Errorf("%w: %w", bridgev2.ErrMediaDownloadFailed, err)
		}
		data, err = mediadl.PrepareProfilePicture(data)
		if err != nil {
			return bridgev2.RespError(mautrix.MInvalidParam.WithMessage(err.Error()))
		}
		result, err := ic.Client.ChangeProfilePicture(ctx, data)
		if err != nil {
			return wrapInstagramError(err)
		}
		newURL = result.ProfilePicURL
		if newURL == "" {
			// The next user info sync picks it up.
			return nil
		}
	}
	ic.updateOwnAvatar(ctx, newURL)
	return nil
}

// updateOwnAvatar puts the new picture on the user's own ghost right away instead of
// waiting for the next sync.
func (ic *IGClient) updateOwnAvatar(ctx context.Context, avatarURL string) {
	if ic.Ghost == nil {
		return
	}
	ic.Ghost.UpdateInfo(ctx, &bridgev2.UserInfo{Avatar: wrapAvatar(avatarURL)})
	if ic.UserLogin.RemoteProfile.Avatar != ic.Ghost.AvatarMXC {
		ic.UserLogin.RemoteProfile.Avatar = ic.Ghost.AvatarMXC
		if err := ic.UserLogin.Save(ctx); err != nil {
			zerolog.Ctx(ctx).Err(err).Msg("Failed to save user login after changing profile picture")
		}
	}
}
