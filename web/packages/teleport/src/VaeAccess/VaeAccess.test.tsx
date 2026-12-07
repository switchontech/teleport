/**
 * Teleport
 * Copyright (C) 2026  Gravitational, Inc.
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 */

import selectEvent from 'react-select-event';

import { act, fireEvent, render, screen, waitFor } from 'design/utils/testing';

import vaeAccessService from 'teleport/services/vaeAccess/vaeAccess';

import { VaeAccess } from './VaeAccess';

afterEach(() => jest.restoreAllMocks());

test('renders an empty catalog without crashing or granting access', async () => {
  jest
    .spyOn(vaeAccessService, 'fetchCatalog')
    .mockResolvedValue({ users: [], applications: [] });
  jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([]);
  const createGrant = jest.spyOn(vaeAccessService, 'createGrant');

  render(<VaeAccess clusterId="cluster" />);
  expect(await screen.findByText('No active grants')).toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'Grant desktop access' }));
  expect(createGrant).not.toHaveBeenCalled();
});

test('grants only a selected server-returned VAE user and application', async () => {
  jest.spyOn(vaeAccessService, 'fetchCatalog').mockResolvedValue({
    users: [{ username: 'vae-user' }],
    applications: [
      { name: 'desktop-a', displayName: 'Desktop A' },
      { name: 'desktop-b', displayName: 'Desktop B' },
    ],
  });
  jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([]);
  const createGrant = jest
    .spyOn(vaeAccessService, 'createGrant')
    .mockResolvedValue({
      id: 'request-id',
      username: 'vae-user',
      applicationName: 'desktop-a',
      applicationDisplayName: 'Desktop A',
      reason: 'support',
      state: 'APPROVED',
      expires: new Date(Date.now() + 60_000).toISOString(),
    });

  render(<VaeAccess clusterId="cluster" />);
  await screen.findByLabelText(/VAE user/);
  expect(screen.getByRole('spinbutton')).toHaveValue(30);

  await selectEvent.select(screen.getByLabelText(/VAE user/), 'vae-user');
  await selectEvent.select(
    screen.getByLabelText(/Remote desktop \(VS\)/),
    'Desktop A'
  );
  fireEvent.change(screen.getByLabelText(/Reason/), {
    target: { value: 'support' },
  });
  fireEvent.click(screen.getByRole('button', { name: 'Grant desktop access' }));

  await waitFor(() =>
    expect(createGrant).toHaveBeenCalledWith('cluster', {
      username: 'vae-user',
      applicationName: 'desktop-a',
      ttlMinutes: 30,
      reason: 'support',
    })
  );
  expect(
    await screen.findByRole('cell', { name: 'vae-user' })
  ).toBeInTheDocument();
  expect(
    screen.getByRole('button', { name: 'Revoke access' })
  ).toBeInTheDocument();
});

test.each(['4', '181', '30.5'])(
  'rejects out-of-range or non-integer TTL %s',
  async ttl => {
    jest.spyOn(vaeAccessService, 'fetchCatalog').mockResolvedValue({
      users: [{ username: 'vae-user' }],
      applications: [{ name: 'desktop-a', displayName: 'Desktop A' }],
    });
    jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([]);
    const createGrant = jest.spyOn(vaeAccessService, 'createGrant');

    render(<VaeAccess clusterId="cluster" />);
    await screen.findByLabelText(/VAE user/);
    fireEvent.change(screen.getByRole('spinbutton'), {
      target: { value: ttl },
    });
    await selectEvent.select(screen.getByLabelText(/VAE user/), 'vae-user');
    await selectEvent.select(
      screen.getByLabelText(/Remote desktop \(VS\)/),
      'Desktop A'
    );
    fireEvent.change(screen.getByLabelText(/Reason/), {
      target: { value: 'support' },
    });
    fireEvent.click(
      screen.getByRole('button', { name: 'Grant desktop access' })
    );

    expect(createGrant).not.toHaveBeenCalled();
  }
);

test('does not submit a second active grant for the same VAE user', async () => {
  const currentGrant = {
    id: 'request-id',
    username: 'vae-user',
    applicationName: 'desktop-a',
    applicationDisplayName: 'Desktop A',
    reason: 'support',
    state: 'APPROVED' as const,
    expires: new Date(Date.now() + 60_000).toISOString(),
  };
  jest.spyOn(vaeAccessService, 'fetchCatalog').mockResolvedValue({
    users: [{ username: 'vae-user' }],
    applications: [{ name: 'desktop-a', displayName: 'Desktop A' }],
  });
  jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([currentGrant]);
  const createGrant = jest.spyOn(vaeAccessService, 'createGrant');

  render(<VaeAccess clusterId="cluster" />);
  const userSelect = await screen.findByLabelText(/VAE user/);
  await selectEvent.select(userSelect, 'vae-user');
  await selectEvent.select(
    screen.getByLabelText(/Remote desktop \(VS\)/),
    'Desktop A'
  );
  fireEvent.change(screen.getByLabelText(/Reason/), {
    target: { value: 'more access' },
  });
  fireEvent.click(screen.getByRole('button', { name: 'Grant desktop access' }));

  expect(createGrant).not.toHaveBeenCalled();
  expect(
    screen.getByText(/already has an active desktop grant/)
  ).toBeInTheDocument();
});

