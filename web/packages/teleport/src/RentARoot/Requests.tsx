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

import { format, formatDistanceStrict } from 'date-fns';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import {
  Alert,
  Box,
  Button,
  ButtonSecondary,
  ButtonWarning,
  Flex,
  Indicator,
  P1,
  Text,
} from 'design';
import Table, { Cell } from 'design/DataTable';
import Dialog, {
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from 'design/DialogConfirmation';

import AjaxPoller from 'teleport/components/AjaxPoller';
import {
  FeatureBox,
  FeatureHeader,
  FeatureHeaderTitle,
} from 'teleport/components/Layout';
import cfg from 'teleport/config';
import rentARootService from 'teleport/services/rentARoot/rentARoot';
import {
  RentARootRequest,
  RentARootRequestState,
} from 'teleport/services/rentARoot/types';

type ReviewAction = 'approve' | 'deny';

type PendingAction = {
  request: RentARootRequest;
  action: ReviewAction;
};

export function Requests({
  clusterId = cfg.proxyCluster,
}: {
  clusterId?: string;
}) {
  const [requests, setRequests] = useState<RentARootRequest[]>([]);
  const [hasLoaded, setHasLoaded] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [actionError, setActionError] = useState('');
  const [pendingAction, setPendingAction] = useState<PendingAction>();
  const [isSubmittingAction, setIsSubmittingAction] = useState(false);
  const [now, setNow] = useState(Date.now());
  const mounted = useRef(false);
  const refreshInFlight = useRef<Promise<void> | undefined>(undefined);
  const actionSelected = useRef(false);
  const actionInFlight = useRef(false);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);

  const refresh = useCallback(() => {
    if (refreshInFlight.current) {
      return refreshInFlight.current;
    }

    const request = rentARootService
      .fetchRequests(clusterId)
      .then(requests => {
        if (mounted.current) {
          setRequests(requests);
          setHasLoaded(true);
          setLoadError('');
        }
      })
      .catch(() => {
        if (mounted.current) {
          setLoadError(
            'Unable to load root access requests. Please try again.'
          );
        }
      })
      .finally(() => {
        refreshInFlight.current = undefined;
      });

    refreshInFlight.current = request;
    return request;
  }, [clusterId]);

  const refreshAfterAction = useCallback(async () => {
    if (refreshInFlight.current) {
      await refreshInFlight.current;
    }
    return refresh();
  }, [refresh]);

  const visibleRequests = useMemo(
    () => requests.filter(request => isCurrent(request, now)),
    [now, requests]
  );

  function requestAction(request: RentARootRequest, action: ReviewAction) {
    if (actionSelected.current || actionInFlight.current) {
      return;
    }
    actionSelected.current = true;
    setActionError('');
    setPendingAction({ request, action });
  }

  function cancelAction() {
    if (isSubmittingAction) {
      return;
    }
    actionSelected.current = false;
    setActionError('');
    setPendingAction(undefined);
  }

  async function confirmAction() {
    if (!pendingAction || actionInFlight.current) {
      return;
    }

    actionInFlight.current = true;
    setIsSubmittingAction(true);
    setActionError('');
    try {
      if (pendingAction.action === 'approve') {
        await rentARootService.approveRequest(
          clusterId,
          pendingAction.request.id
        );
      } else {
        await rentARootService.denyRequest(clusterId, pendingAction.request.id);
      }
      if (mounted.current) {
        actionSelected.current = false;
        setPendingAction(undefined);
        await refreshAfterAction();
      }
    } catch {
      if (mounted.current) {
        setActionError(
          `Unable to ${actionLabel(pendingAction).toLowerCase()} root access. Complete MFA verification and try again.`
        );
      }
    } finally {
      actionInFlight.current = false;
      if (mounted.current) {
        setIsSubmittingAction(false);
      }
    }
  }

  return (
    <FeatureBox>
      <AjaxPoller onFetch={refresh} />
      <FeatureHeader>
        <FeatureHeaderTitle>Root Access Requests</FeatureHeaderTitle>
      </FeatureHeader>
      {loadError && <Alert kind="danger">{loadError}</Alert>}
      {!hasLoaded && !loadError ? (
        <Box textAlign="center" m={10}>
          <Indicator />
        </Box>
      ) : (
        <Table
          data={visibleRequests}
          columns={[
            {
              key: 'user',
              headerText: 'Requester',
              render: request => <Cell>{request.user || '-'}</Cell>,
            },
            {
              key: 'nodeName',
              headerText: 'Node',
              render: request => <NodeCell request={request} />,
            },
            {
              key: 'reason',
              headerText: 'Reason',
              render: request => <Cell>{request.reason}</Cell>,
            },
            {
              key: 'created',
              headerText: 'Requested',
              render: request => (
                <Cell>{format(new Date(request.created), 'PP p')}</Cell>
              ),
            },
            {
              altKey: 'expires',
              headerText: 'Expires In',
              render: request => <Cell>{formatExpiry(request, now)}</Cell>,
            },
            {
              key: 'state',
              headerText: 'Status',
              render: request => <Cell>{statusText(request.state)}</Cell>,
            },
            {
              altKey: 'actions',
              headerText: 'Actions',
              render: request => (
                <ActionCell
                  request={request}
                  disabled={actionSelected.current || actionInFlight.current}
                  onApprove={() => requestAction(request, 'approve')}
                  onDeny={() => requestAction(request, 'deny')}
                />
              ),
            },
          ]}
          emptyText="No root access requests"
        />
      )}
      {pendingAction && (
        <ConfirmActionDialog
          pendingAction={pendingAction}
          error={actionError}
          isSubmitting={isSubmittingAction}
          onCancel={cancelAction}
          onConfirm={confirmAction}
        />
      )}
    </FeatureBox>
  );
}

