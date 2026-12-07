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

import { http, HttpResponse } from 'msw';
import { createElement } from 'react';
import { MemoryRouter } from 'react-router';

import {
  enableMswServer,
  render,
  screen,
  server,
  waitFor,
} from 'design/utils/testing';
import { ToastNotificationProvider } from 'shared/components/ToastNotification';

import { ContextProvider } from 'teleport';
import cfg from 'teleport/config';
import { Main } from 'teleport/Main';
import { LayoutContextProvider } from 'teleport/Main/LayoutContext';
import {
  allAccessAcl,
  createTeleportContext,
  fullAccess,
} from 'teleport/mocks/contexts';
import rentARootService from 'teleport/services/rentARoot/rentARoot';
import { makeTestUserContext } from 'teleport/User/testHelpers/makeTestUserContext';
import { mockUserContextProviderWith } from 'teleport/User/testHelpers/mockUserContextWith';

if (!Array.prototype.toSorted) {
  Object.defineProperty(Array.prototype, 'toSorted', {
    value<T>(this: T[], compareFn?: (a: T, b: T) => number) {
      return [...this].sort(compareFn);
    },
  });
}
if (!Array.prototype.toReversed) {
  Object.defineProperty(Array.prototype, 'toReversed', {
    value<T>(this: T[]) {
      return [...this].reverse();
    },
  });
}

enableMswServer();

let features: typeof import('./features');

beforeAll(async () => {
  features = await import('./features');
});

beforeEach(() => {
  server.use(
    http.get('/v1/webapi/sites/:clusterId/alerts', () =>
      HttpResponse.json({ alerts: [] })
    ),
    http.get('/v1/webapi/sites/:clusterId/notifications', () =>
      HttpResponse.json({ notifications: [] })
    )
  );
  jest.spyOn(rentARootService, 'fetchRequests').mockResolvedValue([]);
  mockUserContextProviderWith(makeTestUserContext());
});

afterEach(() => jest.restoreAllMocks());

test.each([
  ['all permissions', fullAccess, true],
  ['without list', { ...fullAccess, list: false }, false],
  ['without read', { ...fullAccess, read: false }, false],
  ['without update', { ...fullAccess, edit: false }, false],
])(
  'root requests navigation and route are available only with %s',
  (_name, accessRequests, expected) => {
    const ctx = createTeleportContext({
      customAcl: { ...allAccessAcl, accessRequests },
    });
    const flags = ctx.getFeatureFlags();
    const feature = new features.FeatureRootAccessRequests();
    const visibleFeatures = features
      .getOSSFeatures()
      .filter(candidate => candidate.hasAccess(flags));

    expect(flags.rootAccessRequests).toBe(expected);
    expect(feature.hasAccess(flags)).toBe(expected);
    expect(
      visibleFeatures.some(
        candidate => candidate.route?.path === cfg.routes.rootRequests
      )
    ).toBe(expected);
  }
);

test('root requests direct route renders and fetches with all review permissions', async () => {
  renderRequestsRoute(fullAccess);
  expect(await screen.findByText('Root Access Requests')).toBeInTheDocument();
  await waitFor(() =>
    expect(rentARootService.fetchRequests).toHaveBeenCalledTimes(1)
  );
});

test('VAE manager navigation is available only from the server capability', () => {
  const ctx = createTeleportContext();
  const feature = new features.FeatureVAEAccess();

  ctx.storeUser.setState({ canManageVAEAccess: true });
  expect(feature.hasAccess(ctx.getFeatureFlags())).toBe(true);

  ctx.storeUser.setState({ canManageVAEAccess: false });
  expect(feature.hasAccess(ctx.getFeatureFlags())).toBe(false);
});

test('VAE activation fallback route is available only to VAE users with the server capability', () => {
  const ctx = createTeleportContext();
  const feature = new features.FeatureActivateVAEAccess();

  ctx.storeUser.setState({ canActivateVAEAccess: true });
  expect(feature.hasAccess(ctx.getFeatureFlags())).toBe(true);
  expect('navigationItem' in feature).toBe(false);
  expect(
    features
      .getOSSFeatures()
      .filter(candidate => candidate.hasAccess(ctx.getFeatureFlags()))
      .some(candidate => candidate.route?.path === cfg.routes.vaeAccessActivate)
  ).toBe(true);

  ctx.storeUser.setState({ canActivateVAEAccess: false });
  expect(feature.hasAccess(ctx.getFeatureFlags())).toBe(false);
  expect(
    features
      .getOSSFeatures()
      .filter(candidate => candidate.hasAccess(ctx.getFeatureFlags()))
      .some(candidate => candidate.route?.path === cfg.routes.vaeAccessActivate)
  ).toBe(false);
});

test.each([
  ['list', { ...fullAccess, list: false }],
  ['read', { ...fullAccess, read: false }],
  ['update', { ...fullAccess, edit: false }],
])(
  'root requests direct route is guarded without %s permission',
  async (_permission, accessRequests) => {
    renderRequestsRoute(accessRequests);
    expect(screen.queryByText('Root Access Requests')).not.toBeInTheDocument();
    await waitFor(() =>
      expect(rentARootService.fetchRequests).not.toHaveBeenCalled()
    );
  }
);

function renderRequestsRoute(accessRequests: typeof fullAccess) {
  const ctx = createTeleportContext({
    customAcl: { ...allAccessAcl, accessRequests },
  });
  const rootRequests = new features.FeatureRootAccessRequests();

  render(
    createElement(
      MemoryRouter,
      { initialEntries: [cfg.routes.rootRequests] },
      createElement(
        ContextProvider,
        { ctx },
        createElement(
          ToastNotificationProvider,
          undefined,
          createElement(
            LayoutContextProvider,
            undefined,
            createElement(Main, { features: [rootRequests] })
          )
        )
      )
    )
  );
}
