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

import {
  CreateVAEAccessGrant,
  VAEAccessCatalog,
  VAEAccessGrant,
  VAEAccessHistoryPage,
} from './types';

const service = {
  fetchCatalog(clusterId: string): Promise<VAEAccessCatalog> {
    return api.get(cfg.getVAEAccessCatalogUrl(clusterId));
  },

  fetchGrants(clusterId: string): Promise<VAEAccessGrant[]> {
    return api.get(cfg.getVAEAccessGrantsUrl(clusterId));
  },

  fetchMine(clusterId: string): Promise<VAEAccessGrant | null> {
    return api.get(cfg.getVAEAccessMineUrl(clusterId));
  },

  fetchHistory(
    clusterId: string,
    startKey?: string
  ): Promise<VAEAccessHistoryPage> {
    return api.get(cfg.getVAEAccessHistoryUrl(clusterId, startKey));
  },

  async createGrant(
    clusterId: string,
    request: CreateVAEAccessGrant
  ): Promise<VAEAccessGrant> {
    const mfaResponse = await auth.getMfaChallengeResponseForAdminAction();
    return api.post(
      cfg.getVAEAccessGrantsUrl(clusterId),
      request,
      null,
      mfaResponse
    );
  },

  async revokeGrant(clusterId: string, requestId: string): Promise<void> {
    const mfaResponse = await auth.getMfaChallengeResponseForAdminAction();
    await api.post(
      cfg.getVAEAccessGrantRevokeUrl(clusterId, requestId),
      {},
      null,
      mfaResponse
    );
  },
};

export default service;