test('shows the current grant and requires confirmation before revocation', async () => {
  const currentGrant = {
    id: 'request-id',
    username: 'vae-user',
    applicationName: 'desktop-a',
    applicationDisplayName: 'Desktop A',
    reason: 'support',
    state: 'APPROVED' as const,
    expires: new Date(Date.now() + 60_000).toISOString(),
  };
  jest
    .spyOn(vaeAccessService, 'fetchCatalog')
    .mockResolvedValue({ users: [], applications: [] });
  jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([currentGrant]);
  const fetchHistory = jest
    .spyOn(vaeAccessService, 'fetchHistory')
    .mockResolvedValue({ items: [] });
  const revokeGrant = jest
    .spyOn(vaeAccessService, 'revokeGrant')
    .mockResolvedValue();

  render(<VaeAccess clusterId="cluster" />);
  await screen.findByText('Desktop A');
  fireEvent.click(screen.getByRole('button', { name: 'Revoke access' }));
  expect(revokeGrant).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: 'Confirm revoke' }));
  await waitFor(() =>
    expect(revokeGrant).toHaveBeenCalledWith('cluster', 'request-id')
  );
  await waitFor(() =>
    expect(
      screen.queryByRole('cell', { name: 'vae-user' })
    ).not.toBeInTheDocument()
  );
  await waitFor(() =>
    expect(fetchHistory).toHaveBeenCalledWith('cluster', undefined)
  );
  expect(screen.getByText('No active grants')).toBeInTheDocument();
});

test('shows five active grants per page and keeps revoke available on the next page', async () => {
  jest
    .spyOn(vaeAccessService, 'fetchCatalog')
    .mockResolvedValue({ users: [], applications: [] });
  jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue(
    Array.from({ length: 6 }, (_, index) => ({
      id: `request-${index}`,
      username: `vae-${index}`,
      applicationName: `desktop-${index}`,
      applicationDisplayName: `Desktop ${index}`,
      reason: 'support',
      state: 'APPROVED',
      expires: new Date(Date.now() + 60_000).toISOString(),
    }))
  );

  render(<VaeAccess clusterId="cluster" />);
  expect(
    await screen.findByRole('cell', { name: 'Desktop 0' })
  ).toBeInTheDocument();
  expect(screen.getAllByRole('button', { name: 'Revoke access' })).toHaveLength(
    5
  );
  expect(
    screen.queryByRole('cell', { name: 'Desktop 5' })
  ).not.toBeInTheDocument();

  fireEvent.click(screen.getByRole('button', { name: 'Next page' }));
  expect(screen.getByRole('cell', { name: 'Desktop 5' })).toBeInTheDocument();
  expect(screen.getAllByRole('button', { name: 'Revoke access' })).toHaveLength(
    1
  );
});

test('history is collapsed by default and opens as a read-only table', async () => {
  jest
    .spyOn(vaeAccessService, 'fetchCatalog')
    .mockResolvedValue({ users: [], applications: [] });
  jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([]);
  jest.spyOn(vaeAccessService, 'fetchHistory').mockResolvedValue({ items: [] });

  render(<VaeAccess clusterId="cluster" />);
  const toggle = await screen.findByRole('button', { name: /Show history/ });
  expect(toggle).toHaveAttribute('aria-expanded', 'false');
  expect(screen.queryByText('No completed VAE grants')).not.toBeInTheDocument();

  fireEvent.click(toggle);
  expect(toggle).toHaveAttribute('aria-expanded', 'true');
  expect(
    await screen.findByRole('columnheader', { name: 'Outcome' })
  ).toBeInTheDocument();
  expect(screen.getByText('No completed VAE grants')).toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: 'Revoke access' })
  ).not.toBeInTheDocument();
});

