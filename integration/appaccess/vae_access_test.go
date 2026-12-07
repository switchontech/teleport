/*
 * Teleport
 * Copyright (C) 2023  Gravitational, Inc.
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

package appaccess

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/gravitational/trace"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"sigs.k8s.io/yaml"

	"github.com/gravitational/teleport"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/api/utils/sshutils"
	"github.com/gravitational/teleport/lib/service/servicecfg"
	"github.com/gravitational/teleport/lib/services"
	"github.com/gravitational/teleport/lib/tlsca"
	"github.com/gravitational/teleport/lib/web"
	"github.com/gravitational/teleport/lib/web/app"
	websession "github.com/gravitational/teleport/lib/web/session"
)

// Exercise the deployed roles and real Web API -> Auth -> Proxy -> App Service
// path. The upstream stays open so only Teleport can terminate the WebSocket.
func TestVAEAccessEndToEnd(t *testing.T) {
	ctx := t.Context()
	clock := clockwork.NewFakeClockAt(time.Now().UTC())
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			_, _ = io.WriteString(w, "desktop")
			return
		}
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			kind, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(kind, data); err != nil {
				return
			}
		}
	}))
	t.Cleanup(upstream.Close)
	p := SetupWithOptions(t, AppTestOptions{
		Clock: clock,
		ExtraRootApps: []servicecfg.App{
			{Name: "vae-a", URI: upstream.URL, PublicAddr: "vae-a.example.com", StaticLabels: map[string]string{"env": "plant", "vs-id": "a"}},
			{Name: "vae-b", URI: upstream.URL, PublicAddr: "vae-b.example.com", StaticLabels: map[string]string{"env": "plant", "vs-id": "b"}},
		},
		RootConfig: func(cfg *servicecfg.Config) {
			cfg.SSH.Enabled = true
			// Expiry must be enforced by the temporary role, not a cluster override.
			cfg.Auth.Preference.SetDisconnectExpiredCert(false)
		},
	})
	authServer := p.RootAuthServer()
	for _, name := range []string{teleport.VAEBaseRole, teleport.VAEManagerRole, teleport.VAEAppAccessRequestRole} {
		data, err := os.ReadFile("../../deploy/server/roles/" + name + ".yaml")
		require.NoError(t, err)
		data, err = yaml.YAMLToJSON(data)
		require.NoError(t, err)
		role, err := services.UnmarshalRole(data)
		require.NoError(t, err)
		_, err = authServer.UpsertRole(ctx, role)
		require.NoError(t, err)
	}
	p.user.SetRoles([]string{teleport.VAEBaseRole})
	_, err := authServer.UpsertUser(ctx, p.user)
	require.NoError(t, err)
	pm := *p
	pm.user, pm.password = p.CreateUser(t)
	pm.username = pm.user.GetName()
	pm.user.SetRoles([]string{teleport.VAEManagerRole})
	_, err = authServer.UpsertUser(ctx, pm.user)
	require.NoError(t, err)
	pm.initWebSession(t)
	endpoint := "sites/" + p.rootAppClusterName + "/vae-access/grants"

	resources := func(t *testing.T, wantName string) {
		t.Helper()
		status, body, err := p.makeWebapiRequest(http.MethodGet, "sites/"+p.rootAppClusterName+"/resources", nil)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, status, string(body))
		var result struct {
			Items []struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"items"`
		}
		require.NoError(t, json.Unmarshal(body, &result))
		if wantName == "" {
			require.Empty(t, result.Items)
			return
		}
		require.Len(t, result.Items, 1)
		require.Equal(t, types.KindApp, result.Items[0].Kind)
		require.Equal(t, wantName, result.Items[0].Name)
	}
	createApp := func(t *testing.T, name string) (int, []byte) {
		t.Helper()
		body, err := json.Marshal(web.CreateAppSessionRequest{ResolveAppParams: web.ResolveAppParams{
			AppName: name, PublicAddr: name + ".example.com", ClusterName: p.rootAppClusterName,
		}})
		require.NoError(t, err)
		status, response, err := p.makeWebapiRequest(http.MethodPost, "sessions/app", body)
		require.NoError(t, err)
		return status, response
	}
	denyApp := func(t *testing.T, name string) {
		t.Helper()
		status, body := createApp(t, name)
		if status == http.StatusForbidden || status == http.StatusUnauthorized {
			return
		}
		require.Equal(t, http.StatusOK, status, string(body))
		var session web.CreateAppSessionResponse
		require.NoError(t, json.Unmarshal(body, &session))
		// A session cookie alone is not authorization; the app service checks
		// permissions when the browser follows the direct application URL.
		status, response, err := p.MakeRequest([]*http.Cookie{
			{Name: app.CookieName, Value: session.CookieValue},
			{Name: app.SubjectCookieName, Value: session.SubjectCookieValue},
		}, http.MethodGet, "/")
		require.NoError(t, err)
		require.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, status, response)
	}

	for _, end := range []string{"revoke", "expire"} {
		t.Run(end, func(t *testing.T) {
			p.initWebSession(t)
			resources(t, "")
			denyApp(t, "vae-a")
			payload, err := json.Marshal(map[string]any{"username": p.username, "applicationName": "vae-a", "ttlMinutes": 5, "reason": "desktop support"})
			require.NoError(t, err)
			status, body, err := pm.makeWebapiRequest(http.MethodPost, endpoint, payload)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, status, string(body))
			var grant struct {
				ID      string    `json:"id"`
				Expires time.Time `json:"expires"`
			}
			require.NoError(t, json.Unmarshal(body, &grant))
			resources(t, "")
			payload, err = json.Marshal(map[string]any{"username": p.username, "applicationName": "vae-b", "ttlMinutes": 5, "reason": "second desktop"})
			require.NoError(t, err)
			status, body, err = pm.makeWebapiRequest(http.MethodPost, endpoint, payload)
			require.NoError(t, err)
			require.Equal(t, http.StatusConflict, status, string(body))

			renewVAEWebSession(t, p, grant.ID)
			resources(t, "vae-a")
			denyApp(t, "vae-b")

			webCookie, err := websession.DecodeCookie(p.webCookie)
			require.NoError(t, err)
			webSession, err := authServer.GetWebSession(ctx, types.GetWebSessionRequest{User: p.username, SessionID: webCookie.SID})
			require.NoError(t, err)
			signer, err := ssh.ParsePrivateKey(webSession.GetSSHPriv())
			require.NoError(t, err)
			sshCert, err := sshutils.ParseCertificate(webSession.GetPub())
			require.NoError(t, err)
			certSigner, err := ssh.NewCertSigner(sshCert, signer)
			require.NoError(t, err)
			sshConn, err := ssh.Dial("tcp", p.rootCluster.SSH, &ssh.ClientConfig{
				User: "root", Auth: []ssh.AuthMethod{ssh.PublicKeys(certSigner)}, HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second,
			})
			if sshConn != nil {
				sshConn.Close()
			}
			require.ErrorContains(t, err, "unable to authenticate")

			cookies := p.CreateAppSessionCookiesForApp(t, "vae-a", "vae-a.example.com", p.rootAppClusterName)
			appSession, err := authServer.GetAppSession(ctx, types.GetAppSessionRequest{SessionID: cookies[0].Value})
			require.NoError(t, err)
			cert, err := tlsca.ParseCertificatePEM(appSession.GetTLSCert())
			require.NoError(t, err)
			identity, err := tlsca.FromSubject(cert.Subject, cert.NotAfter)
			require.NoError(t, err)
			require.Equal(t, []string{teleport.UsageAppsOnly}, identity.Usage)
			require.Equal(t, []string{grant.ID}, identity.ActiveRequests)
			require.Equal(t, []types.ResourceAccessID{{Id: types.ResourceID{ClusterName: p.rootAppClusterName, Kind: types.KindApp, Name: "vae-a"}}}, identity.AllowedResourceAccessIDs)
			require.False(t, cert.NotAfter.After(grant.Expires))
			status, response, err := p.MakeRequest(cookies, http.MethodGet, "/")
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, status, response)
			require.Equal(t, "desktop", response)

			header := http.Header{}
			for _, cookie := range cookies {
				header.Add("Cookie", cookie.String())
			}
			dialer := websocket.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, HandshakeTimeout: 5 * time.Second}
			wsURL := "wss://" + p.rootCluster.Web + "/"
			conn, resp, err := dialer.DialContext(ctx, wsURL, header)
			require.NoError(t, err)
			defer conn.Close()
			require.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
			require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
			require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, []byte("frame")))
			_, frame, err := conn.ReadMessage()
			require.NoError(t, err)
			require.Equal(t, "frame", string(frame))

			if end == "revoke" {
				status, body, err = pm.makeWebapiRequest(http.MethodPost, endpoint+"/"+grant.ID+"/revoke", []byte("{}"))
				require.NoError(t, err)
				require.Equal(t, http.StatusOK, status, string(body))
				lock, err := authServer.GetLock(ctx, "vae-app-access-"+grant.ID)
				require.NoError(t, err)
				require.Equal(t, grant.ID, lock.Target().AccessRequest)
				_, err = authServer.Services.GetAppSession(ctx, types.GetAppSessionRequest{SessionID: appSession.GetName()})
				require.True(t, trace.IsNotFound(err), "revocation must delete the actual app session: %v", err)
			} else {
				clock.Advance(grant.Expires.Sub(clock.Now()) + time.Second)
			}
			_, _, err = conn.ReadMessage()
			require.Error(t, err, "the live WebSocket must close")
			if netErr, ok := err.(net.Error); ok {
				require.False(t, netErr.Timeout(), "read timeout is not proof of disconnection")
			}
			reconnect, resp, err := dialer.DialContext(ctx, wsURL, header)
			if reconnect != nil {
				reconnect.Close()
			}
			if resp != nil {
				resp.Body.Close()
			}
			require.Error(t, err, "revoked/expired app cookies must not reconnect")
			denyApp(t, "vae-a")
			if end == "revoke" {
				renewVAEWebSession(t, p, "")
				resources(t, "")
			}
		})
	}
}

func renewVAEWebSession(t *testing.T, p *Pack, requestID string) {
	t.Helper()
	payload := map[string]any{"requestId": requestID}
	if requestID == "" {
		payload = map[string]any{"switchback": true}
	}
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, fmt.Sprintf("https://%s/v1/webapi/sessions/web/renew", p.rootCluster.Web), bytes.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+p.webToken)
	request.AddCookie(&http.Cookie{Name: websession.CookieName, Value: p.webCookie})
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	response, err := client.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	var session web.CreateSessionResponse
	require.NoError(t, json.NewDecoder(response.Body).Decode(&session))
	require.Len(t, response.Cookies(), 1)
	p.webCookie = response.Cookies()[0].Value
	p.webToken = session.Token
}
