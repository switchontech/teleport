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

import { ComponentProps } from 'react';

import {
  act,
  fireEvent,
  render,
  screen,
  userEvent,
  waitFor,
} from 'design/utils/testing';

import rentARootService from 'teleport/services/rentARoot/rentARoot';
import { RentARootRequest } from 'teleport/services/rentARoot/types';

import { RequestRootDialog } from './RequestRootDialog';

jest.mock('teleport/services/rentARoot/rentARoot', () => ({
  __esModule: true,
  default: {
    createRequest: jest.fn(),
    fetchMyRequests: jest.fn(),
  },
}));

const node = { id: 'node-1', hostname: 'server-one' };
const otherNode = { id: 'node-2', hostname: 'server-two' };

const request = (
  overrides: Partial<RentARootRequest> = {}
): RentARootRequest => ({
  id: 'request-1',
  nodeId: node.id,
  nodeName: node.id,
  nodeDisplayName: node.hostname,
  reason: 'Repair incident',
  state: 'PENDING',
  created: '2099-11-25T10:00:00Z',
  accessExpiry: '2099-11-25T11:00:00Z',
  metadataExpiry: '2099-11-25T11:00:00Z',
  ...overrides,
});

beforeEach(() => {
  jest.mocked(rentARootService.fetchMyRequests).mockResolvedValue([]);
  jest.mocked(rentARootService.createRequest).mockReset();
});

afterEach(() => {
  jest.useRealTimers();
  jest.clearAllMocks();
});

test('requires a reason and sends only the selected node and reason', async () => {
  const user = userEvent.setup();
  jest
    .mocked(rentARootService.createRequest)
    .mockResolvedValue(request({ state: 'PENDING' }));

  renderDialog();
  await act(async () => {});

  expect(
    screen.getByRole('button', { name: 'Request root access' })
  ).toBeDisabled();
  expect(
    screen.getByRole('heading', { name: 'Request root access for server-one' })
  ).toBeInTheDocument();

  await user.type(screen.getByLabelText(/Reason/), '  Repair incident  ');
  await user.click(screen.getByRole('button', { name: 'Request root access' }));

  await waitFor(() => {
    expect(rentARootService.createRequest).toHaveBeenCalledWith('cluster', {
      nodeId: node.id,
      reason: 'Repair incident',
    });
  });
});

test('prevents duplicate submission while a request is in flight', async () => {
  let resolve: (value: RentARootRequest) => void = () => undefined;
  jest.mocked(rentARootService.createRequest).mockReturnValue(
    new Promise<RentARootRequest>(r => {
      resolve = r;
    })
  );

  renderDialog();
  await act(async () => {});
  fireEvent.change(screen.getByLabelText(/Reason/), {
    target: { value: 'Repair incident' },
  });
  const submit = screen.getByRole('button', { name: 'Request root access' });
  fireEvent.click(submit);
  fireEvent.click(submit);

  expect(rentARootService.createRequest).toHaveBeenCalledTimes(1);
  await act(async () => resolve(request()));
});

test('shows the saved request when its create response fails', async () => {
  const user = userEvent.setup();
  jest
    .mocked(rentARootService.createRequest)
    .mockRejectedValue(new Error('response lost'));
  jest
    .mocked(rentARootService.fetchMyRequests)
    .mockResolvedValueOnce([])
    .mockResolvedValue([request()]);

  renderDialog();
  await act(async () => {});
  await user.type(screen.getByLabelText(/Reason/), 'Repair incident');
  await user.click(screen.getByRole('button', { name: 'Request root access' }));

  expect(await screen.findByText(/Request pending/)).toBeInTheDocument();
  expect(
    screen.queryByText(/Unable to request root access/)
  ).not.toBeInTheDocument();
});

test('shows an error when create fails and no request was saved', async () => {
  const user = userEvent.setup();
  jest
    .mocked(rentARootService.createRequest)
    .mockRejectedValue(new Error('rejected'));

  renderDialog();
  await act(async () => {});
  await user.type(screen.getByLabelText(/Reason/), 'Repair incident');
  await user.click(screen.getByRole('button', { name: 'Request root access' }));

  expect(
    await screen.findByText(/Unable to request root access/)
  ).toBeInTheDocument();
});

