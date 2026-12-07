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
 */

import { useCallback, useEffect, useRef, useState } from 'react';
import { useHistory } from 'react-router';

import {
  Alert,
  Box,
  ButtonPrimary,
  Card,
  Flex,
  Indicator,
  Status,
  Text,
} from 'design';

import { useTeleport } from 'teleport';
import AjaxPoller from 'teleport/components/AjaxPoller';
import {
  FeatureBox,
  FeatureHeader,
  FeatureHeaderTitle,
} from 'teleport/components/Layout';
import cfg from 'teleport/config';
import { ApiError } from 'teleport/services/api/parseError';
import { VAEAccessGrant } from 'teleport/services/vaeAccess/types';
import vaeAccessService from 'teleport/services/vaeAccess/vaeAccess';
import websession from 'teleport/services/websession';

export function ActivateVaeAccess({
  clusterId = cfg.proxyCluster,
}: {
  clusterId?: string;
}) {
  const history = useHistory();

  return (
    <FeatureBox>
      <FeatureHeader>
        <FeatureHeaderTitle>Remote desktop access</FeatureHeaderTitle>
      </FeatureHeader>
      <Box maxWidth="560px" mx="auto">
        <VaeDesktopAccess
          clusterId={clusterId}
          onActivated={() =>
            history.push(
              `${cfg.getUnifiedResourcesRoute(clusterId)}?pinnedOnly=false`
            )
          }
        />
      </Box>
    </FeatureBox>
  );
}

export function VaeDesktopAccess({
  clusterId,
  onActivated,
}: {
  clusterId: string;
  onActivated: () => void | Promise<void>;
}) {
  const ctx = useTeleport();
  const [grant, setGrant] = useState<VAEAccessGrant | null>();
  const [error, setError] = useState('');
  const [isActivating, setIsActivating] = useState(false);
  const mounted = useRef(false);
  const activating = useRef(false);
  const loggingOut = useRef(false);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const logoutForRevokedGrant = useCallback(() => {
    if (loggingOut.current) {
      return;
    }
    loggingOut.current = true;
    if (mounted.current) {
      setGrant(null);
      setError('');
    }
    websession.logout();
  }, []);

  const refresh = useCallback(async () => {
    if (loggingOut.current) {
      return;
    }
    const activeRequestId = ctx.storeUser.getAccessRequestId();
    const canActivateVAEAccess = ctx.storeUser.state?.canActivateVAEAccess;
    try {
      const grant = await vaeAccessService.fetchMine(clusterId);
      if (loggingOut.current) {
        return;
      }
      if (
        (!grant || grant.id !== activeRequestId) &&
        activeRequestId &&
        canActivateVAEAccess
      ) {
        logoutForRevokedGrant();
        return;
      }
      if (mounted.current) {
        setGrant(grant);
        setError('');
      }
    } catch (error) {
      if (loggingOut.current) {
        return;
      }
      if (
        error instanceof ApiError &&
        error.response.status === 403 &&
        activeRequestId &&
        canActivateVAEAccess
      ) {
        logoutForRevokedGrant();
        return;
      }
      if (mounted.current) {
        setError('Unable to load VAE application access. Please try again.');
      }
    }
  }, [clusterId, ctx, logoutForRevokedGrant]);

  const expired = Boolean(
    grant && (!grant.expires || new Date(grant.expires).getTime() <= Date.now())
  );
  const isActive = Boolean(
    grant && ctx.storeUser.getAccessRequestId() === grant.id
  );
  async function activate() {
    if (!grant || expired || grant.state !== 'APPROVED' || activating.current)
      return;
    activating.current = true;
    setIsActivating(true);
    setError('');
    try {
      const activeRequestId = ctx.storeUser.getAccessRequestId();
      if (activeRequestId && activeRequestId !== grant.id) {
        throw new Error('a different access request is active');
      }
      if (activeRequestId !== grant.id) {
        await websession.renewSession({ requestId: grant.id });
        const user = await ctx.userService.refreshUserContext();
        if (user.accessRequestId !== grant.id)
          throw new Error('VAE access request was not activated');
        ctx.storeUser.setState(user);
      }
      await onActivated();
    } catch {
      if (mounted.current) {
        setError('Unable to activate remote desktop access. Please try again.');
      }
    } finally {
      activating.current = false;
      if (mounted.current) {
        setIsActivating(false);
      }
    }
  }

  return (
    <>
      <AjaxPoller onFetch={refresh} />
      {error && (
        <Alert kind="danger" mb={3}>
          {error}
        </Alert>
      )}
      {grant === undefined && !error ? (
        <Box textAlign="center" m={10}>
          <Indicator />
        </Box>
      ) : null}
      {grant && !expired && grant.state === 'APPROVED' ? (
        <Card p={3}>
          <Flex
            alignItems="center"
            gap={3}
            css={{ overflowX: 'auto', whiteSpace: 'nowrap' }}
          >
            <Status kind="success" variant="filled-tonal">
              {isActive ? 'Active' : 'Access approved'}
            </Status>
            <Text bold>{grant.applicationDisplayName}</Text>
            <Text color="text.slightlyMuted">
              Available until {new Date(grant.expires).toLocaleString()}
            </Text>
            <ButtonPrimary
              size="small"
              ml="auto"
              css={{ flexShrink: 0 }}
              disabled={isActivating}
              onClick={activate}
            >
              {isActivating
                ? 'Activating…'
                : isActive
                  ? 'Open remote desktop'
                  : 'Activate remote desktop'}
            </ButtonPrimary>
          </Flex>
        </Card>
      ) : null}
    </>
  );
}
