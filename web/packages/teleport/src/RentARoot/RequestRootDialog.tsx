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

import { useEffect, useRef, useState } from 'react';

import { Alert, ButtonPrimary, ButtonSecondary, P1 } from 'design';
import Dialog, {
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from 'design/Dialog';
import { FieldTextArea } from 'shared/components/FieldTextArea/FieldTextArea';
import { Validation } from 'shared/components/Validation/Validation';

import AjaxPoller from 'teleport/components/AjaxPoller';
import rentARootService from 'teleport/services/rentARoot/rentARoot';
import {
  RentARootRequest,
  RentARootRequestState,
} from 'teleport/services/rentARoot/types';

type Node = {
  id: string;
  hostname: string;
};

type Props = {
  clusterId: string;
  node: Node;
  activeRequestId?: string;
  onActivate(requestId: string): Promise<string | undefined>;
  onEndRootAccess(): Promise<string | undefined>;
  onOpenRootSsh(): void;
  onClose(): void;
};

type RequestStatus = RentARootRequestState | 'EXPIRED';

export function RequestRootDialog({
  clusterId,
  node,
  activeRequestId,
  onActivate,
  onEndRootAccess,
  onOpenRootSsh,
  onClose,
}: Props) {
  const [reason, setReason] = useState('');
  const [requests, setRequests] = useState<RentARootRequest[]>([]);
  const [hasLoaded, setHasLoaded] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [actionError, setActionError] = useState('');
  const [isProcessing, setIsProcessing] = useState(false);
  const [currentRequestId, setCurrentRequestId] = useState(activeRequestId);
  const mounted = useRef(false);
  const submitting = useRef(false);
  const activating = useRef(false);
  const endingRootAccess = useRef(false);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  useEffect(() => {
    setCurrentRequestId(activeRequestId);
  }, [activeRequestId]);

  const request = getRequestForNode(requests, node.id);
  const status = getRequestStatus(request);
  const canRequest = !status || status === 'DENIED' || status === 'EXPIRED';
  // A current access-request ID comes from the browser session, not from a
  // request row. Keep its matching workflow row available for switchback even
  // if an administrator denies it after activation: denial does not revoke an
  // already-issued certificate/session. It must not, however, unlock another
  // root SSH connection.
  const activeRootRequest = getActiveRootRequest(
    requests,
    currentRequestId,
    node.id
  );
  const hasActiveRootAccess = Boolean(hasLoaded && activeRootRequest);
  const canOpenRootSsh = activeRootRequest?.state === 'APPROVED';

  function refresh() {
    return rentARootService
      .fetchMyRequests(clusterId)
      .then(requests => {
        if (mounted.current) {
          setRequests(requests);
          setHasLoaded(true);
          setLoadError('');
        }
      })
      .catch(() => {
        if (mounted.current) {
          setLoadError('Unable to check root access status. Please try again.');
        }
      });
  }

  function runAction(action: () => Promise<void>, error: string) {
    setActionError('');
    setIsProcessing(true);
    action()
      .catch(() => {
        if (mounted.current) {
          setActionError(error);
        }
      })
      .finally(() => {
        if (mounted.current) {
          setIsProcessing(false);
        }
      });
  }

  function submitRequest() {
    const trimmedReason = reason.trim();
    if (!hasLoaded || !trimmedReason || submitting.current) {
      return;
    }

    submitting.current = true;
    runAction(async () => {
      try {
        let request: RentARootRequest;
        try {
          request = await rentARootService.createRequest(clusterId, {
            nodeId: node.id,
            reason: trimmedReason,
          });
        } catch (error) {
          // The server may have saved the request before the response failed.
          const current = await rentARootService.fetchMyRequests(clusterId);
          const existing = getRequestForNode(current, node.id);
          if (
            !existing ||
            !['PENDING', 'APPROVED'].includes(getRequestStatus(existing) || '')
          ) {
            throw error;
          }
          request = existing;
        }
        if (mounted.current) {
          setRequests(requests => [
            request,
            ...requests.filter(item => item.id !== request.id),
          ]);
        }
      } finally {
        submitting.current = false;
      }
    }, 'Unable to request root access. Please try again.');
  }

  function activate() {
    if (
      !hasLoaded ||
      !request ||
      status !== 'APPROVED' ||
      hasActiveRootAccess ||
      activating.current
    ) {
      return;
    }

    activating.current = true;
    runAction(async () => {
      try {
        const requestId = await onActivate(request.id);
        if (!requestId || requestId !== request.id) {
          throw new Error('root access session was not activated');
        }
        if (mounted.current) {
          setCurrentRequestId(requestId);
        }
      } finally {
        activating.current = false;
      }
    }, 'Unable to activate root access. Please try again.');
  }

  function endRootAccess() {
    if (!hasActiveRootAccess || endingRootAccess.current) {
      return;
    }

    endingRootAccess.current = true;
    runAction(async () => {
      try {
        const requestId = await onEndRootAccess();
        if (mounted.current) {
          setCurrentRequestId(requestId);
        }
      } finally {
        endingRootAccess.current = false;
      }
    }, 'Unable to end root access. Please try again.');
  }

  return (
    <Validation>
      <Dialog onClose={onClose} open={true}>
        <DialogHeader>
          <DialogTitle>Request root access for {node.hostname}</DialogTitle>
        </DialogHeader>
        <DialogContent width="540px">
          <AjaxPoller onFetch={refresh} />
          <P1 mb={3}>
            Requests expire one hour after submission. Approved root SSH access
            lasts one hour from approval.
          </P1>
          {!hasLoaded && !loadError && (
            <Alert kind="info">Checking root access status.</Alert>
          )}
          {loadError && (
            <Alert kind="danger" mb={3}>
              {loadError}
            </Alert>
          )}
          {actionError && (
            <Alert kind="danger" mb={3}>
              {actionError}
            </Alert>
          )}
          {hasActiveRootAccess && status !== 'DENIED' && (
            <Alert kind="success">Root access is active for this node.</Alert>
          )}
          {hasActiveRootAccess && status === 'DENIED' && (
            <Alert kind="warning">
              This request was denied after activation. End root access to
              return to normal access.
            </Alert>
          )}
          {!hasActiveRootAccess && status === 'PENDING' && (
            <Alert kind="info">
              Request pending. It expires one hour after submission.
            </Alert>
          )}
          {!hasActiveRootAccess && status === 'APPROVED' && (
            <Alert kind="success">
              Root access is approved. Activate it to open a new root SSH
              connection.
            </Alert>
          )}
          {!hasActiveRootAccess && status === 'DENIED' && (
            <Alert kind="warning">
              Request denied. You can submit a new request.
            </Alert>
          )}
          {!hasActiveRootAccess && status === 'EXPIRED' && (
            <Alert kind="warning">
              Request expired. You can submit a new request.
            </Alert>
          )}
          {!hasActiveRootAccess && canRequest && (
            <FieldTextArea
              label="Reason"
              required
              value={reason}
              readonly={isProcessing}
              onChange={e => setReason(e.target.value)}
            />
          )}
        </DialogContent>
        <DialogFooter>
          {hasActiveRootAccess ? (
            <>
              {canOpenRootSsh && (
                <ButtonPrimary
                  disabled={isProcessing}
                  onClick={onOpenRootSsh}
                >
                  Open root SSH
                </ButtonPrimary>
              )}
              <ButtonSecondary
                disabled={isProcessing}
                onClick={endRootAccess}
                ml={canOpenRootSsh ? 3 : 0}
              >
                End root access
              </ButtonSecondary>
            </>
          ) : status === 'APPROVED' ? (
            <ButtonPrimary disabled={isProcessing} onClick={activate}>
              Activate root access
            </ButtonPrimary>
          ) : canRequest ? (
            <ButtonPrimary
              disabled={isProcessing || !hasLoaded || !reason.trim()}
              onClick={submitRequest}
            >
              Request root access
            </ButtonPrimary>
          ) : null}
          <ButtonSecondary disabled={isProcessing} onClick={onClose} ml={3}>
            Close
          </ButtonSecondary>
        </DialogFooter>
      </Dialog>
    </Validation>
  );
}

function getActiveRootRequest(
  requests: RentARootRequest[],
  requestId: string | undefined,
  nodeId: string
) {
  return requests.find(
    request =>
      request.id === requestId &&
      request.nodeId === nodeId &&
      getRequestStatus(request) !== 'EXPIRED'
  );
}

function getRequestForNode(requests: RentARootRequest[], nodeId: string) {
  const nodeRequests = requests.filter(request => request.nodeId === nodeId);
  return (
    nodeRequests.find(request => {
      const status = getRequestStatus(request);
      return status === 'PENDING' || status === 'APPROVED';
    }) || nodeRequests[0]
  );
}

function getRequestStatus(
  request?: RentARootRequest
): RequestStatus | undefined {
  if (!request) {
    return;
  }
  if (new Date(request.accessExpiry).getTime() <= Date.now()) {
    return 'EXPIRED';
  }
  return request.state;
}
