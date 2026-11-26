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

export type RentARootRequestState = 'PENDING' | 'APPROVED' | 'DENIED';

export type RentARootRequest = {
  id: string;
  user?: string;
  nodeId: string;
  nodeName: string;
  nodeDisplayName: string;
  reason: string;
  state: RentARootRequestState;
  created: string;
  accessExpiry: string;
  metadataExpiry: string;
};

export type CreateRentARootRequest = {
  nodeId: string;
  reason: string;
};
