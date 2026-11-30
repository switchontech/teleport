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

import { act, render, screen, userEvent, waitFor } from 'design/utils/testing';

import rentARootService from 'teleport/services/rentARoot/rentARoot';
import { RentARootRequest } from 'teleport/services/rentARoot/types';

import { Requests } from './Requests';

jest.mock('teleport/services/rentARoot/rentARoot', () => ({
  __esModule: true,
  default: {
    fetchRequests: jest.fn(),
    approveRequest: jest.fn(),
    denyRequest: jest.fn(),
  },
}));

const initialNow = new Date('2026-11-25T10:00:00Z');

function request(overrides: Partial<RentARootRequest> = {}): RentARootRequest {
  return {
    id: 'request-1',
    user: 'alice',
    nodeId: 'node-1',
    nodeName: 'node-1',
    nodeDisplayName: 'server-one',
    reason: 'Repair incident',
    state: 'PENDING',
    created: '2026-11-25T09:30:00Z',
    accessExpiry: '2026-11-25T11:00:00Z',
    metadataExpiry: '2026-11-25T11:00:00Z',
    ...overrides,
  };
}

function renderRequests() {
  return render(<Requests clusterId="cluster" />);
}

beforeEach(() => {
  jest.useFakeTimers();
  jest.setSystemTime(initialNow);
  jest.mocked(rentARootService.fetchRequests).mockResolvedValue([]);
  jest.mocked(rentARootService.approveRequest).mockResolvedValue();
  jest.mocked(rentARootService.denyRequest).mockResolvedValue();
});

afterEach(() => {
  jest.useRealTimers();
  jest.clearAllMocks();
});

test('loads immediately and polls every three seconds only while mounted', async () => {
  const { unmount } = renderRequests();

  await screen.findByText('No root access requests');
  expect(rentARootService.fetchRequests).toHaveBeenCalledTimes(1);

  await act(async () => jest.advanceTimersByTime(3000));
  expect(rentARootService.fetchRequests).toHaveBeenCalledTimes(2);

  unmount();
  await act(async () => jest.advanceTimersByTime(6000));
  expect(rentARootService.fetchRequests).toHaveBeenCalledTimes(2);
});

test('does not overlap polling requests', async () => {
  let resolve: (requests: RentARootRequest[]) => void = () => undefined;
  jest.mocked(rentARootService.fetchRequests).mockReturnValue(
    new Promise<RentARootRequest[]>(r => {
      resolve = r;
    })
  );

  renderRequests();
  await act(async () => jest.advanceTimersByTime(3000));
  expect(rentARootService.fetchRequests).toHaveBeenCalledTimes(1);

  await act(async () => resolve([request()]));
  await act(async () => jest.advanceTimersByTime(3000));
  expect(rentARootService.fetchRequests).toHaveBeenCalledTimes(2);
});

test('shows pending, approved, and denied actions without workflow internals', async () => {
  jest.mocked(rentARootService.fetchRequests).mockResolvedValue([
    request({ id: 'pending', state: 'PENDING' }),
    request({ id: 'approved', user: 'bob', state: 'APPROVED' }),
    {
      ...request({ id: 'denied', user: 'carol', state: 'DENIED' }),
      roles: ['internal-root-role'],
      annotations: { internal: ['workflow'] },
    } as RentARootRequest,
  ]);

  renderRequests();

  expect(await screen.findByText('Pending')).toBeInTheDocument();
  expect(screen.getByText('Approved')).toBeInTheDocument();
  expect(screen.getByText('Denied')).toBeInTheDocument();
  expect(screen.getAllByRole('button', { name: 'Approve' })).toHaveLength(1);
  expect(screen.getAllByRole('button', { name: 'Deny' })).toHaveLength(1);
  expect(screen.getAllByRole('button', { name: 'Revoke' })).toHaveLength(1);
  expect(
    screen.getByRole('button', { name: 'Approve' }).closest('td')
  ).toHaveAttribute('align', 'left');
  expect(screen.getAllByText('server-one')).toHaveLength(3);
  expect(screen.getAllByText('node-1')).toHaveLength(3);
  expect(document.body).not.toHaveTextContent('internal-root-role');
  expect(document.body).not.toHaveTextContent('workflow');
});

test('confirms approval, prevents a double action, and refreshes immediately', async () => {
  const user = userEvent.setup({ advanceTimers: jest.advanceTimersByTime });
  jest
    .mocked(rentARootService.fetchRequests)
    .mockResolvedValueOnce([request()])
    .mockResolvedValueOnce([request({ state: 'APPROVED' })]);

  renderRequests();
  await user.click(await screen.findByRole('button', { name: 'Approve' }));

  expect(screen.getByTestId('dialogbox')).toHaveTextContent(
    /requested by alice/i
  );
  expect(screen.getByTestId('dialogbox')).toHaveTextContent('server-one');
  const confirm = screen.getAllByRole('button', { name: 'Approve' }).at(-1)!;
  await user.click(confirm);
  await user.click(confirm);

  await waitFor(() => {
    expect(rentARootService.approveRequest).toHaveBeenCalledWith(
      'cluster',
      'request-1'
    );
  });
  expect(rentARootService.approveRequest).toHaveBeenCalledTimes(1);
  await waitFor(() => {
    expect(rentARootService.fetchRequests).toHaveBeenCalledTimes(2);
  });
  expect(await screen.findByText('Approved')).toBeInTheDocument();
});

test('shows action failures accessibly and does not downgrade the request', async () => {
  const user = userEvent.setup({ advanceTimers: jest.advanceTimersByTime });
  jest
    .mocked(rentARootService.fetchRequests)
    .mockResolvedValue([request({ state: 'APPROVED' })]);
  jest
    .mocked(rentARootService.denyRequest)
    .mockRejectedValue(new Error('MFA verification failed'));

  renderRequests();
  await user.click(await screen.findByRole('button', { name: 'Revoke' }));
  await user.click(screen.getAllByRole('button', { name: 'Revoke' }).at(-1)!);

  expect(
    await screen.findByText(/Complete MFA verification and try again/)
  ).toBeInTheDocument();
  expect(screen.getByText(/Unable to revoke root access/)).toBeInTheDocument();
  expect(rentARootService.denyRequest).toHaveBeenCalledWith(
    'cluster',
    'request-1'
  );
  expect(rentARootService.fetchRequests).toHaveBeenCalledTimes(1);
});

test('converges another reviewer status through the next poll', async () => {
  jest
    .mocked(rentARootService.fetchRequests)
    .mockResolvedValueOnce([request({ state: 'PENDING' })])
    .mockResolvedValueOnce([request({ state: 'APPROVED' })]);

  renderRequests();
  expect(await screen.findByText('Pending')).toBeInTheDocument();

  await act(async () => jest.advanceTimersByTime(3000));
  expect(await screen.findByText('Approved')).toBeInTheDocument();
});

test('removes a locally expired request before the next server refresh', async () => {
  jest
    .mocked(rentARootService.fetchRequests)
    .mockResolvedValue([
      request({ metadataExpiry: '2026-11-25T10:00:00.500Z' }),
    ]);

  renderRequests();
  expect(await screen.findByText('alice')).toBeInTheDocument();

  await act(async () => jest.advanceTimersByTime(1000));
  expect(screen.queryByText('alice')).not.toBeInTheDocument();
  expect(screen.getByText('No root access requests')).toBeInTheDocument();
});
