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

import { render, screen } from 'design/utils/testing';

import { ResourceCard } from './CardsView/ResourceCard';
import { ResourceListItem } from './ListView/ResourceListItem';
import { makeUnifiedResourceViewItemNode } from './shared/viewItemsFactory';
import { PinningSupport, UnifiedResourceNode } from './types';

const viewItem = makeUnifiedResourceViewItemNode(
  {
    kind: 'node',
    id: 'node-id',
    hostname: 'offline-node',
    labels: [],
    addr: 'private.example.com:3022',
    tunnel: false,
    subKind: 'teleport',
    offline: true,
  },
  { ActionButton: <span /> }
);

const props = {
  pinned: false,
  pinResource: jest.fn(),
  selectResource: jest.fn(),
  selected: false,
  pinningSupport: PinningSupport.Supported,
  onShowStatusInfo: jest.fn(),
  showingStatusInfo: false,
  viewItem,
};

test('offline node list row displays its status without an address', () => {
  render(<ResourceListItem {...props} expandAllLabels={false} />);

  expect(screen.getByText('Offline')).toBeInTheDocument();
  expect(
    screen.queryByText('private.example.com:3022')
  ).not.toBeInTheDocument();
});

test('offline node card displays its status without an address', () => {
  render(<ResourceCard {...props} />);

  expect(screen.getByText('Offline')).toBeInTheDocument();
  expect(
    screen.queryByText('private.example.com:3022')
  ).not.toBeInTheDocument();
});

test('live node retains its address and has no offline status', () => {
  const liveViewItem = makeUnifiedResourceViewItemNode(
    { ...node, offline: false },
    { ActionButton: <span /> }
  );

  expect(liveViewItem.listViewProps.addr).toBe('private.example.com:3022');
  expect(liveViewItem.cardViewProps.secondaryDesc).toBe(
    'private.example.com:3022'
  );
  expect(liveViewItem.offline).toBe(false);
});

const node: UnifiedResourceNode = {
  kind: 'node',
  id: 'node-id',
  hostname: 'offline-node',
  labels: [],
  addr: 'private.example.com:3022',
  tunnel: false,
  subKind: 'teleport',
};
