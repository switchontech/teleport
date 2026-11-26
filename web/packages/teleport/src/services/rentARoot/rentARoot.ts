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

import { CreateRentARootRequest, RentARootRequest } from './types';

const service = {
  createRequest(
    clusterId: string,
    request: CreateRentARootRequest
  ): Promise<RentARootRequest> {
    return api.post(cfg.getRentARootRequestsUrl(clusterId), request);
  },

  fetchMyRequests(clusterId: string): Promise<RentARootRequest[]> {
    return api.get(cfg.getRentARootMyRequestsUrl(clusterId));
  },

  fetchRequests(clusterId: string): Promise<RentARootRequest[]> {
    return api.get(cfg.getRentARootRequestsUrl(clusterId));
  },

  async approveRequest(clusterId: string, requestId: string): Promise<void> {
    return service.setRequestState(clusterId, requestId, 'approve');
  },

  async denyRequest(clusterId: string, requestId: string): Promise<void> {
    return service.setRequestState(clusterId, requestId, 'deny');
  },

  async setRequestState(
    clusterId: string,
    requestId: string,
    action: 'approve' | 'deny'
  ): Promise<void> {
    // Access-request reviews require a single-use admin-action assertion.
    // The server intentionally does not accept reusable MFA for this action.
    const mfaResponse = await auth.getMfaChallengeResponseForAdminAction();
    await api.post(
      cfg.getRentARootRequestActionUrl(clusterId, requestId, action),
      {},
      null,
      mfaResponse
    );
  },
};

export default service;
