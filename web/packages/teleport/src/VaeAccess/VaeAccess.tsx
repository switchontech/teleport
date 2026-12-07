/**
 * Teleport
 * Copyright (C) 2026  Gravitational, Inc.
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 */

import { formatDistanceStrict } from 'date-fns';
import { FormEvent, useCallback, useEffect, useRef, useState } from 'react';

import {
  Alert,
  Box,
  ButtonPrimary,
  ButtonSecondary,
  ButtonWarning,
  Card,
  Flex,
  H2,
  H3,
  Indicator,
  P1,
  Status,
  Text,
} from 'design';
import Table, { Cell } from 'design/DataTable';
import Dialog, {
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from 'design/DialogConfirmation';
import FieldInput from 'shared/components/FieldInput';
import { FieldSelect } from 'shared/components/FieldSelect';
import { Option } from 'shared/components/Select';
import Validation from 'shared/components/Validation';

import AjaxPoller from 'teleport/components/AjaxPoller';
import {
  FeatureBox,
  FeatureHeader,
  FeatureHeaderTitle,
} from 'teleport/components/Layout';
import cfg from 'teleport/config';
import { ApiError } from 'teleport/services/api/parseError';
import {
  VAEAccessCatalog,
  VAEAccessGrant,
  VAEAccessHistoryEntry,
} from 'teleport/services/vaeAccess/types';
import vaeAccessService from 'teleport/services/vaeAccess/vaeAccess';

const MIN_TTL_MINUTES = 5;
const MAX_TTL_MINUTES = 180;
const MAX_EMPTY_HISTORY_PAGES = 5;

export function VaeAccess({
  clusterId = cfg.proxyCluster,
}: {
  clusterId?: string;
}) {
  const [catalog, setCatalog] = useState<VAEAccessCatalog>();
  const [grants, setGrants] = useState<VAEAccessGrant[]>([]);
  const [username, setUsername] = useState('');
  const [applicationName, setApplicationName] = useState('');
  const [ttlMinutes, setTTLMinutes] = useState('30');
  const [reason, setReason] = useState('');
  const [loadError, setLoadError] = useState('');
  const [actionError, setActionError] = useState('');
  const [isSubmitting, setIsSubmitting] = useState(false);
  const [pendingRevoke, setPendingRevoke] = useState<VAEAccessGrant>();
  const [historyOpen, setHistoryOpen] = useState(false);
  const [history, setHistory] = useState<VAEAccessHistoryEntry[]>([]);
  const [historyNextKey, setHistoryNextKey] = useState<string>();
  const [historyError, setHistoryError] = useState('');
  const [isLoadingHistory, setIsLoadingHistory] = useState(false);
  const mounted = useRef(false);
  const grantsVersion = useRef(0);
  const actionInFlight = useRef(false);
  const refreshInFlight = useRef<Promise<void> | undefined>(undefined);
  const historyInFlight = useRef<Promise<void> | undefined>(undefined);
  const historyQueuedRefresh = useRef<Promise<void> | undefined>(undefined);
  const historyNextKeyRef = useRef<string | undefined>(undefined);

  const userOptions: Option[] =
    catalog?.users.map(user => ({
      value: user.username,
      label: user.username,
    })) ?? [];
  const applicationOptions: Option[] =
    catalog?.applications.map(application => ({
      value: application.name,
      label: application.displayName,
    })) ?? [];

  const loadHistory = useCallback(
    function loadHistory(reset = false) {
      if (historyInFlight.current) {
        if (reset && !historyQueuedRefresh.current) {
          historyQueuedRefresh.current = historyInFlight.current
            .then(() => loadHistory(true))
            .finally(() => {
              historyQueuedRefresh.current = undefined;
            });
        }
        if (reset) {
          return historyQueuedRefresh.current;
        }
        return historyInFlight.current;
      }

      const request = (async () => {
        let startKey = reset ? undefined : historyNextKeyRef.current;
        if (!reset && !startKey) {
          return;
        }

        const seenKeys = new Set<string>();
        let emptyPageCount = 0;
        try {
          setIsLoadingHistory(true);
          // A sparse page is valid. Continue until it contains a row or ends.
          while (true) {
            const page = await vaeAccessService.fetchHistory(
              clusterId,
              startKey
            );
            if (
              !page.nextKey ||
              page.items.length ||
              seenKeys.has(page.nextKey) ||
              emptyPageCount === MAX_EMPTY_HISTORY_PAGES
            ) {
              if (mounted.current) {
                historyNextKeyRef.current = page.nextKey;
                setHistoryNextKey(page.nextKey);
                setHistory(current => {
                  const items = reset
                    ? page.items
                    : [...current, ...page.items];
                  return items.filter(
                    (item, index) =>
                      items.findIndex(
                        other => historyKey(other) === historyKey(item)
                      ) === index
                  );
                });
                setHistoryError('');
              }
              return;
            }
            seenKeys.add(page.nextKey);
            emptyPageCount++;
            startKey = page.nextKey;
          }
        } catch {
          if (mounted.current) {
            setHistoryError(
              'Unable to load VAE access history. Please try again.'
            );
          }
        } finally {
          if (mounted.current) {
            setIsLoadingHistory(false);
          }
        }
      })();

      historyInFlight.current = request.finally(() => {
        historyInFlight.current = undefined;
      });
      return historyInFlight.current;
    },
    [clusterId]
  );

  const refresh = useCallback(() => {
    if (refreshInFlight.current) {
      return refreshInFlight.current;
    }

    const request = (async () => {
      const version = grantsVersion.current;
      try {
        const [nextCatalog, nextGrants] = await Promise.all([
          vaeAccessService.fetchCatalog(clusterId),
          vaeAccessService.fetchGrants(clusterId),
        ]);
        if (mounted.current) {
          setCatalog(nextCatalog);
          if (version === grantsVersion.current) {
            setGrants(nextGrants);
          }
          setLoadError('');
        }
      } catch {
        if (mounted.current) {
          setLoadError('Unable to load VAE access. Please try again.');
        }
      }
    })();

    refreshInFlight.current = request.finally(() => {
      refreshInFlight.current = undefined;
    });
    return refreshInFlight.current;
  }, [clusterId]);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  async function createGrant(event: FormEvent) {
    event.preventDefault();
    if (actionInFlight.current) {
      return;
    }
    const ttl = Number(ttlMinutes);
    const trimmedReason = reason.trim();
    if (
      !username ||
      !applicationName ||
      !trimmedReason ||
      !Number.isInteger(ttl) ||
      ttl < MIN_TTL_MINUTES ||
      ttl > MAX_TTL_MINUTES
    ) {
      setActionError(
        'Choose a VAE user and application, a 5–180 minute TTL, and a reason.'
      );
      return;
    }

    if (grants.some(grant => grant.username === username)) {
      setActionError(
        'This VAE user already has an active desktop grant. Revoke it before assigning another desktop.'
      );
      return;
    }

    actionInFlight.current = true;
    setIsSubmitting(true);
    setActionError('');
    try {
      const grant = await vaeAccessService.createGrant(clusterId, {
        username,
        applicationName,
        ttlMinutes: ttl,
        reason: trimmedReason,
      });
      if (mounted.current) {
        grantsVersion.current += 1;
        setGrants(current => [
          grant,
          ...current.filter(item => item.id !== grant.id),
        ]);
        setReason('');
      }
    } catch (error) {
      if (mounted.current) {
        setActionError(actionErrorMessage(error, 'grant'));
      }
    } finally {
      actionInFlight.current = false;
      if (mounted.current) {
        setIsSubmitting(false);
      }
    }
  }

  async function revokeGrant() {
    if (!pendingRevoke || actionInFlight.current) {
      return;
    }
    actionInFlight.current = true;
    setIsSubmitting(true);
    setActionError('');
    try {
      const requestId = pendingRevoke.id;
      await vaeAccessService.revokeGrant(clusterId, requestId);
      if (mounted.current) {
        grantsVersion.current += 1;
        setGrants(current => current.filter(grant => grant.id !== requestId));
        setPendingRevoke(undefined);
      }
      await loadHistory(true);
    } catch (error) {
      if (mounted.current) {
        setActionError(actionErrorMessage(error, 'revoke'));
      }
    } finally {
      actionInFlight.current = false;
      if (mounted.current) {
        setIsSubmitting(false);
      }
    }
  }

  function openHistory() {
    if (historyOpen) {
      setHistoryOpen(false);
      return;
    }
    setHistoryOpen(true);
    void loadHistory(true);
  }

  return (
    <FeatureBox>
      <AjaxPoller onFetch={refresh} />
      <FeatureHeader>
        <FeatureHeaderTitle>Remote Desktop Access</FeatureHeaderTitle>
      </FeatureHeader>
      <Alert kind="info" mb={4}>
        Assign one VS desktop to a VAE user. The activation action appears on
        their Resources page, and the desktop opens as an{' '}
        <strong>Application</strong>, not an SSH server.
      </Alert>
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
      {!catalog && !loadError ? (
        <Box textAlign="center" m={10}>
          <Indicator />
        </Box>
      ) : (
        <Validation>
          <Flex gap={4} flexDirection="column" width="100%">
            {catalog && (
              <>
                <Card as="form" onSubmit={createGrant} p={4}>
                  <H2 mb={1}>Grant a desktop</H2>
                  <Text color="text.slightlyMuted" mb={4}>
                    Access is approved immediately and expires automatically.
                  </Text>
                  <Box
                    css={{
                      display: 'grid',
                      gridTemplateColumns:
                        'minmax(170px, 1fr) minmax(190px, 1.2fr) 130px minmax(180px, 1.2fr) auto',
                      gap: '16px',
                      alignItems: 'start',
                      '@media (max-width: 1200px)': {
                        gridTemplateColumns: 'repeat(2, minmax(0, 1fr))',
                      },
                      '@media (max-width: 700px)': {
                        gridTemplateColumns: 'minmax(0, 1fr)',
                      },
                    }}
                  >
                    <FieldSelect<Option>
                      label="VAE user"
                      inputId="vae-user"
                      placeholder="Select a VAE user"
                      options={userOptions}
                      value={userOptions.find(
                        option => option.value === username
                      )}
                      onChange={option => setUsername(option?.value ?? '')}
                      isDisabled={isSubmitting}
                      isSearchable
                      required
                    />
                    <FieldSelect<Option>
                      label="Remote desktop (VS)"
                      inputId="vae-application"
                      placeholder="Select a remote desktop"
                      helperText="Eligible noVNC desktops only."
                      options={applicationOptions}
                      value={applicationOptions.find(
                        option => option.value === applicationName
                      )}
                      onChange={option =>
                        setApplicationName(option?.value ?? '')
                      }
                      isDisabled={isSubmitting}
                      isSearchable
                      required
                    />
                    <FieldInput
                      id="vae-ttl"
                      label="Duration (min)"
                      helperText="5–180 minutes"
                      type="number"
                      min={MIN_TTL_MINUTES}
                      max={MAX_TTL_MINUTES}
                      value={ttlMinutes}
                      disabled={isSubmitting}
                      onChange={event => setTTLMinutes(event.target.value)}
                      required
                    />
                    <FieldInput
                      id="vae-reason"
                      label="Reason"
                      placeholder="Why is access needed?"
                      value={reason}
                      disabled={isSubmitting}
                      onChange={event => setReason(event.target.value)}
                      required
                    />
                    <ButtonPrimary mt={4} type="submit" disabled={isSubmitting}>
                      {isSubmitting
                        ? 'Granting access…'
                        : 'Grant desktop access'}
                    </ButtonPrimary>
                  </Box>
                </Card>

                <Card p={4} minWidth="0">
                  <Flex
                    alignItems="center"
                    justifyContent="space-between"
                    mb={1}
                  >
                    <H2>Active grants</H2>
                    <Status
                      kind={grants.length ? 'success' : 'neutral'}
                      icon={false}
                    >
                      {grants.length}
                    </Status>
                  </Flex>
                  <Text color="text.slightlyMuted" mb={4}>
                    Revoking a grant disconnects its active remote desktop
                    session.
                  </Text>
                  {grants.length === 0 ? (
                    <Box
                      p={5}
                      textAlign="center"
                      border="1px dashed"
                      borderColor="interactive.tonal.neutral.2"
                      borderRadius={3}
                    >
                      <H3 mb={1}>No active grants</H3>
                      <P1 color="text.slightlyMuted">
                        Choose a user and desktop to create the first grant.
                      </P1>
                    </Box>
                  ) : (
                    <Box css={{ overflowX: 'auto' }}>
                      <Table
                        data={grants}
                        pagination={
                          grants.length > 5
                            ? { pageSize: 5, pagerPosition: 'bottom' }
                            : undefined
                        }
                        emptyText="No active grants"
                        columns={[
                          {
                            key: 'applicationDisplayName',
                            headerText: 'VS desktop',
                            render: grant => (
                              <Cell>{grant.applicationDisplayName}</Cell>
                            ),
                          },
                          {
                            key: 'username',
                            headerText: 'VAE user',
                            render: grant => (
                              <Cell>{grant.username || '—'}</Cell>
                            ),
                          },
                          {
                            key: 'expires',
                            headerText: 'Access expires',
                            render: grant => <ExpiryCell grant={grant} />,
                          },
                          {
                            key: 'state',
                            headerText: 'Status',
                            render: grant => (
                              <Cell>
                                <Status
                                  kind={
                                    isExpired(grant) ? 'neutral' : 'success'
                                  }
                                  variant="filled-tonal"
                                >
                                  {isExpired(grant) ? 'Expired' : 'Approved'}
                                </Status>
                              </Cell>
                            ),
                          },
                          {
                            altKey: 'action',
                            headerText: 'Action',
                            render: grant => (
                              <Cell>
                                {!isExpired(grant) &&
                                  grant.state !== 'DENIED' && (
                                    <ButtonWarning
                                      disabled={isSubmitting}
                                      onClick={() => setPendingRevoke(grant)}
                                    >
                                      Revoke access
                                    </ButtonWarning>
                                  )}
                              </Cell>
                            ),
                          },
                        ]}
                      />
                    </Box>
                  )}
                </Card>
              </>
            )}
            <Card p={4}>
              <Flex alignItems="center" justifyContent="space-between" gap={3}>
                <Box>
                  <H2 mb={1}>History</H2>
                  <Text color="text.slightlyMuted">One year · read only</Text>
                </Box>
                <Flex gap={2}>
                  {historyOpen && (
                    <ButtonSecondary
                      onClick={() => void loadHistory(true)}
                      disabled={isLoadingHistory}
                    >
                      Refresh history
                    </ButtonSecondary>
                  )}
                  <ButtonSecondary
                    aria-expanded={historyOpen}
                    aria-controls="vae-access-history"
                    onClick={openHistory}
                  >
                    {historyOpen ? '▾ Hide history' : '▸ Show history'}
                  </ButtonSecondary>
                </Flex>
              </Flex>
              {historyOpen && (
                <Box id="vae-access-history" mt={3} css={{ overflowX: 'auto' }}>
                  <Text color="text.slightlyMuted" mb={3}>
                    Completed grants are read only. History starts when this
                    version is deployed; earlier grants are not reconstructed.
                    Duration measures granted access time, not desktop
                    connection time.
                  </Text>
                  {historyError && (
                    <Flex alignItems="center" gap={3} mb={3}>
                      <Box flex="1">
                        <Alert kind="danger">{historyError}</Alert>
                      </Box>
                      <ButtonSecondary
                        onClick={() => void loadHistory(true)}
                        disabled={isLoadingHistory}
                      >
                        Retry history
                      </ButtonSecondary>
                    </Flex>
                  )}
                  <Table
                    data={history}
                    pagination={
                      history.length > 5
                        ? { pageSize: 5, pagerPosition: 'bottom' }
                        : undefined
                    }
                    emptyText={
                      isLoadingHistory
                        ? 'Loading history…'
                        : 'No completed VAE grants'
                    }
                    emptyHint="Expired and revoked grants are retained here for one year."
                    columns={[
                      {
                        key: 'username',
                        headerText: 'VAE user',
                        render: item => <Cell>{item.username}</Cell>,
                      },
                      {
                        key: 'applicationDisplayName',
                        headerText: 'System',
                        render: item => (
                          <Cell>
                            {item.applicationDisplayName ||
                              item.applicationName}
                          </Cell>
                        ),
                      },
                      {
                        key: 'grantedBy',
                        headerText: 'Granted by',
                        render: item => <Cell>{item.grantedBy}</Cell>,
                      },
                      {
                        key: 'grantedAt',
                        headerText: 'Granted at',
                        render: item => (
                          <Cell>{formatDate(item.grantedAt)}</Cell>
                        ),
                      },
                      {
                        key: 'endedAt',
                        headerText: 'Ended at',
                        render: item => <Cell>{formatDate(item.endedAt)}</Cell>,
                      },
                      {
                        altKey: 'duration',
                        headerText: 'Duration',
                        render: item => (
                          <Cell>
                            {formatDistanceStrict(
                              new Date(item.grantedAt),
                              new Date(item.endedAt)
                            )}
                          </Cell>
                        ),
                      },
                      {
                        key: 'status',
                        headerText: 'Outcome',
                        render: item => (
                          <Cell>
                            <Status
                              kind={
                                item.status === 'REVOKED'
                                  ? 'warning'
                                  : 'neutral'
                              }
                              variant="filled-tonal"
                            >
                              {item.status === 'REVOKED'
                                ? 'Revoked'
                                : 'Expired'}
                            </Status>
                          </Cell>
                        ),
                      },
                    ]}
                    row={{
                      renderAfter: item => (
                        <tr>
                          <Cell colSpan={7}>
                            <Text typography="body2" color="text.slightlyMuted">
                              Reason: {item.reason} · Planned expiry:{' '}
                              {formatDate(item.expiresAt)}
                              {item.revokedBy
                                ? ` · Revoked by: ${item.revokedBy}`
                                : ''}
                            </Text>
                          </Cell>
                        </tr>
                      ),
                    }}
                  />
                  {historyNextKey && (
                    <Flex justifyContent="center" mt={3}>
                      <ButtonSecondary
                        onClick={() => void loadHistory()}
                        disabled={isLoadingHistory}
                      >
                        {isLoadingHistory
                          ? 'Loading history…'
                          : 'Load more history'}
                      </ButtonSecondary>
                    </Flex>
                  )}
                </Box>
              )}
            </Card>
          </Flex>
          {pendingRevoke && (
            <Dialog
              open
              onClose={() => !isSubmitting && setPendingRevoke(undefined)}
            >
              <DialogHeader>
                <DialogTitle>Revoke remote desktop access?</DialogTitle>
              </DialogHeader>
              <DialogContent width="460px">
                <P1>
                  This immediately disconnects{' '}
                  <strong>{pendingRevoke.username}</strong> from{' '}
                  <strong>{pendingRevoke.applicationDisplayName}</strong>.
                </P1>
              </DialogContent>
              <DialogFooter>
                <ButtonWarning
                  mr={3}
                  disabled={isSubmitting}
                  onClick={revokeGrant}
                >
                  Confirm revoke
                </ButtonWarning>
                <ButtonSecondary
                  disabled={isSubmitting}
                  onClick={() => setPendingRevoke(undefined)}
                >
                  Cancel
                </ButtonSecondary>
              </DialogFooter>
            </Dialog>
          )}
        </Validation>
      )}
    </FeatureBox>
  );
}

function actionErrorMessage(error: unknown, action: 'grant' | 'revoke') {
  if (error instanceof ApiError && error.response.status === 409) {
    return 'This VAE user already has an active desktop grant. Revoke it before assigning another desktop.';
  }
  if (error instanceof Error && error.message.toLowerCase().includes('mfa')) {
    return `Unable to ${action} remote desktop access. Complete MFA verification and try again.`;
  }
  return `Unable to ${action} remote desktop access. Please try again.`;
}

function isExpired(grant: VAEAccessGrant) {
  return !grant.expires || new Date(grant.expires).getTime() <= Date.now();
}

function formatDate(value: string) {
  return new Date(value).toLocaleString();
}

function historyKey(item: VAEAccessHistoryEntry) {
  return [
    item.username,
    item.applicationName,
    item.grantedAt,
    item.endedAt,
    item.status,
  ].join('\u0000');
}

function ExpiryCell({ grant }: { grant: VAEAccessGrant }) {
  const expires = new Date(grant.expires);
  return (
    <Cell>
      <Text>{expires.toLocaleString()}</Text>
      <Text typography="body2" color="text.slightlyMuted">
        {isExpired(grant)
          ? 'Expired'
          : formatDistanceStrict(expires, new Date(), { addSuffix: true })}
      </Text>
    </Cell>
  );
}