test.each([
  ['PENDING', 'Request pending'],
  ['APPROVED', 'Activate root access'],
  ['DENIED', 'Request denied'],
])('renders the %s request state without role data', async (state, text) => {
  const responseWithRawRole = {
    ...request({ state: state as RentARootRequest['state'] }),
    roles: ['not-for-ui'],
  };
  jest
    .mocked(rentARootService.fetchMyRequests)
    .mockResolvedValue([responseWithRawRole]);

  renderDialog();

  expect(await screen.findByText(new RegExp(text))).toBeInTheDocument();
  expect(document.body.textContent).not.toContain('rent-a-root');
  expect(document.body.textContent).not.toContain('not-for-ui');
});

test('renders an expired request as eligible to request again', async () => {
  jest.mocked(rentARootService.fetchMyRequests).mockResolvedValue([
    request({
      accessExpiry: '2020-01-01T00:00:00Z',
      metadataExpiry: '2020-01-01T00:00:00Z',
    }),
  ]);

  renderDialog();

  expect(await screen.findByText(/Request expired/)).toBeInTheDocument();
  await userEvent.setup().type(screen.getByLabelText(/Reason/), 'New incident');
  expect(
    screen.getByRole('button', { name: 'Request root access' })
  ).toBeEnabled();
});

test('only blocks the same node when another node has an active request', async () => {
  jest
    .mocked(rentARootService.fetchMyRequests)
    .mockResolvedValue([request({ state: 'APPROVED' })]);

  const { unmount } = renderDialog();
  expect(
    await screen.findByRole('button', { name: 'Activate root access' })
  ).toBeInTheDocument();
  unmount();

  renderDialog({ node: otherNode });
  await act(async () => {});
  await userEvent.setup().type(screen.getByLabelText(/Reason/), 'New incident');
  expect(
    screen.getByRole('button', { name: 'Request root access' })
  ).toBeEnabled();
});

test('polls every three seconds only while the dialog is open', async () => {
  jest.useFakeTimers();
  const { unmount } = renderDialog();

  await act(async () => {});
  expect(rentARootService.fetchMyRequests).toHaveBeenCalledTimes(1);
  await act(async () => jest.advanceTimersByTime(3000));
  expect(rentARootService.fetchMyRequests).toHaveBeenCalledTimes(2);

  unmount();
  await act(async () => jest.advanceTimersByTime(6000));
  expect(rentARootService.fetchMyRequests).toHaveBeenCalledTimes(2);
});

test('activates an approved request', async () => {
  const onActivate = jest.fn().mockResolvedValue('request-1');
  jest
    .mocked(rentARootService.fetchMyRequests)
    .mockResolvedValue([request({ state: 'APPROVED' })]);

  renderDialog({ onActivate });
  await userEvent
    .setup()
    .click(await screen.findByRole('button', { name: 'Activate root access' }));

  await waitFor(() => expect(onActivate).toHaveBeenCalledWith('request-1'));
  expect(
    screen.getByRole('button', { name: 'Open root SSH' })
  ).toBeInTheDocument();
});

test('does not treat an unrelated active access request as root access', async () => {
  const onEndRootAccess = jest.fn();
  jest
    .mocked(rentARootService.fetchMyRequests)
    .mockResolvedValue([request({ state: 'APPROVED' })]);

  renderDialog({ activeRequestId: 'unrelated-request', onEndRootAccess });

  expect(
    await screen.findByRole('button', { name: 'Activate root access' })
  ).toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: 'End root access' })
  ).not.toBeInTheDocument();
  expect(onEndRootAccess).not.toHaveBeenCalled();
});

test('only enables ending root access for the matching request and node', async () => {
  const onEndRootAccess = jest.fn().mockResolvedValue(undefined);
  jest
    .mocked(rentARootService.fetchMyRequests)
    .mockResolvedValue([request({ state: 'APPROVED' })]);

  renderDialog({ activeRequestId: 'request-1', onEndRootAccess });

  await userEvent
    .setup()
    .click(await screen.findByRole('button', { name: 'End root access' }));
  await waitFor(() => expect(onEndRootAccess).toHaveBeenCalledTimes(1));
});

