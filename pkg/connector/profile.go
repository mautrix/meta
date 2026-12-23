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

package connector

import (
	"context"
	"fmt"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
)

var _ bridgev2.ProfileUpdatingNetworkAPI = (*MetaClient)(nil)

func (m *MetaClient) UpdateProfile(ctx context.Context, params *bridgev2.ProfileUpdateParams) error {
	if params.Name != nil {
		return bridgev2.RespError(mautrix.MUnrecognized.WithMessage("Facebook names can only be changed in the Accounts Center"))
	} else if params.Avatar == nil {
		return nil
	} else if *params.Avatar == "" {
		return bridgev2.RespError(mautrix.MUnrecognized.WithMessage("Facebook doesn't support removing the profile picture"))
	} else if m.Client == nil {
		return bridgev2.ErrNotLoggedIn
	} else if !m.Client.GetPlatform().IsViaFacebook() || m.Client.Facebook == nil {
		return bridgev2.RespError(mautrix.MUnrecognized.WithMessage("Changing the profile picture needs a facebook.com login"))
	}
	mxc, err := params.Avatar.Parse()
	if err != nil {
		return bridgev2.RespError(mautrix.MInvalidParam.WithMessage("Avatar must be an MXC URI"))
	}
	data, err := m.Main.Bridge.Bot.DownloadMedia(ctx, mxc.CUString(), nil)
	if err != nil {
		return fmt.Errorf("%w: %w", bridgev2.ErrMediaDownloadFailed, err)
	}
	data, err = mediadl.PrepareProfilePicture(data)
	if err != nil {
		return bridgev2.RespError(mautrix.MInvalidParam.WithMessage(err.Error()))
	}
	if err = m.Client.Facebook.SetProfilePicture(ctx, data); err != nil {
		return wrapMetaError(err)
	}
	// Facebook doesn't return the new picture URL; the own ghost picks it up on the next user info sync.
	return nil
}
