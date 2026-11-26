/**
 * Teleport
 * Copyright (C) 2026  Gravitational, Inc.
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <http://www.gnu.org/licenses/>.
 */

import cfg from 'teleport/config';
import api from 'teleport/services/api';
import auth from 'teleport/services/auth';

import rentARootService from './rentARoot';

afterEach(() => jest.restoreAllMocks());

test.each(['approve', 'deny'] as const)(
  '%s sends the admin MFA response through the API header path',
  async action => {
    const mfaResponse = { totp_code: '123456' };
    jest
      .spyOn(auth, 'getMfaChallengeResponseForAdminAction')
      .mockResolvedValue(mfaResponse);
    const post = jest.spyOn(api, 'post').mockResolvedValue({});

    await (action === 'approve'
      ? rentARootService.approveRequest('cluster', 'request-id')
      : rentARootService.denyRequest('cluster', 'request-id'));

    expect(auth.getMfaChallengeResponseForAdminAction).toHaveBeenCalledWith();
    expect(post).toHaveBeenCalledWith(
      cfg.getRentARootRequestActionUrl('cluster', 'request-id', action),
      {},
      null,
      mfaResponse
    );
  }
);

test('does not call the state endpoint when MFA ceremony fails', async () => {
  jest
    .spyOn(auth, 'getMfaChallengeResponseForAdminAction')
    .mockRejectedValue(new Error('MFA canceled'));
  const post = jest.spyOn(api, 'post');

  await expect(
    rentARootService.denyRequest('cluster', 'request-id')
  ).rejects.toThrow('MFA canceled');
  expect(post).not.toHaveBeenCalled();
});
