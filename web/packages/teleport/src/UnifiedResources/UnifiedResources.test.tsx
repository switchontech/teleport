import { createMemoryHistory } from 'history';
import { Router } from 'react-router';

import { fireEvent, render, screen, waitFor } from 'design/utils/testing';

import { ContextProvider } from 'teleport';
import cfg from 'teleport/config';
import { createTeleportContext } from 'teleport/mocks/contexts';
import { SamlAppActionProvider } from 'teleport/SamlApplications/useSamlAppActions';
import historyService from 'teleport/services/history';
import vaeAccessService from 'teleport/services/vaeAccess/vaeAccess';
import websession from 'teleport/services/websession';
import { makeTestUserContext } from 'teleport/User/testHelpers/makeTestUserContext';
import { mockUserContextProviderWith } from 'teleport/User/testHelpers/mockUserContextWith';

import { ClusterResources } from './UnifiedResources';

jest.mock('teleport/Main', () => ({ useNoMinWidth: () => {} }));
jest.mock('shared/components/SlidingSidePanel/InfoGuide', () => ({
  useInfoGuide: () => ({ setInfoGuideConfig: jest.fn() }),
}));
jest.mock('shared/components/UnifiedResources', () => ({
  ...jest.requireActual('shared/components/UnifiedResources'),
  UnifiedResources: ({ Header, fetchResources }) => (
    <>
      {Header}
      <button onClick={() => fetchResources({ clear: true })}>
        Load resources
      </button>
    </>
  ),
}));

afterEach(() => jest.restoreAllMocks());

test.each([
  '?kinds=node',
  '?kinds=app&search=other-desktop&pinnedOnly=true&status=unhealthy',
  '?query=labels.env%20%3D%3D%20%22other%22',
  '',
])(
  'activation clears filters that could hide the assigned application: %s',
  async search => {
    mockUserContextProviderWith(makeTestUserContext());
    const ctx = createTeleportContext();
    ctx.storeUser.setState({ canActivateVAEAccess: true });
    const history = createMemoryHistory({
      initialEntries: [cfg.getUnifiedResourcesRoute('cluster') + search],
    });
    historyService.init(history);
    jest.spyOn(vaeAccessService, 'fetchMine').mockResolvedValue({
      id: 'grant-a',
      applicationName: 'desktop-a',
      applicationDisplayName: 'Desktop A',
      reason: 'support',
      state: 'APPROVED',
      expires: new Date(Date.now() + 60_000).toISOString(),
    });
    jest.spyOn(websession, 'renewSession').mockResolvedValue(new Date());
    jest.spyOn(ctx.userService, 'refreshUserContext').mockResolvedValue({
      ...ctx.storeUser.state,
      accessRequestId: 'grant-a',
    });
    const fetchResources = jest
      .spyOn(ctx.resourceService, 'fetchUnifiedResources')
      .mockResolvedValue({ agents: [], startKey: '' });

    render(
      <Router history={history}>
        <ContextProvider ctx={ctx}>
          <SamlAppActionProvider>
            <ClusterResources clusterId="cluster" isLeafCluster={false} />
          </SamlAppActionProvider>
        </ContextProvider>
      </Router>
    );
    fireEvent.click(
      await screen.findByRole('button', { name: 'Activate remote desktop' })
    );
    await waitFor(() =>
      expect(ctx.storeUser.getAccessRequestId()).toBe('grant-a')
    );
    await waitFor(() => {
      const params = new URLSearchParams(history.location.search);
      for (const key of ['kinds', 'search', 'query', 'status']) {
        expect(params.has(key)).toBe(false);
      }
      expect(params.get('pinnedOnly')).not.toBe('true');
    });
    fireEvent.click(screen.getByRole('button', { name: 'Load resources' }));
    await waitFor(() =>
      expect(fetchResources).toHaveBeenCalledWith(
        'cluster',
        expect.objectContaining({
          kinds: null,
          search: null,
          pinnedOnly: false,
        }),
        expect.anything()
      )
    );
  }
);
