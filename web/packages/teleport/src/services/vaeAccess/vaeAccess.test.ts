/**
 * Teleport
 * Copyright (C) 2026  Gravitational, Inc.
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 */

import cfg from 'teleport/config';
import api from 'teleport/services/api';
import auth from 'teleport/services/auth';

import vaeAccessService from './vaeAccess';

afterEach(() => jest.restoreAllMocks());

test('uses only the narrow catalog, grant, revoke, mine, and history endpoints', async () => {
  const get = jest.spyOn(api, 'get').mockResolvedValue({});
  const post = jest.spyOn(api, 'post').mockResolvedValue({});
  const mfaResponse = { totp_code: '123456' };
  jest
    .spyOn(auth, 'getMfaChallengeResponseForAdminAction')
    .mockResolvedValue(mfaResponse);

  await vaeAccessService.fetchCatalog('cluster');
  await vaeAccessService.fetchGrants('cluster');
  await vaeAccessService.fetchMine('cluster');
  await vaeAccessService.fetchHistory('cluster', 'next-key');
  await vaeAccessService.createGrant('cluster', {
    username: 'vae-user',
    applicationName: 'desktop-a',
    ttlMinutes: 30,
    reason: 'scheduled support',
  });
  await vaeAccessService.revokeGrant('cluster', 'request-id');

  expect(get).toHaveBeenNthCalledWith(1, cfg.getVAEAccessCatalogUrl('cluster'));
  expect(get).toHaveBeenNthCalledWith(2, cfg.getVAEAccessGrantsUrl('cluster'));
  expect(get).toHaveBeenNthCalledWith(3, cfg.getVAEAccessMineUrl('cluster'));
  expect(get).toHaveBeenNthCalledWith(
    4,
    cfg.getVAEAccessHistoryUrl('cluster', 'next-key')
  );
  expect(post).toHaveBeenNthCalledWith(
    1,
    cfg.getVAEAccessGrantsUrl('cluster'),
    {
      username: 'vae-user',
      applicationName: 'desktop-a',
      ttlMinutes: 30,
      reason: 'scheduled support',
    },
    null,
    mfaResponse
  );
  expect(post).toHaveBeenNthCalledWith(
    2,
    cfg.getVAEAccessGrantRevokeUrl('cluster', 'request-id'),
    {},
    null,
    mfaResponse
  );
});

test('does not call a mutation endpoint when admin MFA fails', async () => {
  jest
    .spyOn(auth, 'getMfaChallengeResponseForAdminAction')
    .mockRejectedValue(new Error('MFA canceled'));
  const post = jest.spyOn(api, 'post');

  await expect(
    vaeAccessService.revokeGrant('cluster', 'request-id')
  ).rejects.toThrow('MFA canceled');
  expect(post).not.toHaveBeenCalled();
});
