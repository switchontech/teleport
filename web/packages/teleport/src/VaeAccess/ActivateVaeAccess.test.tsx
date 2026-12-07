/**
 * Teleport
 * Copyright (C) 2026  Gravitational, Inc.
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 */

import { createMemoryHistory } from 'history';
import { MemoryRouter, Router } from 'react-router';

import { act, fireEvent, render, screen, waitFor } from 'design/utils/testing';

import { ContextProvider } from 'teleport';
import cfg from 'teleport/config';
import { createTeleportContext } from 'teleport/mocks/contexts';
import { ApiError } from 'teleport/services/api/parseError';
import vaeAccessService from 'teleport/services/vaeAccess/vaeAccess';
import websession from 'teleport/services/websession';

import { ActivateVaeAccess, VaeDesktopAccess } from './ActivateVaeAccess';

afterEach(() => {
  jest.useRealTimers();
  jest.restoreAllMocks();
});

const grant = {
  id: 'request-a',
  applicationName: 'desktop-a',
  applicationDisplayName: 'Desktop A',
  reason: 'support',
  state: 'APPROVED' as const,
  expires: new Date(Date.now() + 60_000).toISOString(),
};

test('renews with exactly the current grant ID before navigating to resources', async () => {
  const ctx = createTeleportContext();
  const history = createMemoryHistory({
    initialEntries: [cfg.getVAEAccessActivateRoute()],
  });
  jest.spyOn(vaeAccessService, 'fetchMine').mockResolvedValue(grant);
  jest.spyOn(websession, 'renewSession').mockResolvedValue(new Date());
  jest
    .spyOn(ctx.userService, 'refreshUserContext')
    .mockResolvedValue({ ...ctx.storeUser.state, accessRequestId: grant.id });

  render(
    <Router history={history}>
      <ContextProvider ctx={ctx}>
        <ActivateVaeAccess clusterId="cluster" />
      </ContextProvider>
    </Router>
  );
  await screen.findByText(/Desktop A/);
  fireEvent.click(
    screen.getByRole('button', { name: 'Activate remote desktop' })
  );
  await waitFor(() =>
    expect(websession.renewSession).toHaveBeenCalledWith({
      requestId: 'request-a',
    })
  );
  expect(history.location.pathname).toBe(
    cfg.getUnifiedResourcesRoute('cluster')
  );
  expect(history.location.search).toBe('?pinnedOnly=false');
});

test('fails closed when renewed session does not contain the exact request ID', async () => {
  const ctx = createTeleportContext();
  jest.spyOn(vaeAccessService, 'fetchMine').mockResolvedValue(grant);
  jest.spyOn(websession, 'renewSession').mockResolvedValue(new Date());
  jest.spyOn(ctx.userService, 'refreshUserContext').mockResolvedValue({
    ...ctx.storeUser.state,
    accessRequestId: 'request-b',
  });

  render(
    <MemoryRouter>
      <ContextProvider ctx={ctx}>
        <ActivateVaeAccess clusterId="cluster" />
      </ContextProvider>
    </MemoryRouter>
  );
  await screen.findByText(/Desktop A/);
  fireEvent.click(
    screen.getByRole('button', { name: 'Activate remote desktop' })
  );
  expect(
    await screen.findByText(/Unable to activate remote desktop access/)
  ).toBeInTheDocument();
});

test('uses the current exact request without renewing again', async () => {
  const ctx = createTeleportContext();
  ctx.storeUser.setState({ accessRequestId: grant.id });
  jest.spyOn(vaeAccessService, 'fetchMine').mockResolvedValue(grant);
  const renewSession = jest.spyOn(websession, 'renewSession');

  render(
    <MemoryRouter>
      <ContextProvider ctx={ctx}>
        <ActivateVaeAccess clusterId="cluster" />
      </ContextProvider>
    </MemoryRouter>
  );
  await screen.findByText(/Desktop A/);
  fireEvent.click(screen.getByRole('button', { name: 'Open remote desktop' }));
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Open remote desktop' })
    ).toBeEnabled()
  );
  expect(renewSession).not.toHaveBeenCalled();
});

test('does not expose another application when the server returns one exact grant', async () => {
  const ctx = createTeleportContext();
  jest.spyOn(vaeAccessService, 'fetchMine').mockResolvedValue(grant);
  render(
    <MemoryRouter>
      <ContextProvider ctx={ctx}>
        <ActivateVaeAccess clusterId="cluster" />
      </ContextProvider>
    </MemoryRouter>
  );
  await screen.findByText(/Desktop A/);
  expect(screen.queryByText(/Desktop B/)).not.toBeInTheDocument();
});

test('does not show activation without an approved grant', async () => {
  const ctx = createTeleportContext();
  jest.spyOn(vaeAccessService, 'fetchMine').mockResolvedValue(null);

  render(
    <MemoryRouter>
      <ContextProvider ctx={ctx}>
        <VaeDesktopAccess clusterId="cluster" onActivated={jest.fn()} />
      </ContextProvider>
    </MemoryRouter>
  );

  await waitFor(() => expect(vaeAccessService.fetchMine).toHaveBeenCalled());
  expect(
    screen.queryByRole('button', { name: /remote desktop/i })
  ).not.toBeInTheDocument();
  expect(screen.queryByText(/No desktop assigned/i)).not.toBeInTheDocument();
});

test('logs out an active VAE session after its grant is revoked', async () => {
  const ctx = createTeleportContext();
  ctx.storeUser.setState({
    accessRequestId: grant.id,
    canActivateVAEAccess: true,
  });
  jest.spyOn(vaeAccessService, 'fetchMine').mockResolvedValue(null);
  const logout = jest.spyOn(websession, 'logout').mockImplementation();

  render(
    <MemoryRouter>
      <ContextProvider ctx={ctx}>
        <VaeDesktopAccess clusterId="cluster" onActivated={jest.fn()} />
      </ContextProvider>
    </MemoryRouter>
  );

  await waitFor(() =>
    expect(logout).toHaveBeenCalledTimes(1)
  );
});

