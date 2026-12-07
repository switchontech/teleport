/**
 * Teleport
 * Copyright (C) 2026  Gravitational, Inc.
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 */

export type VAEAccessUser = {
  username: string;
};

export type VAEAccessApplication = {
  name: string;
  displayName: string;
};

export type VAEAccessCatalog = {
  users: VAEAccessUser[];
  applications: VAEAccessApplication[];
};

export type VAEAccessGrant = {
  id: string;
  username?: string;
  applicationName: string;
  applicationDisplayName: string;
  reason: string;
  state: 'PENDING' | 'APPROVED' | 'DENIED';
  expires: string;
};

export type VAEAccessHistoryEntry = {
  username: string;
  applicationName: string;
  applicationDisplayName: string;
  grantedBy: string;
  reason: string;
  grantedAt: string;
  expiresAt: string;
  status: 'EXPIRED' | 'REVOKED';
  endedAt: string;
  revokedBy?: string;
};

export type VAEAccessHistoryPage = {
  items: VAEAccessHistoryEntry[];
  nextKey?: string;
};

// This is intentionally the entire browser-controlled request shape. The
// server derives the cluster, resources, roles, annotations and expiry.
export type CreateVAEAccessGrant = {
  username: string;
  applicationName: string;
  ttlMinutes: number;
  reason: string;
};