function NodeCell({ request }: { request: RentARootRequest }) {
  return (
    <Cell>
      <Text>{request.nodeDisplayName || request.nodeName}</Text>
      {request.nodeDisplayName &&
        request.nodeDisplayName !== request.nodeName && (
          <Text typography="body2" color="text.slightlyMuted">
            {request.nodeName}
          </Text>
        )}
    </Cell>
  );
}

function ActionCell({
  request,
  disabled,
  onApprove,
  onDeny,
}: {
  request: RentARootRequest;
  disabled: boolean;
  onApprove: () => void;
  onDeny: () => void;
}) {
  if (request.state === 'DENIED') {
    return <Cell align="left" />;
  }

  return (
    <Cell align="left">
      <Flex gap={2}>
        {request.state === 'PENDING' && (
          <Button size="small" disabled={disabled} onClick={onApprove}>
            Approve
          </Button>
        )}
        <ButtonWarning size="small" disabled={disabled} onClick={onDeny}>
          {request.state === 'APPROVED' ? 'Revoke' : 'Deny'}
        </ButtonWarning>
      </Flex>
    </Cell>
  );
}

function ConfirmActionDialog({
  pendingAction,
  error,
  isSubmitting,
  onCancel,
  onConfirm,
}: {
  pendingAction: PendingAction;
  error: string;
  isSubmitting: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const { action, request } = pendingAction;
  const label = actionLabel(pendingAction);
  const node = request.nodeDisplayName || request.nodeName;

  return (
    <Dialog onClose={onCancel} open={true}>
      <DialogHeader>
        <DialogTitle>{label} root access?</DialogTitle>
      </DialogHeader>
      <DialogContent width="500px">
        <P1>
          {label} root access requested by{' '}
          <Text as="span" bold>
            {request.user}
          </Text>{' '}
          for{' '}
          <Text as="span" bold>
            {node}
          </Text>
          ?
        </P1>
        {error && (
          <Alert kind="danger" mt={3}>
            {error}
          </Alert>
        )}
      </DialogContent>
      <DialogFooter>
        <Button
          mr={3}
          intent={action === 'deny' ? 'danger' : 'primary'}
          disabled={isSubmitting}
          onClick={onConfirm}
        >
          {label}
        </Button>
        <ButtonSecondary disabled={isSubmitting} onClick={onCancel}>
          Cancel
        </ButtonSecondary>
      </DialogFooter>
    </Dialog>
  );
}

function actionLabel({ action, request }: PendingAction) {
  if (action === 'approve') {
    return 'Approve';
  }
  return request.state === 'APPROVED' ? 'Revoke' : 'Deny';
}

function isCurrent(request: RentARootRequest, now: number) {
  const expiry =
    request.state === 'APPROVED'
      ? request.accessExpiry
      : request.metadataExpiry;
  return new Date(expiry).getTime() > now;
}

function formatExpiry(request: RentARootRequest, now: number) {
  const expiry =
    request.state === 'APPROVED'
      ? request.accessExpiry
      : request.metadataExpiry;
  return formatDistanceStrict(now, new Date(expiry), { addSuffix: true });
}

function statusText(state: RentARootRequestState) {
  return state[0] + state.slice(1).toLowerCase();
}
