/**
 * Teleport
 * Copyright (C) 2025  Gravitational, Inc.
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

import { MemoryRouter } from 'react-router';

import {
  fireEvent,
  render,
  screen,
  userEvent,
  waitFor,
} from 'design/utils/testing';

import { ContextProvider } from 'teleport';
import cfg from 'teleport/config';
import * as util from 'teleport/lib/util';
import { createTeleportContext } from 'teleport/mocks/contexts';
import { SamlAppActionProvider } from 'teleport/SamlApplications/useSamlAppActions';
import { App } from 'teleport/services/apps';
import { Node } from 'teleport/services/nodes';
import websession from 'teleport/services/websession';

import { ResourceActionButton } from './ResourceActionButton';

jest.mock('teleport/RentARoot/RequestRootDialog', () => ({
  RequestRootDialog: ({ node, onActivate, onOpenRootSsh }) => (
    <div>
      Dialog for {node.hostname}
      <button onClick={() => onActivate('request-1')}>
        Activate root access
      </button>
      <button onClick={onOpenRootSsh}>Open root SSH</button>
    </div>
  ),
}));

jest.mock('teleport/services/websession', () => ({
  __esModule: true,
  default: { renewSession: jest.fn() },
}));

test('saml app: empty launch url should display <a> link with href value pointed to samlAppSsoUrl', () => {
  render(
    <SamlAppActionProvider>
      <ResourceActionButton resource={resource} />
    </SamlAppActionProvider>
  );

  expect(screen.getByRole('link', { name: /Log In/i })).toHaveAttribute(
    'href',
    resource.samlAppSsoUrl
  );
});

test('saml app: launch url with one item should display <a> link with href value pointed to first launch url item', () => {
  const samlApp = resource;
  samlApp.samlAppLaunchUrls = [{ url: 'https://example.com' }];
  render(
    <MemoryRouter>
      <SamlAppActionProvider>
        <ResourceActionButton resource={samlApp} />
      </SamlAppActionProvider>
    </MemoryRouter>
  );

  expect(screen.getByRole('link', { name: /Log In/i })).toHaveAttribute(
    'href',
    samlApp.samlAppLaunchUrls[0].url
  );
});

test('saml app: multiple launch urls should display menu login button', async () => {
  const samlApp = resource;
  samlApp.samlAppLaunchUrls = [
    { url: 'https://example.com' },
    { url: 'https://2.example.com' },
  ];
  render(
    <MemoryRouter>
      <SamlAppActionProvider>
        <ResourceActionButton resource={samlApp} />
      </SamlAppActionProvider>
    </MemoryRouter>
  );

  fireEvent.click(screen.getByRole('button', { name: /Log In/i }));
  await waitFor(() => {
    expect(
      screen.getByText(samlApp.samlAppLaunchUrls[0].url)
    ).toBeInTheDocument();
  });
  expect(
    screen.getByText(samlApp.samlAppLaunchUrls[1].url)
  ).toBeInTheDocument();
});

test('node hides root access request without the server capability', () => {
  renderNode({ canRequestRootAccess: false });

  expect(
    screen.queryByRole('button', { name: 'Request root' })
  ).not.toBeInTheDocument();
});

test('offline node has no connect action and regains it when live', () => {
  const ctx = createTeleportContext();
  const { rerender } = render(
    <MemoryRouter initialEntries={['/web/cluster/cluster/resources']}>
      <ContextProvider ctx={ctx}>
        <ResourceActionButton resource={{ ...node, offline: true }} />
      </ContextProvider>
    </MemoryRouter>
  );

  expect(
    screen.queryByRole('button', { name: 'Connect' })
  ).not.toBeInTheDocument();

  rerender(
    <MemoryRouter initialEntries={['/web/cluster/cluster/resources']}>
      <ContextProvider ctx={ctx}>
        <ResourceActionButton resource={{ ...node, offline: false }} />
      </ContextProvider>
    </MemoryRouter>
  );

  expect(screen.getByRole('button', { name: 'Connect' })).toBeInTheDocument();
});

test('node hides root access request for requestable nodes', () => {
  renderNode({ canRequestRootAccess: true, requiresRequest: true });

  expect(
    screen.queryByRole('button', { name: 'Request root' })
  ).not.toBeInTheDocument();
});

test('node passes the selected node to the root access dialog', async () => {
  const user = userEvent.setup();
  renderNode({ canRequestRootAccess: true });

  await user.click(screen.getByRole('button', { name: 'Request root' }));

  expect(screen.getByText('Dialog for server-one')).toBeInTheDocument();
});

test('node keeps temporary root out of the normal connect login menu', async () => {
  const user = userEvent.setup();
  renderNode({
    accessRequestId: 'request-1',
    sshLogins: ['root', 'customer', 'rach'],
  });

  await user.click(screen.getByRole('button', { name: 'Connect' }));

  expect(screen.queryByText('root')).not.toBeInTheDocument();
  expect(screen.getByText('customer')).toBeInTheDocument();
  expect(screen.getByText('rach')).toBeInTheDocument();
});

test('node keeps permanent super-admin root in the connect login menu', async () => {
  const user = userEvent.setup();
  renderNode({
    accessRequestId: 'request-1',
    canUseRootWithoutRequest: true,
    sshLogins: ['root', 'customer'],
  });

  await user.click(screen.getByRole('button', { name: 'Connect' }));

  expect(screen.getByText('root')).toBeInTheDocument();
  expect(screen.getByText('customer')).toBeInTheDocument();
});

test('activation requires an explicit click to open root SSH', async () => {
  const user = userEvent.setup();
  const openNewTab = jest.spyOn(util, 'openNewTab').mockImplementation();
  const view = renderNode({ canRequestRootAccess: true });
  jest.mocked(websession.renewSession).mockResolvedValue(new Date());

  await user.click(screen.getByRole('button', { name: 'Request root' }));
  await user.click(
    screen.getByRole('button', { name: 'Activate root access' })
  );

  await waitFor(() => {
    expect(websession.renewSession).toHaveBeenCalledWith({
      requestId: 'request-1',
    });
  });
  expect(view.userService.refreshUserContext).toHaveBeenCalled();
  expect(openNewTab).not.toHaveBeenCalled();

  await user.click(screen.getByRole('button', { name: 'Open root SSH' }));
  expect(openNewTab).toHaveBeenCalledWith(
    cfg.getSshConnectRoute({
      clusterId: 'cluster',
      serverId: node.id,
      login: 'root',
    })
  );
});

test('an active generic access request only opens the root status dialog', async () => {
  const user = userEvent.setup();
  renderNode({ accessRequestId: 'unrelated-request' });

  expect(
    screen.getByRole('button', { name: 'Request root' })
  ).toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: 'End root access' })
  ).not.toBeInTheDocument();
  await user.click(screen.getByRole('button', { name: 'Request root' }));

  expect(screen.getByText('Dialog for server-one')).toBeInTheDocument();
});

afterEach(() => {
  jest.clearAllMocks();
});

function renderNode({
  canRequestRootAccess = false,
  canUseRootWithoutRequest = false,
  accessRequestId,
  requiresRequest = false,
  sshLogins = node.sshLogins,
}: {
  canRequestRootAccess?: boolean;
  canUseRootWithoutRequest?: boolean;
  accessRequestId?: string;
  requiresRequest?: boolean;
  sshLogins?: string[];
} = {}) {
  const ctx = createTeleportContext();
  ctx.storeUser.setState({
    ...ctx.storeUser.state,
    canRequestRootAccess,
    canUseRootWithoutRequest,
    accessRequestId,
  });
  ctx.userService.refreshUserContext = jest
    .fn()
    .mockResolvedValue(ctx.storeUser.state);

  render(
    <MemoryRouter initialEntries={['/web/cluster/cluster/resources']}>
      <ContextProvider ctx={ctx}>
        <ResourceActionButton
          resource={{
            ...node,
            sshLogins,
            requiresRequest: requiresRequest || undefined,
          }}
        />
      </ContextProvider>
    </MemoryRouter>
  );

  return ctx;
}

const node = {
  kind: 'node',
  id: 'node-1',
  clusterId: 'cluster',
  hostname: 'server-one',
  labels: [],
  addr: '127.0.0.1:3022',
  tunnel: false,
  sshLogins: ['ubuntu'],
} as Node;

const resource: App = {
  kind: 'app',
  name: 'saml_app',
  uri: '',
  publicAddr: '',
  description: 'SAML Application',
  awsConsole: false,
  labels: [],
  clusterId: 'one',
  fqdn: '',
  samlApp: true,
  samlAppSsoUrl: 'https://sp.example.com',
  id: 'saml_app.teleport.com',
  launchUrl: '',
  awsRoles: [],
  userGroups: [],
};
