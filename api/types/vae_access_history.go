/*
 * Teleport
 * Copyright (C) 2026 Gravitational, Inc.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package types

import "time"

// VAEAccessHistoryRecord is the durable, private snapshot of a VAE application
// grant. It deliberately contains no session credentials or application URL.
type VAEAccessHistoryRecord struct {
	SchemaVersion          int        `json:"schema_version"`
	RequestID              string     `json:"request_id"`
	ClusterName            string     `json:"cluster_name"`
	Username               string     `json:"username"`
	ApplicationName        string     `json:"application_name"`
	ApplicationDisplayName string     `json:"application_display_name"`
	GrantedBy              string     `json:"granted_by"`
	Reason                 string     `json:"reason"`
	GrantedAt              time.Time  `json:"granted_at"`
	ExpiresAt              time.Time  `json:"expires_at"`
	RevokedAt              *time.Time `json:"revoked_at,omitempty"`
	RevokedBy              string     `json:"revoked_by,omitempty"`
	RetentionExpiresAt     time.Time  `json:"retention_expires_at"`
}

// VAEAccessHistoryQuery selects one cluster's VAE access history.
type VAEAccessHistoryQuery struct {
	ClusterName string
	PageToken   string
	PageSize    int32
}

// VAEAccessHistoryPage is one page of VAE access history.
type VAEAccessHistoryPage struct {
	Items         []VAEAccessHistoryRecord
	NextPageToken string
}