test('loads completed history through a sparse page and keeps rows read only', async () => {
  jest
    .spyOn(vaeAccessService, 'fetchCatalog')
    .mockResolvedValue({ users: [], applications: [] });
  jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([]);
  const fetchHistory = jest
    .spyOn(vaeAccessService, 'fetchHistory')
    .mockResolvedValueOnce({ items: [], nextKey: 'sparse-page' })
    .mockResolvedValueOnce({
      items: [
        historyEntry({
          status: 'EXPIRED',
          username: 'expired-user',
          applicationDisplayName: 'Expired desktop',
        }),
      ],
      nextKey: 'second-page',
    })
    .mockResolvedValueOnce({
      items: [
        historyEntry({
          status: 'REVOKED',
          username: 'revoked-user',
          applicationDisplayName: 'Revoked desktop',
          endedAt: '2026-12-04T10:12:00Z',
          revokedBy: 'pm@example.com',
        }),
      ],
    });

  render(<VaeAccess clusterId="cluster" />);
  fireEvent.click(await screen.findByRole('button', { name: /Show history/ }));

  expect(await screen.findByText('Expired desktop')).toBeInTheDocument();
  expect(fetchHistory).toHaveBeenNthCalledWith(1, 'cluster', undefined);
  expect(fetchHistory).toHaveBeenNthCalledWith(2, 'cluster', 'sparse-page');
  expect(screen.getByText(/Reason: scheduled work/)).toBeInTheDocument();
  expect(screen.getByText(/Planned expiry:/)).toBeInTheDocument();
  expect(screen.getByText('Expired')).toBeInTheDocument();
  expect(screen.getByText('30 minutes')).toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: 'Revoke access' })
  ).not.toBeInTheDocument();

  fireEvent.click(screen.getByRole('button', { name: 'Load more history' }));
  expect(await screen.findByText('Revoked desktop')).toBeInTheDocument();
  expect(screen.getByText('Revoked')).toBeInTheDocument();
  expect(screen.getByText('12 minutes')).toBeInTheDocument();
  expect(screen.getByText(/Revoked by: pm@example.com/)).toBeInTheDocument();
});

test('shows five history records per page', async () => {
  jest
    .spyOn(vaeAccessService, 'fetchCatalog')
    .mockResolvedValue({ users: [], applications: [] });
  jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([]);
  jest.spyOn(vaeAccessService, 'fetchHistory').mockResolvedValue({
    items: Array.from({ length: 6 }, (_, index) =>
      historyEntry({
        username: `vae-${index}`,
        applicationDisplayName: `Desktop ${index}`,
      })
    ),
  });

  render(<VaeAccess clusterId="cluster" />);
  fireEvent.click(await screen.findByRole('button', { name: /Show history/ }));
  expect(await screen.findByText('Desktop 0')).toBeInTheDocument();
  expect(screen.queryByText('Desktop 5')).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'Next page' }));
  expect(screen.getByText('Desktop 5')).toBeInTheDocument();
});

test('history errors can be retried without breaking active grants', async () => {
  jest
    .spyOn(vaeAccessService, 'fetchCatalog')
    .mockResolvedValue({ users: [], applications: [] });
  jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([]);
  const fetchHistory = jest
    .spyOn(vaeAccessService, 'fetchHistory')
    .mockRejectedValueOnce(new Error('temporary failure'))
    .mockResolvedValueOnce({ items: [] });

  render(<VaeAccess clusterId="cluster" />);
  fireEvent.click(await screen.findByRole('button', { name: /Show history/ }));
  expect(
    await screen.findByText(
      'Unable to load VAE access history. Please try again.'
    )
  ).toBeInTheDocument();
  expect(screen.getByText('No active grants')).toBeInTheDocument();

  fireEvent.click(screen.getByRole('button', { name: 'Retry history' }));
  await waitFor(() => expect(fetchHistory).toHaveBeenCalledTimes(2));
  expect(
    screen.queryByText('Unable to load VAE access history. Please try again.')
  ).not.toBeInTheDocument();
});

test('polling active grants does not reset history pagination', async () => {
  jest.useFakeTimers();
  try {
    jest
      .spyOn(vaeAccessService, 'fetchCatalog')
      .mockResolvedValue({ users: [], applications: [] });
    jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([]);
    const fetchHistory = jest
      .spyOn(vaeAccessService, 'fetchHistory')
      .mockResolvedValueOnce({
        items: Array.from({ length: 5 }, (_, index) =>
          historyEntry({
            username: `vae-${index}`,
            applicationDisplayName: `Desktop ${index}`,
          })
        ),
        nextKey: 'older',
      })
      .mockResolvedValueOnce({
        items: [
          historyEntry({
            username: 'vae-older',
            applicationDisplayName: 'Older desktop',
          }),
        ],
      });

    render(<VaeAccess clusterId="cluster" />);
    fireEvent.click(
      await screen.findByRole('button', { name: /Show history/ })
    );
    expect(await screen.findByText('Desktop 0')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Load more history' }));
    await waitFor(() => expect(fetchHistory).toHaveBeenCalledTimes(2));
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Next page' })).toBeEnabled()
    );
    fireEvent.click(screen.getByRole('button', { name: 'Next page' }));
    expect(screen.getByText('Older desktop')).toBeInTheDocument();

    await act(async () => {
      jest.advanceTimersByTime(3000);
    });
    expect(screen.getByText('Older desktop')).toBeInTheDocument();
    expect(fetchHistory).toHaveBeenCalledTimes(2);
  } finally {
    jest.useRealTimers();
  }
});