test('clears a revoked grant immediately and logs out only once while pending', async () => {
  jest.useFakeTimers();
  const ctx = createTeleportContext();
  ctx.storeUser.setState({
    accessRequestId: grant.id,
    canActivateVAEAccess: true,
  });
  jest
    .spyOn(vaeAccessService, 'fetchMine')
    .mockResolvedValueOnce(grant)
    .mockRejectedValue(
      new ApiError({
        message: 'access denied',
        response: new Response(null, { status: 403 }),
      })
    );
  const logout = jest.spyOn(websession, 'logout').mockImplementation();

  render(
    <MemoryRouter>
      <ContextProvider ctx={ctx}>
        <VaeDesktopAccess clusterId="cluster" onActivated={jest.fn()} />
      </ContextProvider>
    </MemoryRouter>
  );

  expect(await screen.findByText('Desktop A')).toBeInTheDocument();
  await act(async () => jest.advanceTimersByTime(3000));
  expect(logout).toHaveBeenCalledTimes(1);
  expect(screen.queryByText('Desktop A')).not.toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: 'Open remote desktop' })
  ).not.toBeInTheDocument();

  await act(async () => jest.advanceTimersByTime(6000));
  expect(logout).toHaveBeenCalledTimes(1);
});

test('logs out an active VAE session when its grant changes', async () => {
  const ctx = createTeleportContext();
  ctx.storeUser.setState({
    accessRequestId: grant.id,
    canActivateVAEAccess: true,
  });
  jest.spyOn(vaeAccessService, 'fetchMine').mockResolvedValue({
    ...grant,
    id: 'request-b',
  });
  const logout = jest.spyOn(websession, 'logout').mockImplementation();

  render(
    <MemoryRouter>
      <ContextProvider ctx={ctx}>
        <VaeDesktopAccess clusterId="cluster" onActivated={jest.fn()} />
      </ContextProvider>
    </MemoryRouter>
  );

  await waitFor(() => expect(logout).toHaveBeenCalledTimes(1));
});

test('logs out an active VAE session when its own grant lookup is forbidden', async () => {
  const ctx = createTeleportContext();
  ctx.storeUser.setState({
    accessRequestId: grant.id,
    canActivateVAEAccess: true,
  });
  jest.spyOn(vaeAccessService, 'fetchMine').mockRejectedValue(
    new ApiError({
      message: 'access denied',
      response: new Response(null, { status: 403 }),
    })
  );
  const logout = jest.spyOn(websession, 'logout').mockImplementation();

  render(
    <MemoryRouter>
      <ContextProvider ctx={ctx}>
        <VaeDesktopAccess clusterId="cluster" onActivated={jest.fn()} />
      </ContextProvider>
    </MemoryRouter>
  );

  await waitFor(() => expect(logout).toHaveBeenCalledTimes(1));
});

test('does not log out a non-VAE user when the grant lookup is forbidden', async () => {
  const ctx = createTeleportContext();
  ctx.storeUser.setState({ accessRequestId: grant.id });
  jest.spyOn(vaeAccessService, 'fetchMine').mockRejectedValue(
    new ApiError({
      message: 'access denied',
      response: new Response(null, { status: 403 }),
    })
  );
  const logout = jest.spyOn(websession, 'logout').mockImplementation();

  render(
    <MemoryRouter>
      <ContextProvider ctx={ctx}>
        <VaeDesktopAccess clusterId="cluster" onActivated={jest.fn()} />
      </ContextProvider>
    </MemoryRouter>
  );

  expect(
    await screen.findByText(/Unable to load VAE application access/)
  ).toBeInTheDocument();
  expect(logout).not.toHaveBeenCalled();
});

test('shows a newly granted desktop without a page refresh', async () => {
  jest.useFakeTimers();
  const ctx = createTeleportContext();
  jest
    .spyOn(vaeAccessService, 'fetchMine')
    .mockResolvedValueOnce(null)
    .mockResolvedValueOnce(grant);

  render(
    <MemoryRouter>
      <ContextProvider ctx={ctx}>
        <VaeDesktopAccess clusterId="cluster" onActivated={jest.fn()} />
      </ContextProvider>
    </MemoryRouter>
  );

  await waitFor(() =>
    expect(vaeAccessService.fetchMine).toHaveBeenCalledTimes(1)
  );
  await act(async () => jest.advanceTimersByTime(3000));
  expect(await screen.findByText('Desktop A')).toBeInTheDocument();
});

test('refreshes an embedded resource list after activation', async () => {
  const ctx = createTeleportContext();
  jest.spyOn(vaeAccessService, 'fetchMine').mockResolvedValue(grant);
  jest.spyOn(websession, 'renewSession').mockResolvedValue(new Date());
  jest
    .spyOn(ctx.userService, 'refreshUserContext')
    .mockResolvedValue({ ...ctx.storeUser.state, accessRequestId: grant.id });
  const onActivated = jest.fn();

  render(
    <MemoryRouter>
      <ContextProvider ctx={ctx}>
        <VaeDesktopAccess clusterId="cluster" onActivated={onActivated} />
      </ContextProvider>
    </MemoryRouter>
  );
  await screen.findByText(/Desktop A/);
  fireEvent.click(
    screen.getByRole('button', { name: 'Activate remote desktop' })
  );

  await waitFor(() => expect(onActivated).toHaveBeenCalledTimes(1));
});