test('keeps switchback available when the matching active session is later denied', async () => {
  jest.useFakeTimers();
  const onActivate = jest.fn().mockResolvedValue('request-1');
  const onEndRootAccess = jest.fn().mockResolvedValue(undefined);
  jest
    .mocked(rentARootService.fetchMyRequests)
    .mockResolvedValueOnce([request({ state: 'APPROVED' })])
    .mockResolvedValue([request({ state: 'DENIED' })]);

  renderDialog({ onActivate, onEndRootAccess });
  await act(async () => {});
  fireEvent.click(
    screen.getByRole('button', { name: 'Activate root access' })
  );
  await act(async () => {});
  expect(onActivate).toHaveBeenCalledWith('request-1');

  await act(async () => jest.advanceTimersByTime(3000));

  expect(
    screen.getByText(/This request was denied after activation/)
  ).toBeInTheDocument();
  expect(
    screen.queryByText('Root access is active for this node.')
  ).not.toBeInTheDocument();
  expect(
    screen.getByRole('button', { name: 'End root access' })
  ).toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: 'Open root SSH' })
  ).not.toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: 'Request root access' })
  ).not.toBeInTheDocument();

  fireEvent.click(screen.getByRole('button', { name: 'End root access' }));
  await act(async () => {});
  expect(onEndRootAccess).toHaveBeenCalledTimes(1);
  expect(
    screen.queryByRole('button', { name: 'End root access' })
  ).not.toBeInTheDocument();
  expect(
    screen.getByRole('button', { name: 'Request root access' })
  ).toBeDisabled();
});

test('does not offer switchback for a denied request without the current session ID', async () => {
  jest
    .mocked(rentARootService.fetchMyRequests)
    .mockResolvedValue([request({ state: 'DENIED' })]);

  renderDialog();

  expect(await screen.findByText(/Request denied/)).toBeInTheDocument();
  expect(
    screen.queryByRole('button', { name: 'End root access' })
  ).not.toBeInTheDocument();
  expect(
    screen.getByRole('button', { name: 'Request root access' })
  ).toBeDisabled();
});

test('opens root SSH only after the matching request is active', async () => {
  const onOpenRootSsh = jest.fn();
  jest
    .mocked(rentARootService.fetchMyRequests)
    .mockResolvedValue([request({ state: 'APPROVED' })]);

  renderDialog({ activeRequestId: 'request-1', onOpenRootSsh });

  await userEvent
    .setup()
    .click(await screen.findByRole('button', { name: 'Open root SSH' }));

  expect(onOpenRootSsh).toHaveBeenCalledTimes(1);
});

test('does not enable ending root access for the matching request on another node', async () => {
  jest
    .mocked(rentARootService.fetchMyRequests)
    .mockResolvedValue([request({ state: 'APPROVED' })]);

  renderDialog({ node: otherNode, activeRequestId: 'request-1' });

  await act(async () => {});
  expect(
    screen.queryByRole('button', { name: 'End root access' })
  ).not.toBeInTheDocument();
});

test('shows polling failures and keeps submission disabled until the first successful load', async () => {
  let resolve: (requests: RentARootRequest[]) => void = () => undefined;
  jest.mocked(rentARootService.fetchMyRequests).mockReturnValue(
    new Promise<RentARootRequest[]>(r => {
      resolve = r;
    })
  );

  jest.useFakeTimers();
  renderDialog();
  await userEvent
    .setup({ advanceTimers: jest.advanceTimersByTime })
    .type(screen.getByLabelText(/Reason/), 'Repair incident');
  expect(
    screen.getByRole('button', { name: 'Request root access' })
  ).toBeDisabled();

  await act(async () => resolve([]));
  expect(
    screen.getByRole('button', { name: 'Request root access' })
  ).toBeEnabled();

  jest
    .mocked(rentARootService.fetchMyRequests)
    .mockRejectedValueOnce(new Error('network failure'));
  await act(async () => jest.advanceTimersByTime(3000));
  expect(
    await screen.findByText(
      'Unable to check root access status. Please try again.'
    )
  ).toBeInTheDocument();
});

test('does not update after the dialog closes while a status request is pending', async () => {
  let resolve: (requests: RentARootRequest[]) => void = () => undefined;
  jest.mocked(rentARootService.fetchMyRequests).mockReturnValue(
    new Promise<RentARootRequest[]>(r => {
      resolve = r;
    })
  );

  const { unmount } = renderDialog();
  unmount();
  await act(async () => resolve([request()]));
});

function renderDialog(
  props: Partial<ComponentProps<typeof RequestRootDialog>> = {}
) {
  return render(
    <RequestRootDialog
      clusterId="cluster"
      node={node}
      onActivate={jest.fn().mockResolvedValue(undefined)}
      onEndRootAccess={jest.fn().mockResolvedValue(undefined)}
      onOpenRootSsh={jest.fn()}
      onClose={jest.fn()}
      {...props}
    />
  );
}