test('refreshes history on demand to show another manager’s completed grant', async () => {
  jest
    .spyOn(vaeAccessService, 'fetchCatalog')
    .mockResolvedValue({ users: [], applications: [] });
  jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([]);
  const fetchHistory = jest
    .spyOn(vaeAccessService, 'fetchHistory')
    .mockResolvedValueOnce({
      items: [historyEntry({ applicationDisplayName: 'Previous desktop' })],
    })
    .mockResolvedValueOnce({
      items: [historyEntry({ applicationDisplayName: 'Latest desktop' })],
    });

  render(<VaeAccess clusterId="cluster" />);
  fireEvent.click(await screen.findByRole('button', { name: /Show history/ }));
  expect(await screen.findByText('Previous desktop')).toBeInTheDocument();

  fireEvent.click(screen.getByRole('button', { name: 'Refresh history' }));
  expect(await screen.findByText('Latest desktop')).toBeInTheDocument();
  expect(screen.queryByText('Previous desktop')).not.toBeInTheDocument();
  expect(fetchHistory).toHaveBeenNthCalledWith(2, 'cluster', undefined);
});

test('queues the revoke history refresh until an in-flight history page settles', async () => {
  const currentGrant = {
    id: 'request-id',
    username: 'vae-user',
    applicationName: 'desktop-a',
    applicationDisplayName: 'Desktop A',
    reason: 'support',
    state: 'APPROVED' as const,
    expires: new Date(Date.now() + 60_000).toISOString(),
  };
  const firstHistoryPage = deferred<ReturnType<typeof historyEntry>[]>();
  jest
    .spyOn(vaeAccessService, 'fetchCatalog')
    .mockResolvedValue({ users: [], applications: [] });
  jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([currentGrant]);
  jest.spyOn(vaeAccessService, 'revokeGrant').mockResolvedValue();
  const fetchHistory = jest
    .spyOn(vaeAccessService, 'fetchHistory')
    .mockImplementationOnce(async () => ({
      items: await firstHistoryPage.promise,
    }))
    .mockResolvedValueOnce({
      items: [
        historyEntry({
          status: 'REVOKED',
          applicationDisplayName: 'Revoked desktop',
        }),
      ],
    });

  render(<VaeAccess clusterId="cluster" />);
  fireEvent.click(await screen.findByRole('button', { name: /Show history/ }));
  await waitFor(() => expect(fetchHistory).toHaveBeenCalledTimes(1));
  fireEvent.click(screen.getByRole('button', { name: 'Revoke access' }));
  fireEvent.click(screen.getByRole('button', { name: 'Confirm revoke' }));

  expect(fetchHistory).toHaveBeenCalledTimes(1);
  await act(async () => {
    firstHistoryPage.resolve([
      historyEntry({ applicationDisplayName: 'Old desktop' }),
    ]);
  });

  expect(await screen.findByText('Revoked desktop')).toBeInTheDocument();
  expect(fetchHistory).toHaveBeenCalledTimes(2);
  expect(screen.queryByText('Old desktop')).not.toBeInTheDocument();
});

test('still shows history when the live catalog cannot be loaded', async () => {
  jest
    .spyOn(vaeAccessService, 'fetchCatalog')
    .mockRejectedValue(new Error('catalog unavailable'));
  jest.spyOn(vaeAccessService, 'fetchGrants').mockResolvedValue([]);
  jest.spyOn(vaeAccessService, 'fetchHistory').mockResolvedValue({
    items: [historyEntry({ applicationDisplayName: 'Retained desktop' })],
  });

  render(<VaeAccess clusterId="cluster" />);
  expect(
    await screen.findByText('Unable to load VAE access. Please try again.')
  ).toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: /Show history/ }));
  expect(await screen.findByText('Retained desktop')).toBeInTheDocument();
  expect(screen.queryByText('Grant a desktop')).not.toBeInTheDocument();
});

function historyEntry(
  overrides: Partial<{
    username: string;
    applicationDisplayName: string;
    status: 'EXPIRED' | 'REVOKED';
    revokedBy: string;
    grantedAt: string;
    endedAt: string;
  }> = {}
) {
  return {
    username: 'vae-user',
    applicationName: 'desktop-a',
    applicationDisplayName: 'Desktop A',
    grantedBy: 'pm@example.com',
    reason: 'scheduled work',
    grantedAt: '2026-12-04T10:00:00Z',
    expiresAt: '2026-12-04T10:30:00Z',
    status: 'EXPIRED' as const,
    endedAt: '2026-12-04T10:30:00Z',
    ...overrides,
  };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(r => {
    resolve = r;
  });
  return { promise, resolve: (value: T) => resolve(value) };
}
